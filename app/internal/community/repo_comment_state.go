// repo_comment_state.go 统一评论的状态操作：hide/unhide、作者删除与管理员删除、置顶/取消置顶。
//
// 信任边界（重要）：本仓储不做任何权限判定。in.ActorID 仅用于 wys_comment_moderation_log
// 的审计署名；谁能 hide/unhide/mod_delete/pin 由已验证的 service 层（S2）按设计 §6.3
// 派生能力位并校验后才调用。直接持有 CommentStore 的调用方必须自行保证 actor 已鉴权。
//
// 状态机（设计 §4.3/§4.5）：
//
//	visible → hidden            hide      按 hide 口径扣减计数；可见根的置顶级联清除
//	hidden  → visible           unhide    按 hide 口径回加计数
//	visible → deleted           delete / mod_delete：按 hide 口径扣减（作者删除与管理员删除仅审计动作不同）
//	hidden  → deleted           delete / mod_delete：双方均非可见，零增量
//	deleted → 任何状态          终态墓碑：hide/unhide 拒绝（永不复活），delete/mod_delete 幂等空操作
//
// 幂等重放（同状态再来一次）不改计数、不写审计。锁序固定 subject → root → target，
// 与 CreateUnifiedComment / LikeUnifiedComment 同序，全部同 subject 写路径在 subject
// 行锁上串行，不可能形成环。
package community

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"model/entity"
)

// CommentStateInput 状态操作输入。ActorID 必须是已验证身份（service 派生），store 只署名审计。
type CommentStateInput struct {
	CommentID uuid.UUID
	ActorID   string
	Reason    *string
}

// CommentStateResult 状态操作终态。Comment 为操作后的完整行（保留 DB 原文；
// 公开 DTO 的墓碑正文/身份裁剪在 service）。Changed=false 表示幂等重放。
// ReplacedPin 仅在 pin 原子替换时携带被顶掉的旧根 id。
type CommentStateResult struct {
	Comment     entity.WysComment
	Changed     bool
	ReplacedPin *uuid.UUID
}

type statusOutcome int

const (
	outcomeTransition statusOutcome = iota // 状态实际变化：应用 §4.5 增量并写审计
	outcomeNoOp                            // 幂等重放：返回终态行，不动计数/审计
	outcomeRefuse                          // 终态墓碑不允许离开 deleted
)

// policy 下标 0/1/2 对应旧状态 visible/hidden/deleted。
func hidePolicy() [3]statusOutcome {
	return [3]statusOutcome{outcomeTransition, outcomeNoOp, outcomeRefuse}
}
func unhidePolicy() [3]statusOutcome {
	return [3]statusOutcome{outcomeNoOp, outcomeTransition, outcomeRefuse}
}
func deletePolicy() [3]statusOutcome {
	return [3]statusOutcome{outcomeTransition, outcomeTransition, outcomeNoOp}
}

func statusSlot(status int16) int {
	switch status {
	case entity.CommentStatusVisible:
		return 0
	case entity.CommentStatusHidden:
		return 1
	case entity.CommentStatusDeleted:
		return 2
	}
	return -1
}

func (r *PostgresRepository) HideUnifiedComment(ctx context.Context, in CommentStateInput) (*CommentStateResult, error) {
	return r.transitionUnifiedComment(ctx, in, entity.CommentStatusHidden, entity.CommentActionHide, hidePolicy())
}

func (r *PostgresRepository) UnhideUnifiedComment(ctx context.Context, in CommentStateInput) (*CommentStateResult, error) {
	return r.transitionUnifiedComment(ctx, in, entity.CommentStatusVisible, entity.CommentActionUnhide, unhidePolicy())
}

// DeleteUnifiedComment 作者删除（终态墓碑）。幂等重放返回原墓碑，不加审计、不改计数。
func (r *PostgresRepository) DeleteUnifiedComment(ctx context.Context, in CommentStateInput) (*CommentStateResult, error) {
	return r.transitionUnifiedComment(ctx, in, entity.CommentStatusDeleted, entity.CommentActionDelete, deletePolicy())
}

// ModDeleteUnifiedComment 管理员删除（终态墓碑），与作者删除共用状态机、审计动作区分。
func (r *PostgresRepository) ModDeleteUnifiedComment(ctx context.Context, in CommentStateInput) (*CommentStateResult, error) {
	return r.transitionUnifiedComment(ctx, in, entity.CommentStatusDeleted, entity.CommentActionModDelete, deletePolicy())
}

