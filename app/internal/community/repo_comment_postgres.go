// repo_comment_postgres.go 统一评论仓储的真实实现（附加在既有 *PostgresRepository 上）。
//
// 不修改 legacy Repository 接口；所有方法都是 CommentStore 的新实现。
package community

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"model/entity"
)

var _ CommentStore = (*PostgresRepository)(nil)

// EnsureSubject 幂等创建 subject。authorID 为 nil 表示孤儿目标（真实作者未知）。
func (r *PostgresRepository) EnsureSubject(
	ctx context.Context,
	subjectID uuid.UUID,
	targetType string,
	targetID uuid.UUID,
	authorID *string,
) error {
	if subjectID == uuid.Nil || targetID == uuid.Nil {
		return fmt.Errorf("%w: subject/target id", ErrCommentInvalid)
	}
	t := strings.ToLower(strings.TrimSpace(targetType))
	switch t {
	case entity.CommentTargetPost, entity.CommentTargetVideo, entity.CommentTargetArticle:
	default:
		return fmt.Errorf("%w: target_type", ErrCommentInvalid)
	}
	row := entity.WysCommentSubject{
		ID:         subjectID,
		TargetType: t,
		TargetID:   targetID,
		AuthorID:   authorID,
	}
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error
}

// commentContainer 计算根容器谓词 C(r)：可见，或仍有可见后代。
func commentContainer(tx *gorm.DB, subjectID uuid.UUID, root *entity.WysComment) (bool, error) {
	if root == nil {
		return false, nil
	}
	if root.Status == entity.CommentStatusVisible {
		return true, nil
	}
	var n int64
	err := tx.Model(&entity.WysComment{}).
		Where("subject_id = ? AND root_id = ? AND status = ?", subjectID, root.ID, entity.CommentStatusVisible).
		Count(&n).Error
	return n > 0, err
}

// CreateUnifiedComment 新评论创建：幂等、同 subject/同 root 校验、原子计数与 score 恒等式。
// 锁序固定 subject → root → reply_to（设计 §4.5）：subject 行 FOR UPDATE 串行化同主体全部写路径，
// 并发同 key 创建因此不会双双通过预检查，插入兜底用 ON CONFLICT DO NOTHING（事务不被 abort，可安全 re-fetch）。
func (r *PostgresRepository) CreateUnifiedComment(ctx context.Context, in CommentCreateInput) (*entity.WysComment, error) {
	row, _, err := r.CreateUnifiedCommentIdempotent(ctx, in)
	return row, err
}

// CreateUnifiedCommentIdempotent 同 CreateUnifiedComment，并返回本次是否真的插入新行。
// 幂等重放（同 key 同 payload）返回 created=false，HTTP 层据此回 200 而非 201。
func (r *PostgresRepository) CreateUnifiedCommentIdempotent(ctx context.Context, in CommentCreateInput) (*entity.WysComment, bool, error) {
	if err := ValidateCommentCreate(in); err != nil {
		return nil, false, err
	}
	return r.createUnifiedComment(ctx, in, false)
}

// CreateUnifiedCommentCompat legacy 别名写入：无 client_msg_id、仅根评论。
// 不复用幂等预检查（NULL key 不参与 uq 语义），重复提交按旧行为各自成行。
func (r *PostgresRepository) CreateUnifiedCommentCompat(ctx context.Context, in CommentCreateInput) (*entity.WysComment, error) {
	in.RootID = nil
	in.ReplyToID = nil
	in.ClientMsgID = ""
	if err := validateCommentCreateCompat(in); err != nil {
		return nil, err
	}
	row, _, err := r.createUnifiedComment(ctx, in, true)
	return row, err
}

