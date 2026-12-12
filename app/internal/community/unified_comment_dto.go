// unified_comment_dto.go 统一评论公开 DTO 与信封（设计 §7，字段名冻结）。
//
// 公开 DTO 的裁剪规则（设计 §4.3）：hidden/deleted 正文一律空串；deleted 清空
// author 与 reply_to_author/legacy 回复昵称等身份信息。DB 原文只保留在仓储层。
package community

// UnifiedCommentAuthorDTO 评论作者。is_author 表示本条由目标作者发出。
type UnifiedCommentAuthorDTO struct {
	UserID   string `json:"user_id"`
	Nickname string `json:"nickname"`
	Avatar   string `json:"avatar"`
	IsAuthor bool   `json:"is_author"`
}

// UnifiedCommentDTO 统一评论公开读模型。
type UnifiedCommentDTO struct {
	ID                    string                   `json:"id"`
	SubjectID             string                   `json:"subject_id"`
	TargetType            string                   `json:"target_type"`
	TargetID              string                   `json:"target_id"`
	RootID                *string                  `json:"root_id"`
	ReplyToID             *string                  `json:"reply_to_id"`
	Author                UnifiedCommentAuthorDTO  `json:"author"`
	Content               string                   `json:"content"`
	ContentState          string                   `json:"content_state"`
	LegacyReplyToNickname *string                  `json:"legacy_reply_to_nickname"`
	ReplyToAuthor         *UnifiedCommentAuthorDTO `json:"reply_to_author"`
	IsPinned              bool                     `json:"is_pinned"`
	IsAuthorReply         bool                     `json:"is_author_reply"`
	LikeCount             int64                    `json:"like_count"`
	ReplyCount            int64                    `json:"reply_count"`
	IsLiked               bool                     `json:"is_liked"`
	CanReply              bool                     `json:"can_reply"`
	CanLike               bool                     `json:"can_like"`
	CanDelete             bool                     `json:"can_delete"`
	CanPin                bool                     `json:"can_pin"`
	CanModerate           bool                     `json:"can_moderate"`
	CreatedAt             string                   `json:"created_at"`
	UpdatedAt             string                   `json:"updated_at"`
}

// UnifiedCommentCursorDTO 唯一嵌套游标：next 为 null 或 token，has_more 与之一致。
type UnifiedCommentCursorDTO struct {
	Next    *string `json:"next"`
	HasMore bool    `json:"has_more"`
}

// UnifiedCommentListDTO 根列表 / 后代列表共用信封。
type UnifiedCommentListDTO struct {
	List         []UnifiedCommentDTO     `json:"list"`
	Pinned       *UnifiedCommentDTO      `json:"pinned"`
	Cursor       UnifiedCommentCursorDTO `json:"cursor"`
	TotalVisible int64                   `json:"total_visible"`
	TotalRoots   int64                   `json:"total_roots"`
}

// UnifiedLikeDTO 点赞片段。
type UnifiedLikeDTO struct {
	ID        string `json:"id"`
	LikeCount int64  `json:"like_count"`
	IsLiked   bool   `json:"is_liked"`
}

// UnifiedPinDTO 置顶片段。
type UnifiedPinDTO struct {
	ID       string `json:"id"`
	IsPinned bool   `json:"is_pinned"`
}

// UnifiedStatusDTO 状态变更片段（delete / moderation）。
type UnifiedStatusDTO struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}