// lockForStateOp 统一评论写路径的固定锁序：无锁 probe 取归属 → subject FOR UPDATE →
// root FOR UPDATE（目标是根时与 target 同行）→ target FOR UPDATE。
func lockForStateOp(tx *gorm.DB, commentID uuid.UUID) (target, root entity.WysComment, err error) {
	var probe entity.WysComment
	if e := tx.Select("id", "subject_id", "root_id").
		Where("id = ?", commentID).First(&probe).Error; e != nil {
		if errors.Is(e, gorm.ErrRecordNotFound) {
			return probe, probe, fmt.Errorf("%w: comment", ErrCommentNotFound)
		}
		return probe, probe, e
	}
	if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ?", probe.SubjectID).First(&entity.WysCommentSubject{}).Error; e != nil {
		return probe, probe, e
	}
	if probe.RootID != nil {
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", *probe.RootID).First(&root).Error; e != nil {
			return probe, root, e
		}
	}
	if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ?", commentID).First(&target).Error; e != nil {
		return probe, root, e
	}
	if probe.RootID == nil {
		root = target
	}
	return target, root, nil
}

// transitionUnifiedComment 状态迁移共用核：先算 C(before)，改状态，再算 C(after)，
// 增量取 containerDelta。IDs / root_id / reply_to_id / author_id / payload_hash / 正文
// 一律不碰（状态操作只允许改 status / is_pinned / 计数 / updated_at）。
func (r *PostgresRepository) transitionUnifiedComment(
	ctx context.Context,
	in CommentStateInput,
	newStatus int16,
	auditAction string,
	policy [3]statusOutcome,
) (*CommentStateResult, error) {
	if in.CommentID == uuid.Nil || in.ActorID == "" {
		return nil, fmt.Errorf("%w: comment/actor required", ErrCommentInvalid)
	}
	if in.Reason != nil {
		if err := validateCommentReason(*in.Reason); err != nil {
			return nil, err
		}
	}
	var result *CommentStateResult
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		target, rootRow, err := lockForStateOp(tx, in.CommentID)
		if err != nil {
			return err
		}
		result = &CommentStateResult{Comment: target}

		slot := statusSlot(target.Status)
		if slot < 0 {
			return fmt.Errorf("%w: unknown status %d", ErrCommentInvalid, target.Status)
		}
		switch policy[slot] {
		case outcomeNoOp:
			return nil
		case outcomeRefuse:
			return fmt.Errorf("%w: deleted comment is terminal, %s refused", ErrCommentInvalid, auditAction)
		}

		// C(before)：迁移前的根容器真值（目标行此时仍是旧状态）。
		beforeC, err := commentContainer(tx, target.SubjectID, &rootRow)
		if err != nil {
			return err
		}

		now := time.Now().UTC()
		updates := map[string]any{"status": newStatus, "updated_at": now}
		// 终态墓碑同时落删除时间（回填用 deleted_at 映射 status=2，两边语义一致）。
		if newStatus == entity.CommentStatusDeleted {
			updates["deleted_at"] = now
		}
		if target.RootID == nil {
			// 根离开可见态必须同语句清置顶：ck_comment_pin_root_visible 是逐语句行级 CHECK，
			// 先改 status 再单独清 pin 会撞 CHECK；unhide 行的 is_pinned 本就必为 false。
			updates["is_pinned"] = false
		}
		res := tx.Model(&entity.WysComment{}).
			Where("id = ? AND status = ?", target.ID, target.Status).
			Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return fmt.Errorf("%w: concurrent status change", ErrCommentConflict)
		}

		// C(after)：根迁移用新状态副本参与判定；后代迁移后子查询直接看到新状态。
		afterRoot := rootRow
		if target.RootID == nil {
			afterRoot.Status = newStatus
		}
		afterC, err := commentContainer(tx, target.SubjectID, &afterRoot)
		if err != nil {
			return err
		}

		// subject 增量：仅 visible↔非visible 改变可见内容数（hidden→deleted 为 0）。
		var subjectDelta int64
		switch {
		case target.Status == entity.CommentStatusVisible:
			subjectDelta = -1
		case newStatus == entity.CommentStatusVisible:
			subjectDelta = 1
		}
		if err := tx.Model(&entity.WysCommentSubject{}).Where("id = ?", target.SubjectID).
			Updates(map[string]any{
				"comment_count": gorm.Expr("comment_count + ?", subjectDelta),
				"root_count":    gorm.Expr("root_count + ?", containerDelta(beforeC, afterC)),
				"updated_at":    now,
			}).Error; err != nil {
			return err
		}

		if target.RootID != nil {
			// 后代迁移：根 reply_count ±1，score 恒等式重算（RHS 全部取旧行值）。
			var rootDelta int64
			switch {
			case target.Status == entity.CommentStatusVisible:
				rootDelta = -1
			case newStatus == entity.CommentStatusVisible:
				rootDelta = 1
			}
			if err := tx.Model(&entity.WysComment{}).Where("id = ?", rootRow.ID).Updates(map[string]any{
				"reply_count": gorm.Expr("reply_count + ?", rootDelta),
				"score":       gorm.Expr("2 * like_count + reply_count + ?", rootDelta),
				"updated_at":  now,
			}).Error; err != nil {
				return err
			}
		}

		if err := tx.Create(&entity.WysCommentModerationLog{
			CommentID: target.ID,
			ActorID:   in.ActorID,
			Action:    auditAction,
			Reason:    in.Reason,
		}).Error; err != nil {
			return err
		}

		var fresh entity.WysComment
		if err := tx.Where("id = ?", target.ID).First(&fresh).Error; err != nil {
			return err
		}
		result.Comment = fresh
		result.Changed = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// PinUnifiedComment 仅可见根可置顶；每 subject 至多一条可见置顶（DB CHECK + 部分唯一索引兜底）。