func (r *PostgresRepository) createUnifiedComment(ctx context.Context, in CommentCreateInput, compat bool) (*entity.WysComment, bool, error) {
	targetType := strings.ToLower(strings.TrimSpace(in.TargetType))
	hash := CanonicalPayloadHash(targetType, in.TargetID, in.AuthorID, in.Content, in.RootID, in.ReplyToID)

	var result *entity.WysComment
	var wasCreated bool
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 1) subject 先锁：所有同 subject 写路径在此串行，杜绝后续 root/target 反向锁序死锁。
		var subject entity.WysCommentSubject
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", in.SubjectID).First(&subject).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("%w: subject", ErrCommentNotFound)
			}
			return err
		}
		if subject.TargetType != targetType || subject.TargetID != in.TargetID {
			return fmt.Errorf("%w: subject target mismatch", ErrCommentInvalid)
		}

		// 2) 幂等预检查（已持 subject 锁，并发创建不会同时到达这里）。
		// legacy 兼容路径无 key，跳过。
		if !compat {
			var existing entity.WysComment
			e := tx.Where("subject_id = ? AND author_id = ? AND client_msg_id = ?",
				in.SubjectID, in.AuthorID, in.ClientMsgID).First(&existing).Error
			if e == nil {
				if existing.PayloadHash == hash {
					result = &existing
					return nil
				}
				return &CommentConflictError{ID: existing.ID}
			}
			if !errors.Is(e, gorm.ErrRecordNotFound) {
				return e
			}
		}

		// 3) 根必须存在且本身是根；reply_to 必须同 subject、同 root，且本身可见（锁同序获取）。
		var root *entity.WysComment
		before := false
		if in.RootID != nil {
			var rc entity.WysComment
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("id = ? AND subject_id = ?", *in.RootID, in.SubjectID).First(&rc).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return fmt.Errorf("%w: root", ErrCommentNotFound)
				}
				return err
			}
			if rc.RootID != nil {
				return fmt.Errorf("%w: root_id must reference a root", ErrCommentInvalid)
			}
			root = &rc
			b, err := commentContainer(tx, in.SubjectID, root)
			if err != nil {
				return err
			}
			before = b
		}
		if in.ReplyToID != nil {
			var rt entity.WysComment
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("id = ? AND subject_id = ?", *in.ReplyToID, in.SubjectID).First(&rt).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return fmt.Errorf("%w: reply_to", ErrCommentNotFound)
				}
				return err
			}
			// 回复目标可见性（已批准口径）：隐藏/删除根的可见后代仍可回复；
			// 被回复目标自身 hidden/deleted 一律拒绝（直接回复隐藏根即被此挡住）。
			if rt.Status != entity.CommentStatusVisible {
				return fmt.Errorf("%w: reply target not visible", ErrCommentInvalid)
			}
			sameRoot := rt.ID == *in.RootID || (rt.RootID != nil && in.RootID != nil && *rt.RootID == *in.RootID)
			if !sameRoot {
				return fmt.Errorf("%w: reply_to must be same subject and same root", ErrCommentInvalid)
			}
		}

		now := time.Now().UTC()
		var msgID *string
		if !compat {
			id := in.ClientMsgID
			msgID = &id
		}
		row := entity.WysComment{
			ID:                    uuid.New(),
			SubjectID:             in.SubjectID,
			RootID:                in.RootID,
			ReplyToID:             in.ReplyToID,
			AuthorID:              in.AuthorID,
			Content:               in.Content,
			LegacyReplyToNickname: in.LegacyReplyToNickname,
			PayloadHash:           hash,
			ClientMsgID:           msgID,
			Status:                entity.CommentStatusVisible,
			LikeCount:             0,
			ReplyCount:            0,
			Score:                 0,
			CreatedAt:             now,
			UpdatedAt:             now,
		}
		if subject.AuthorID != nil && *subject.AuthorID == in.AuthorID {
			row.IsAuthorReply = true
		}
		// 4) 插入兜底：ON CONFLICT DO NOTHING 不报错、不 abort 事务，事务内可安全 re-fetch 胜者。
		res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			if compat {
				return fmt.Errorf("%w: compat insert unexpectedly skipped", ErrCommentConflict)
			}
			var winner entity.WysComment
			if e2 := tx.Where("subject_id = ? AND author_id = ? AND client_msg_id = ?",
				in.SubjectID, in.AuthorID, in.ClientMsgID).First(&winner).Error; e2 == nil {
				if winner.PayloadHash == hash {
					result = &winner
					return nil
				}
				return &CommentConflictError{ID: winner.ID}
			}
			return fmt.Errorf("%w: concurrent insert lost race", ErrCommentConflict)
		}

		// 新评论可见 ⇒ 其所在根的 C(after)=true。root_count 取 C(after)-C(before)。
		subjectUpdates := map[string]any{
			"comment_count":   gorm.Expr("comment_count + 1"),
			"root_count":      gorm.Expr("root_count + ?", containerDelta(before, true)),
			"last_comment_at": now,
			"updated_at":      now,
		}
		if err := tx.Model(&entity.WysCommentSubject{}).Where("id = ?", in.SubjectID).
			Updates(subjectUpdates).Error; err != nil {
			return err
		}
		if root != nil {
			// RHS 用旧行值：reply_count+1 后 score = 2*like_count + 新 reply_count。
			if err := tx.Model(&entity.WysComment{}).Where("id = ?", root.ID).Updates(map[string]any{
				"reply_count": gorm.Expr("reply_count + 1"),
				"score":       gorm.Expr("2 * like_count + reply_count + 1"),
				"updated_at":  now,
			}).Error; err != nil {
				return err
			}
		}
		result = &row
		wasCreated = true
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return result, wasCreated, nil
}

