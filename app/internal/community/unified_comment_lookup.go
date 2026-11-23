// unified_comment_lookup.go 统一评论的读取型仓储契约与真实 PG 实现。
//
// 与 CommentStore 分工：CommentStore 负责写路径（创建/状态/点赞），本文件负责
// 目标解析与批量装配——目标存在性/公开可见性、subject 定位、按 ID 批量取评论、
// 批量点赞态、legacy 别名所需的扁平列表、feed 预览批读。全部批量查询，DTO 装配
// 不允许逐条查库（设计 §5.3）。
//
// 目标可见性口径（服务端唯一真相，绝不信任客户端）：
//   - post   ：wys_posts.deleted_at IS NULL
//   - video  ：status = ShortVideoStatusNormal 且 deleted_at IS NULL
//   - article：status = ArticleStatusPublished 且 deleted_at IS NULL
//
// 不存在与不可见一律 ErrCommentTargetMissing（HTTP 404），不向调用方泄露存在性。
package community

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"model/entity"
)

// CommentTarget 已解析的统一评论目标（存在且公开可见）。
// AuthorID 来自目标行本身（真实作者）；*string 为 nil 表示作者列缺失，绝不伪造。
type CommentTarget struct {
	SubjectID     uuid.UUID
	SubjectExists bool
	TargetType    string
	TargetID      uuid.UUID
	AuthorID      *string
}

// CommentSummary feed 预览批读结果：可见内容总数 + 最新可见评论（升序）。
type CommentSummary struct {
	Count   int64
	Preview []entity.WysComment
}

// CommentLookup 统一评论读取契约（由 *PostgresRepository 实现，与 CommentStore 并行）。
type CommentLookup interface {
	// ResolveCommentTarget 校验目标真实存在且公开可见，并返回确定性 subject id。
	ResolveCommentTarget(ctx context.Context, targetType string, targetID uuid.UUID) (*CommentTarget, error)
	CommentByID(ctx context.Context, id uuid.UUID) (*entity.WysComment, error)
	CommentSubjectByID(ctx context.Context, id uuid.UUID) (*entity.WysCommentSubject, error)
	// FindCommentByClientMsgID 幂等重放预检查；未命中返回 (nil, nil)。
	FindCommentByClientMsgID(ctx context.Context, subjectID uuid.UUID, authorID, clientMsgID string) (*entity.WysComment, error)
	CommentsByIDs(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]entity.WysComment, error)
	LikedCommentIDs(ctx context.Context, userID string, ids []uuid.UUID) (map[uuid.UUID]bool, error)
	// ListUnifiedFlat legacy 别名用：可见评论的扁平时间序（旧 API 无层级）。
	ListUnifiedFlat(ctx context.Context, subjectID uuid.UUID, offset, limit int) ([]entity.WysComment, int64, error)
	// PostCommentSummaries feed 预览批读：一次查全部帖子，无 N+1。
	PostCommentSummaries(ctx context.Context, subjectIDs []uuid.UUID, previewLimit int) (map[uuid.UUID]CommentSummary, error)
}

var _ CommentLookup = (*PostgresRepository)(nil)

// ResolveCommentTarget 按 target_type 走真实目标表的存在性 + 公开可见谓词。
func (r *PostgresRepository) ResolveCommentTarget(ctx context.Context, targetType string, targetID uuid.UUID) (*CommentTarget, error) {
	t := strings.ToLower(strings.TrimSpace(targetType))
	if targetID == uuid.Nil {
		return nil, fmt.Errorf("%w: target_id", ErrCommentInvalid)
	}
	var authorID string
	var row *gorm.DB
	switch t {
	case entity.CommentTargetPost:
		row = r.db.WithContext(ctx).Raw(
			`SELECT user_id FROM wys_posts WHERE id = ? AND deleted_at IS NULL`, targetID)
	case entity.CommentTargetVideo:
		row = r.db.WithContext(ctx).Raw(
			`SELECT user_id FROM wys_short_videos WHERE id = ? AND status = ? AND deleted_at IS NULL`,
			targetID, entity.ShortVideoStatusNormal)
	case entity.CommentTargetArticle:
		row = r.db.WithContext(ctx).Raw(
			`SELECT author_id FROM wys_articles WHERE id = ? AND status = ? AND deleted_at IS NULL`,
			targetID, entity.ArticleStatusPublished)
	default:
		return nil, fmt.Errorf("%w: target_type", ErrCommentInvalid)
	}
	// 用 Row().Scan 一次取值并在返回前释放连接：目标行游标若跨到下面的 subject
	// 查询，池上限为 1 时会自我饿死（第二条查询等不到连接直到 ctx 超时）。
	if err := row.Row().Scan(&authorID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrCommentTargetMissing
		}
		return nil, err
	}
	subjectID := DeterministicCommentSubjectID(t, targetID)
	var existing entity.WysCommentSubject
	e := r.db.WithContext(ctx).Select("id").Where("id = ?", subjectID).First(&existing).Error
	if e != nil && !errors.Is(e, gorm.ErrRecordNotFound) {
		return nil, e
	}
	target := &CommentTarget{
		SubjectID:     subjectID,
		SubjectExists: e == nil,
		TargetType:    t,
		TargetID:      targetID,
	}
	if authorID != "" {
		target.AuthorID = &authorID
	}
	return target, nil
}