// 已有其他置顶根时在同一事务内原子替换（先 unpin 旧根并写 unpin 审计，再 pin 新根）。
func (r *PostgresRepository) PinUnifiedComment(ctx context.Context, in CommentStateInput) (*CommentStateResult, error) {
	if in.CommentID == uuid.Nil || in.ActorID == "" {
		return nil, fmt.Errorf("%w: comment/actor required", ErrCommentInvalid)
	}
	if in.Reason != nil {
		if err := validateCommentReason(*in.Reason); err != nil {
			return nil, err
		}
	}
	var result *CommentStateResult
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		target, _, err := lockForStateOp(tx, in.CommentID)
		if err != nil {
			return err
		}
		result = &CommentStateResult{Comment: target}
		if target.RootID != nil {
			return fmt.Errorf("%w: only roots can be pinned", ErrCommentInvalid)
		}
		if target.Status != entity.CommentStatusVisible {
			return fmt.Errorf("%w: only visible roots can be pinned", ErrCommentInvalid)
		}
		if target.IsPinned {
			return nil // 幂等重放：已是置顶根，不加审计
		}
		now := time.Now().UTC()

		var old entity.WysComment
		e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("subject_id = ? AND root_id IS NULL AND is_pinned = ? AND status = ?",
				target.SubjectID, true, entity.CommentStatusVisible).First(&old).Error
		if e == nil {
			if err := tx.Model(&entity.WysComment{}).
				Where("id = ? AND is_pinned", old.ID).
				Update("is_pinned", false).Error; err != nil {
				return err
			}
			if err := tx.Create(&entity.WysCommentModerationLog{
				CommentID: old.ID,
				ActorID:   in.ActorID,
				Action:    entity.CommentActionUnpin,
				Reason:    in.Reason,
			}).Error; err != nil {
				return err
			}
			result.ReplacedPin = &old.ID
		} else if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}

		res := tx.Model(&entity.WysComment{}).
			Where("id = ? AND root_id IS NULL AND status = ? AND is_pinned = ?",
				target.ID, entity.CommentStatusVisible, false).
			Updates(map[string]any{"is_pinned": true, "updated_at": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return fmt.Errorf("%w: concurrent pin race", ErrCommentConflict)
		}
		if err := tx.Create(&entity.WysCommentModerationLog{
			CommentID: target.ID,
			ActorID:   in.ActorID,
			Action:    entity.CommentActionPin,
			Reason:    in.Reason,
		}).Error; err != nil {
			return err
		}
		var fresh entity.WysComment
		if err := tx.Where("id = ?", target.ID).First(&fresh).Error; err != nil {
			return err
		}
		result.Comment = fresh
		result.Changed = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// UnpinUnifiedComment 清除置顶。非根报 Invalid；未置顶为幂等空操作（不加审计）。
func (r *PostgresRepository) UnpinUnifiedComment(ctx context.Context, in CommentStateInput) (*CommentStateResult, error) {
	if in.CommentID == uuid.Nil || in.ActorID == "" {
		return nil, fmt.Errorf("%w: comment/actor required", ErrCommentInvalid)
	}
	if in.Reason != nil {
		if err := validateCommentReason(*in.Reason); err != nil {
			return nil, err
		}
	}
	var result *CommentStateResult
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		target, _, err := lockForStateOp(tx, in.CommentID)
		if err != nil {
			return err
		}
		result = &CommentStateResult{Comment: target}
		if target.RootID != nil {
			return fmt.Errorf("%w: only roots can be unpinned", ErrCommentInvalid)
		}
		if !target.IsPinned {
			return nil
		}
		res := tx.Model(&entity.WysComment{}).
			Where("id = ? AND is_pinned", target.ID).
			Update("is_pinned", false)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return fmt.Errorf("%w: concurrent unpin race", ErrCommentConflict)
		}
		if err := tx.Create(&entity.WysCommentModerationLog{
			CommentID: target.ID,
			ActorID:   in.ActorID,
			Action:    entity.CommentActionUnpin,
			Reason:    in.Reason,
		}).Error; err != nil {
			return err
		}
		var fresh entity.WysComment
		if err := tx.Where("id = ?", target.ID).First(&fresh).Error; err != nil {
			return err
		}
		result.Comment = fresh
		result.Changed = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
