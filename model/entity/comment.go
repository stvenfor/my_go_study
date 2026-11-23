// comment.go 统一评论实体（帖子 / 视频 / 文章共用一个 subject）。
//
// 对应设计：docs/superpowers/specs/2026-11-19-unified-comments-design.md。
// 本文件只声明结构 / 常量 / 纯函数，不含任何仓储行为。
package entity

import (
	"time"

	"github.com/google/uuid"
)

// 评论状态。deleted 是终态墓碑，不能被 unhide 复活。
const (
	CommentStatusVisible int16 = 0
	CommentStatusHidden  int16 = 1
	CommentStatusDeleted int16 = 2
)

// 审核动作（写入 wys_comment_moderation_log.action）。mod_delete 与作者 delete 区分审计。
const (
	CommentActionHide      = "hide"
	CommentActionUnhide    = "unhide"
	CommentActionPin       = "pin"
	CommentActionUnpin     = "unpin"
	CommentActionDelete    = "delete"
	CommentActionModDelete = "mod_delete"
)

// CommentTargetType 统一评论主体允许的目标类型。
const (
	CommentTargetPost    = "post"
	CommentTargetVideo   = "video"
	CommentTargetArticle = "article"
)

// CommentScore 根评论的权威评分：2*likes + 可见后代数。
// 仅根有效；非根的 score 与 reply_count 恒为 0。
func CommentScore(likeCount, replyCount int64) int64 {
	return 2*likeCount + replyCount
}

// WysCommentSubject 评论主体。target_type + target_id 复合唯一（与迁移 uq_comment_subject_target 一致）。
// author_id 为 NULL 表示目标已不存在（孤儿 subject）时作者真实未知，禁止填占位 actor。
type WysCommentSubject struct {
	ID            uuid.UUID `gorm:"type:uuid;primaryKey"`
	TargetType    string    `gorm:"type:varchar(16);not null;uniqueIndex:uq_comment_subject_target,priority:1"`
	TargetID      uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:uq_comment_subject_target,priority:2"`
	AuthorID      *string   `gorm:"column:author_id;type:varchar(64)"`
	CommentCount  int64     `gorm:"not null;default:0"`
	RootCount     int64     `gorm:"not null;default:0"`
	LastCommentAt *time.Time
	CreatedAt     time.Time `gorm:"autoCreateTime"`
	UpdatedAt     time.Time `gorm:"autoUpdateTime"`
}

func (WysCommentSubject) TableName() string { return "wys_comment_subjects" }

// WysComment 统一评论。两层扁平：root_id 指向根，reply_to_id 指向真实被回复评论；无 parent_id/depth。
// is_pinned 只允许 root_id IS NULL 且 status=0（DB CHECK + 每主体部分唯一索引）。
// 索引标签只保留 GORM 能等价表达的复合索引（idx_comments_descendants / idx_comments_author），
// 与迁移 SQL 同名同列序；部分唯一索引、复合自 FK、latest/hot 部分索引由迁移单独创建，避免 autoMigrate 分叉。
type WysComment struct {
	ID                    uuid.UUID  `gorm:"type:uuid;primaryKey;index:idx_comments_descendants,priority:4"`
	SubjectID             uuid.UUID  `gorm:"type:uuid;not null;index:idx_comments_descendants,priority:1"`
	RootID                *uuid.UUID `gorm:"type:uuid;index:idx_comments_descendants,priority:2"`
	ReplyToID             *uuid.UUID `gorm:"type:uuid"`
	AuthorID              string     `gorm:"column:author_id;type:varchar(64);not null;index:idx_comments_author,priority:1"`
	Content               string     `gorm:"type:text;not null"`
	LegacyReplyToNickname *string    `gorm:"type:varchar(100)"`
	PayloadHash           string     `gorm:"type:char(64);not null"`
	ClientMsgID           *string    `gorm:"type:varchar(64)"`
	IsAuthorReply         bool       `gorm:"not null;default:false"`
	IsPinned              bool       `gorm:"not null;default:false"`
	Status                int16      `gorm:"not null;default:0"`
	LikeCount             int64      `gorm:"not null;default:0"`
	ReplyCount            int64      `gorm:"not null;default:0"`
	Score                 int64      `gorm:"not null;default:0"`
	DeletedAt             *time.Time
	CreatedAt             time.Time `gorm:"autoCreateTime;index:idx_comments_descendants,priority:3;index:idx_comments_author,priority:2,sort:desc"`
	UpdatedAt             time.Time `gorm:"autoUpdateTime"`
}

func (WysComment) TableName() string { return "wys_comments" }

// WysCommentLike 评论点赞（只有 like；dislike 是未来另一次 DDL 的新功能）。
type WysCommentLike struct {
	CommentID uuid.UUID `gorm:"type:uuid;primaryKey"`
	UserID    string    `gorm:"column:user_id;type:varchar(64);primaryKey"`
	CreatedAt time.Time `gorm:"autoCreateTime"`
}

func (WysCommentLike) TableName() string { return "wys_comment_likes" }

// WysCommentModerationLog 审核 / 置顶 / 删除审计。复合索引与迁移同名同列序。
type WysCommentModerationLog struct {
	ID        int64     `gorm:"primaryKey;autoIncrement"`
	CommentID uuid.UUID `gorm:"type:uuid;not null;index:idx_comment_moderation_comment,priority:1"`
	ActorID   string    `gorm:"column:actor_id;type:varchar(64);not null;index:idx_comment_moderation_actor,priority:1"`
	Action    string    `gorm:"type:varchar(24);not null"`
	Reason    *string   `gorm:"type:varchar(255)"`
	CreatedAt time.Time `gorm:"autoCreateTime;index:idx_comment_moderation_comment,priority:2,sort:desc;index:idx_comment_moderation_actor,priority:2,sort:desc"`
}

func (WysCommentModerationLog) TableName() string { return "wys_comment_moderation_log" }