// ListUnifiedRoots 根容器分页；置顶独立通道，游标集合不含置顶项。
func (r *PostgresRepository) ListUnifiedRoots(ctx context.Context, f CommentListFilter) (*CommentPage, error) {
	if f.SubjectID == uuid.Nil {
		return nil, fmt.Errorf("%w: subject_id", ErrCommentInvalid)
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	sort := strings.ToLower(strings.TrimSpace(f.Sort))
	if sort == "" {
		sort = CommentSortLatest
	}
	if sort != CommentSortLatest && sort != CommentSortHot {
		return nil, fmt.Errorf("%w: sort", ErrCommentInvalid)
	}
	cur, err := decodeCommentCursor(f.Cursor)
	if err != nil {
		return nil, err
	}

	var subject entity.WysCommentSubject
	if err := r.db.WithContext(ctx).Select("comment_count", "root_count").
		Where("id = ?", f.SubjectID).First(&subject).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("%w: subject", ErrCommentNotFound)
		}
		return nil, err
	}
	page := &CommentPage{
		List:         []entity.WysComment{},
		TotalVisible: subject.CommentCount,
		TotalRoots:   subject.RootCount,
	}

	var pinned entity.WysComment
	e := r.db.WithContext(ctx).
		Where("subject_id = ? AND root_id IS NULL AND is_pinned = ? AND status = ?",
			f.SubjectID, true, entity.CommentStatusVisible).First(&pinned).Error
	if e == nil {
		page.Pinned = &pinned
	} else if !errors.Is(e, gorm.ErrRecordNotFound) {
		return nil, e
	}

	q := r.db.WithContext(ctx).Table("wys_comments AS c").Select("c.*").
		Where("c.subject_id = ? AND c.root_id IS NULL AND c.is_pinned = false AND "+commentContainerExpr, f.SubjectID)
	if f.Cursor != "" {
		t := commentCursorTime(cur.CreatedAtUS)
		if sort == CommentSortHot {
			q = q.Where(`(c.score < ? OR (c.score = ? AND
                (c.created_at < ? OR (c.created_at = ? AND c.id < ?))))`,
				cur.Score, cur.Score, t, t, cur.ID)
		} else {
			q = q.Where("(c.created_at < ? OR (c.created_at = ? AND c.id < ?))", t, t, cur.ID)
		}
	}
	order := "c.created_at DESC, c.id DESC"
	if sort == CommentSortHot {
		order = "c.score DESC, c.created_at DESC, c.id DESC"
	}
	var rows []entity.WysComment
	if err := q.Order(order).Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) > limit {
		page.HasMore = true
		rows = rows[:limit]
	}
	page.List = rows
	// 已批准信封：末页 next 缺省（空串），不得在 HasMore=false 时仍下发游标。
	if page.HasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		page.NextCursor = encodeCommentCursor(commentCursor{
			Score:       last.Score,
			CreatedAtUS: last.CreatedAt.UnixMicro(),
			ID:          last.ID.String(),
		})
	}
	return page, nil
}

