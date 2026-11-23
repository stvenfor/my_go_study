// comment_store.go 统一评论的**附加式**仓储契约与纯函数。
//
// 重要：本文件不修改既有 Repository 接口，也不触碰 service.go；
// 旧 service / 现有 stub 测试必须继续编译。S2 才把 service 切到本接口。
package community

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"model/entity"
)

// 评论域独立错误，与既有 ErrNotFound 并存，避免改动 legacy 语义。
var (
	ErrCommentInvalid       = errors.New("comment: invalid params")
	ErrCommentNotFound      = errors.New("comment: not found")
	ErrCommentTargetMissing = errors.New("comment: target not found")
	ErrCommentConflict      = errors.New("comment: payload conflict")
)

// CommentConflictError 同一 client_msg_id 配不同载荷（HTTP 409）。
type CommentConflictError struct {
	ID uuid.UUID
}

func (e *CommentConflictError) Error() string {
	return "comment: client_msg_id payload conflict: " + e.ID.String()
}
func (e *CommentConflictError) Unwrap() error { return ErrCommentConflict }

const (
	CommentSortLatest = "latest"
	CommentSortHot    = "hot"
)

// 输入上界与 DB 列宽/CHECK 保持一致（char_length 按字符计，Go 侧按 rune 计）。
// content 先卡原始 rune 数：PG btrim 只去空格，"\t"/"\n" 边界会让 raw 超限但 trim 后
// 看似合法的请求落到 SQL 层 500，必须在入库前拒绝。
const (
	maxCommentContentRunes      = 2000
	maxCommentClientMsgIDRunes  = 64
	maxCommentReasonRunes       = 255
	maxLegacyReplyNicknameRunes = 100
)

// CommentCreateInput 创建新评论的最小输入。root/reply_to 必须同 subject 且同 root（服务层校验）。
// SubjectAuthorID 为 nil 表示目标已不存在（孤儿 subject），不填占位作者。
type CommentCreateInput struct {
	SubjectID       uuid.UUID
	TargetType      string
	TargetID        uuid.UUID
	SubjectAuthorID *string
	AuthorID        string
	Content         string
	RootID          *uuid.UUID
	ReplyToID       *uuid.UUID
	ClientMsgID     string
	// LegacyReplyToNickname 仅 legacy 兼容创建路径使用（旧 API 的纯文本回复对象）。
	LegacyReplyToNickname *string
}

// CommentListFilter 根列表查询条件。Cursor 为空表示首页。
type CommentListFilter struct {
	SubjectID uuid.UUID
	Sort      string // latest | hot
	Cursor    string
	Limit     int
}

// CommentPage 统一的分页结果（与 API 信封一一对应）。
// Pinned 独立于分页集合；TotalVisible 是可见内容数，TotalRoots 是容器数 C(r)=true。
type CommentPage struct {
	List         []entity.WysComment
	Pinned       *entity.WysComment
	NextCursor   string
	HasMore      bool
	TotalVisible int64
	TotalRoots   int64
}

// CommentLikeResult 对齐现有帖子点赞片段风格。
type CommentLikeResult struct {
	ID        uuid.UUID
	LikeCount int64
	IsLiked   bool
}

// CommentStore 统一评论仓储（附加接口，由 *PostgresRepository 在新文件实现）。
type CommentStore interface {
	EnsureSubject(ctx context.Context, subjectID uuid.UUID, targetType string, targetID uuid.UUID, authorID *string) error
	// 名称带 Unified 是刻意的：legacy Repository 已有 CreateComment/ListComments，
	// Go 不支持方法重载，新增接口必须用不同名字，旧签名保持不变。
	CreateUnifiedComment(ctx context.Context, in CommentCreateInput) (*entity.WysComment, error)
	// CreateUnifiedCommentIdempotent 同 CreateUnifiedComment，但额外返回本次是否真的
	// 插入了新行（false = 同 client_msg_id 幂等重放）。HTTP 201/200 由此决定。
	CreateUnifiedCommentIdempotent(ctx context.Context, in CommentCreateInput) (*entity.WysComment, bool, error)
	// CreateUnifiedCommentCompat legacy 别名写入：无 client_msg_id、仅根评论、可带旧回复昵称。
	// 与幂等路径刻意分离，不产生 payload_hash 冲突语义。
	CreateUnifiedCommentCompat(ctx context.Context, in CommentCreateInput) (*entity.WysComment, error)
	ListUnifiedRoots(ctx context.Context, f CommentListFilter) (*CommentPage, error)
	ListUnifiedReplies(ctx context.Context, rootID uuid.UUID, cursor string, limit int) (*CommentPage, error)
	LikeUnifiedComment(ctx context.Context, commentID uuid.UUID, userID string, liked bool) (*CommentLikeResult, error)

	// 状态操作（S1b，repo_comment_state.go）。信任边界：store 不做权限判定，
	// in.ActorID 仅用于审计署名；能力派生与校验在已验证的 service 层（S2）。
	HideUnifiedComment(ctx context.Context, in CommentStateInput) (*CommentStateResult, error)
	UnhideUnifiedComment(ctx context.Context, in CommentStateInput) (*CommentStateResult, error)
	DeleteUnifiedComment(ctx context.Context, in CommentStateInput) (*CommentStateResult, error)
	ModDeleteUnifiedComment(ctx context.Context, in CommentStateInput) (*CommentStateResult, error)
	PinUnifiedComment(ctx context.Context, in CommentStateInput) (*CommentStateResult, error)
	UnpinUnifiedComment(ctx context.Context, in CommentStateInput) (*CommentStateResult, error)
}