func (r *PostgresRepository) CommentByID(ctx context.Context, id uuid.UUID) (*entity.WysComment, error) {
	var c entity.WysComment
	if err := r.db.WithContext(ctx).Where("id = ?", id).First(&c).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("%w: comment", ErrCommentNotFound)
		}
		return nil, err
	}
	return &c, nil
}

func (r *PostgresRepository) CommentSubjectByID(ctx context.Context, id uuid.UUID) (*entity.WysCommentSubject, error) {
	var s entity.WysCommentSubject
	if err := r.db.WithContext(ctx).Where("id = ?", id).First(&s).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("%w: subject", ErrCommentNotFound)
		}
		return nil, err
	}
	return &s, nil
}

func (r *PostgresRepository) FindCommentByClientMsgID(ctx context.Context, subjectID uuid.UUID, authorID, clientMsgID string) (*entity.WysComment, error) {
	if subjectID == uuid.Nil || authorID == "" || clientMsgID == "" {
		return nil, nil
	}
	var c entity.WysComment
	err := r.db.WithContext(ctx).
		Where("subject_id = ? AND author_id = ? AND client_msg_id = ?", subjectID, authorID, clientMsgID).
		First(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (r *PostgresRepository) CommentsByIDs(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]entity.WysComment, error) {
	out := make(map[uuid.UUID]entity.WysComment, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var rows []entity.WysComment
	if err := r.db.WithContext(ctx).Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, c := range rows {
		out[c.ID] = c
	}
	return out, nil
}

func (r *PostgresRepository) LikedCommentIDs(ctx context.Context, userID string, ids []uuid.UUID) (map[uuid.UUID]bool, error) {
	out := make(map[uuid.UUID]bool, len(ids))
	if userID == "" || len(ids) == 0 {
		return out, nil
	}
	var likes []entity.WysCommentLike
	if err := r.db.WithContext(ctx).
		Where("user_id = ? AND comment_id IN ?", userID, ids).
		Find(&likes).Error; err != nil {
		return nil, err
	}
	for _, l := range likes {
		out[l.CommentID] = true
	}
	return out, nil
}

func (r *PostgresRepository) ListUnifiedFlat(ctx context.Context, subjectID uuid.UUID, offset, limit int) ([]entity.WysComment, int64, error) {
	if subjectID == uuid.Nil {
		return nil, 0, fmt.Errorf("%w: subject_id", ErrCommentInvalid)
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	var total int64
	if err := r.db.WithContext(ctx).Model(&entity.WysComment{}).
		Where("subject_id = ? AND status = ?", subjectID, entity.CommentStatusVisible).
		Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []entity.WysComment
	if err := r.db.WithContext(ctx).
		Where("subject_id = ? AND status = ?", subjectID, entity.CommentStatusVisible).
		Order("created_at ASC, id ASC").
		Offset(offset).Limit(limit).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	return rows, total, nil
}

func (r *PostgresRepository) PostCommentSummaries(ctx context.Context, subjectIDs []uuid.UUID, previewLimit int) (map[uuid.UUID]CommentSummary, error) {
	out := make(map[uuid.UUID]CommentSummary, len(subjectIDs))
	if len(subjectIDs) == 0 {
		return out, nil
	}
	if previewLimit <= 0 {
		previewLimit = 2
	}
	var subjects []entity.WysCommentSubject
	if err := r.db.WithContext(ctx).Select("id", "comment_count").
		Where("id IN ?", subjectIDs).Find(&subjects).Error; err != nil {
		return nil, err
	}
	for _, s := range subjects {
		out[s.ID] = CommentSummary{Count: s.CommentCount, Preview: []entity.WysComment{}}
	}
	var rows []entity.WysComment
	if err := r.db.WithContext(ctx).Raw(`
		SELECT id, subject_id, root_id, reply_to_id, author_id, content,
		       legacy_reply_to_nickname, payload_hash, client_msg_id, is_author_reply,
		       is_pinned, status, like_count, reply_count, score,
		       deleted_at, created_at, updated_at
		FROM (
			SELECT c.*, row_number() OVER (
				PARTITION BY c.subject_id ORDER BY c.created_at DESC, c.id DESC
			) AS rn
			FROM wys_comments c
			WHERE c.subject_id IN ? AND c.status = ?
		) c
		WHERE c.rn <= ?
		ORDER BY c.subject_id, c.created_at ASC, c.id ASC`, subjectIDs, entity.CommentStatusVisible, previewLimit).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	for _, c := range rows {
		s := out[c.SubjectID]
		s.Preview = append(s.Preview, c)
		out[c.SubjectID] = s
	}
	return out, nil
}