// ListUnifiedReplies 某根下可见后代分页（两层展示的第二层）。
// rootID 不存在 / 非 root（是后代）分别报 NotFound / Invalid，与「存在但暂无可见后代」的空页区分。
func (r *PostgresRepository) ListUnifiedReplies(ctx context.Context, rootID uuid.UUID, cursor string, limit int) (*CommentPage, error) {
	if rootID == uuid.Nil {
		return nil, fmt.Errorf("%w: root_id", ErrCommentInvalid)
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	cur, err := decodeCommentCursor(cursor)
	if err != nil {
		return nil, err
	}
	var root entity.WysComment
	if err := r.db.WithContext(ctx).Select("id", "root_id", "reply_count").
		Where("id = ?", rootID).First(&root).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("%w: root", ErrCommentNotFound)
		}
		return nil, err
	}
	if root.RootID != nil {
		return nil, fmt.Errorf("%w: root_id references a non-root comment", ErrCommentInvalid)
	}
	var total int64
	if err := r.db.WithContext(ctx).Model(&entity.WysComment{}).
		Where("root_id = ? AND status = ?", rootID, entity.CommentStatusVisible).Count(&total).Error; err != nil {
		return nil, err
	}
	page := &CommentPage{List: []entity.WysComment{}, TotalVisible: total, TotalRoots: 0}
	q := r.db.WithContext(ctx).Table("wys_comments AS c").Select("c.*").
		Where("c.root_id = ? AND c.status = ?", rootID, entity.CommentStatusVisible)
	if cursor != "" {
		t := commentCursorTime(cur.CreatedAtUS)
		q = q.Where("(c.created_at > ? OR (c.created_at = ? AND c.id > ?))", t, t, cur.ID)
	}
	var rows []entity.WysComment
	if err := q.Order("c.created_at ASC, c.id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) > limit {
		page.HasMore = true
		rows = rows[:limit]
	}
	page.List = rows
	// 末页 next 缺省（空串），与已批准信封一致。
	if page.HasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		page.NextCursor = encodeCommentCursor(commentCursor{
			Score:       last.Score,
			CreatedAtUS: last.CreatedAt.UnixMicro(),
			ID:          last.ID.String(),
		})
	}
	return page, nil
}

// LikeUnifiedComment 幂等点赞 / 取消点赞；只有根评论参与 score。
// 锁序与创建一致：subject FOR UPDATE → 目标评论 FOR UPDATE；hidden/deleted 内容拒绝新增点赞。
func (r *PostgresRepository) LikeUnifiedComment(
	ctx context.Context,
	commentID uuid.UUID,
	userID string,
	liked bool,
) (*CommentLikeResult, error) {
	if commentID == uuid.Nil || userID == "" {
		return nil, fmt.Errorf("%w: comment/user", ErrCommentInvalid)
	}
	var result *CommentLikeResult
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// 先无锁定位 subject（只取外键），再按 subject → comment 的全局锁序加锁。
		var probe entity.WysComment
		if err := tx.Select("id", "subject_id").Where("id = ?", commentID).First(&probe).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("%w: comment", ErrCommentNotFound)
			}
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", probe.SubjectID).First(&entity.WysCommentSubject{}).Error; err != nil {
			return err
		}
		var c entity.WysComment
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", commentID).First(&c).Error; err != nil {
			return err
		}
		if liked && c.Status != entity.CommentStatusVisible {
			return fmt.Errorf("%w: comment not likeable", ErrCommentInvalid)
		}
		if liked {
			res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&entity.WysCommentLike{
				CommentID: commentID,
				UserID:    userID,
			})
			if res.Error != nil {
				return res.Error
			}
			newCount := c.LikeCount
			if res.RowsAffected > 0 {
				newCount = c.LikeCount + 1
				updates := map[string]any{"like_count": gorm.Expr("like_count + 1"), "updated_at": time.Now().UTC()}
				if c.RootID == nil {
					updates["score"] = gorm.Expr("2 * like_count + reply_count + 2")
				}
				if err := tx.Model(&entity.WysComment{}).Where("id = ?", commentID).Updates(updates).Error; err != nil {
					return err
				}
			}
			result = &CommentLikeResult{ID: commentID, LikeCount: newCount, IsLiked: true}
			return nil
		}

		res := tx.Where("comment_id = ? AND user_id = ?", commentID, userID).Delete(&entity.WysCommentLike{})
		if res.Error != nil {
			return res.Error
		}
		newCount := c.LikeCount
		if res.RowsAffected > 0 {
			if newCount > 0 {
				newCount--
			}
			updates := map[string]any{
				"like_count": gorm.Expr("GREATEST(0, like_count - 1)"),
				"updated_at": time.Now().UTC(),
			}
			if c.RootID == nil {
				updates["score"] = gorm.Expr("2 * GREATEST(0, like_count - 1) + reply_count")
			}
			if err := tx.Model(&entity.WysComment{}).Where("id = ?", commentID).Updates(updates).Error; err != nil {
				return err
			}
		}
		result = &CommentLikeResult{ID: commentID, LikeCount: newCount, IsLiked: false}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