// canonicalPayload 固定字段顺序，JSON 编码天然定长且无分隔符歧义。
type canonicalPayload struct {
	TargetType string `json:"target_type"`
	TargetID   string `json:"target_id"`
	AuthorID   string `json:"author_id"`
	Content    string `json:"content"`
	RootID     string `json:"root_id"`
	ReplyToID  string `json:"reply_to_id"`
}

func uuidString(id *uuid.UUID) string {
	if id == nil {
		return ""
	}
	return id.String()
}

// CanonicalPayloadHash 对创建请求算 SHA-256（hex）。
// 用固定结构体 JSON 而非 "a|b|c" 拼接：内容含分隔符也不会歧义。
func CanonicalPayloadHash(targetType string, targetID uuid.UUID, authorID, content string, rootID, replyToID *uuid.UUID) string {
	raw, err := json.Marshal(canonicalPayload{
		TargetType: strings.ToLower(strings.TrimSpace(targetType)),
		TargetID:   targetID.String(),
		AuthorID:   authorID,
		Content:    content,
		RootID:     uuidString(rootID),
		ReplyToID:  uuidString(replyToID),
	})
	if err != nil {
		// 固定字段结构不可能 marshal 失败；error 分支只作防御，不返回半成品。
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// commentCursor 不透明游标：base64(URL-safe) of JSON。所有排序共用一个结构。
// 时间存微秒（PG timestamptz 精度）：截断到毫秒会让同毫秒内的行被跳过（latest）或
// 永远重复（replies），必须无损 roundtrip。
type commentCursor struct {
	Score       int64  `json:"s"`
	CreatedAtUS int64  `json:"us"`
	ID          string `json:"i"`
}

func encodeCommentCursor(c commentCursor) string {
	raw, err := json.Marshal(c)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeCommentCursor(s string) (commentCursor, error) {
	var c commentCursor
	if s == "" {
		return c, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return c, fmt.Errorf("%w: malformed cursor", ErrCommentInvalid)
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, fmt.Errorf("%w: malformed cursor", ErrCommentInvalid)
	}
	if c.ID == "" {
		return c, fmt.Errorf("%w: cursor missing id", ErrCommentInvalid)
	}
	if _, err := uuid.Parse(c.ID); err != nil {
		return c, fmt.Errorf("%w: cursor bad id", ErrCommentInvalid)
	}
	return c, nil
}

// containerDelta 由 C(after)-C(before) 得出 root_count 增量（bool→int64）。
func containerDelta(before, after bool) int64 {
	var b, a int64
	if before {
		b = 1
	}
	if after {
		a = 1
	}
	return a - b
}

// validateCommentContent 内容上界：原始 rune 数 ≤2000（保证 DB char_length 不会超），
// 且 trim 后非空（纯空白拒绝）。按 rune 计，避免中文被按 byte 误拒。
func validateCommentContent(content string) error {
	if n := utf8.RuneCountInString(content); n > maxCommentContentRunes {
		return fmt.Errorf("%w: content length %d", ErrCommentInvalid, n)
	}
	if n := utf8.RuneCountInString(strings.TrimSpace(content)); n < 1 {
		return fmt.Errorf("%w: content length %d", ErrCommentInvalid, n)
	}
	return nil
}

// validateClientMsgID 幂等键：trim 后 1..64 字符（DB varchar(64)）。
func validateClientMsgID(key string) error {
	n := utf8.RuneCountInString(strings.TrimSpace(key))
	if n < 1 || n > maxCommentClientMsgIDRunes {
		return fmt.Errorf("%w: client_msg_id length %d", ErrCommentInvalid, n)
	}
	return nil
}

// validateCommentReason 审核理由：trim 后 ≤255 字符（DB varchar(255)）；空串合法。
func validateCommentReason(reason string) error {
	if n := utf8.RuneCountInString(strings.TrimSpace(reason)); n > maxCommentReasonRunes {
		return fmt.Errorf("%w: reason length %d", ErrCommentInvalid, n)
	}
	return nil
}

// validateCommentListQuery 排序/游标先于「subject 是否存在」校验：目标无评论也必须
// 对非法 sort/cursor 返回 400，而不是静默返回空列表。
func validateCommentListQuery(sort, cursor string) error {
	switch strings.ToLower(strings.TrimSpace(sort)) {
	case "", CommentSortLatest, CommentSortHot:
	default:
		return fmt.Errorf("%w: sort", ErrCommentInvalid)
	}
	_, err := decodeCommentCursor(cursor)
	return err
}

// ValidateCommentCreate 校验新 API 的必填项与结构不变量；client_msg_id 必须存在。
func ValidateCommentCreate(in CommentCreateInput) error {
	if in.SubjectID == uuid.Nil || in.TargetID == uuid.Nil || in.AuthorID == "" {
		return fmt.Errorf("%w: subject/target/author required", ErrCommentInvalid)
	}
	switch strings.ToLower(strings.TrimSpace(in.TargetType)) {
	case entity.CommentTargetPost, entity.CommentTargetVideo, entity.CommentTargetArticle:
	default:
		return fmt.Errorf("%w: target_type", ErrCommentInvalid)
	}
	if err := validateCommentContent(in.Content); err != nil {
		return err
	}
	if err := validateClientMsgID(in.ClientMsgID); err != nil {
		return err
	}
	if (in.RootID == nil) != (in.ReplyToID == nil) {
		return fmt.Errorf("%w: root/reply_to must be both nil or both set", ErrCommentInvalid)
	}
	if in.RootID != nil && *in.RootID == uuid.Nil {
		return fmt.Errorf("%w: root_id", ErrCommentInvalid)
	}
	if in.ReplyToID != nil && *in.ReplyToID == uuid.Nil {
		return fmt.Errorf("%w: reply_to_id", ErrCommentInvalid)
	}
	// 对根回复（root_id == reply_to_id）合法；自引用（新评论 id 等于引用 id）不可能发生，
	// 因为 id 由服务端新生成，且 DB CHECK 提供最终防线。
	return nil
}

// validateCommentCreateCompat legacy 别名创建：无幂等 key、无层级（扁平旧列表）。
func validateCommentCreateCompat(in CommentCreateInput) error {
	if in.SubjectID == uuid.Nil || in.TargetID == uuid.Nil || in.AuthorID == "" {
		return fmt.Errorf("%w: subject/target/author required", ErrCommentInvalid)
	}
	switch strings.ToLower(strings.TrimSpace(in.TargetType)) {
	case entity.CommentTargetPost, entity.CommentTargetVideo, entity.CommentTargetArticle:
	default:
		return fmt.Errorf("%w: target_type", ErrCommentInvalid)
	}
	if err := validateCommentContent(in.Content); err != nil {
		return err
	}
	if in.LegacyReplyToNickname != nil &&
		utf8.RuneCountInString(*in.LegacyReplyToNickname) > maxLegacyReplyNicknameRunes {
		return fmt.Errorf("%w: reply_to_nickname length %d", ErrCommentInvalid,
			utf8.RuneCountInString(*in.LegacyReplyToNickname))
	}
	if in.RootID != nil || in.ReplyToID != nil {
		return fmt.Errorf("%w: compat comments must be roots", ErrCommentInvalid)
	}
	return nil
}

// commentContainerExpr 根容器谓词：status=0 或存在可见后代。供 ListUnifiedRoots 复用。
const commentContainerExpr = `(c.status = 0 OR EXISTS (
  SELECT 1 FROM wys_comments d
  WHERE d.subject_id = c.subject_id AND d.root_id = c.id AND d.status = 0
))`

func commentCursorTime(us int64) time.Time {
	return time.UnixMicro(us).UTC()
}
