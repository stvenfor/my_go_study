// unified_comment_service.go 统一评论服务层：切换门、权限派生、DTO 装配、legacy 别名。
//
// 信任边界：身份只来自已通过 Optional/严格链的 authctx；能力位全部由
// viewer/owner/admin + 目标/评论状态派生，绝不读客户端传入的角色或作者。
// canonical 读/写在阶段 D+ 权威；C 仅 shadow（public 仍走 legacy）。legacy 别名按阶段
// 自动跟随，阶段非法/DB 故障时读写都 fail closed（CommentReadGate / CommentWriteGate）。
package community

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"model/entity"
)

var (
	// ErrCommentNotAvailable 统一评论接口在当前切换阶段不可用（schema 缺失 / 未到 D）。
	ErrCommentNotAvailable = errors.New("comment: unified comments not available at current rollout stage")
	// ErrCommentUnauthenticated 写路径缺少已验证身份（中间件之外的防御性兜底）。
	ErrCommentUnauthenticated = errors.New("comment: unauthenticated")
)

// PlatformAdminChecker 平台管理员判定（由 access.Service 实现）。
type PlatformAdminChecker interface {
	IsPlatformAdmin(ctx context.Context, userID string) (bool, error)
}

// CommentRollout 切换阶段的读/写权威判定（由 *PostgresRepository 实现）。
type CommentRollout interface {
	CommentStageInfo(ctx context.Context) (CommentStage, error)
	CommentReadGate(ctx context.Context) (bool, error)
	CommentWriteGate(ctx context.Context) (bool, error)
}

// UnifiedCommentStore 统一评论仓储全集：写路径 + 读装配 + 切换阶段。
type UnifiedCommentStore interface {
	CommentStore
	CommentLookup
	CommentRollout
}

type unifiedComments struct {
	store  UnifiedCommentStore
	admins PlatformAdminChecker
}

// WithUnifiedComments 接线统一评论；main 的 local 装配分支调用。
// 未接线时所有统一评论入口返回 ErrCommentNotAvailable，legacy 行为保持不变。
func (u *Service) WithUnifiedComments(store UnifiedCommentStore, admins PlatformAdminChecker) *Service {
	u.unified = &unifiedComments{store: store, admins: admins}
	return u
}

func (u *Service) unifiedStore() (*unifiedComments, error) {
	if u == nil || u.unified == nil || u.unified.store == nil {
		return nil, ErrCommentNotAvailable
	}
	return u.unified, nil
}

// requireCanonicalRead 统一 API 读门：schema 存在 + 阶段组合合法 + D 及以上。
// C 只是 shadow，canonical 尚非 public 权威来源（legacy 可能仍有未镜像写入）。
func (u *Service) requireCanonicalRead(ctx context.Context) (*unifiedComments, error) {
	d, err := u.unifiedStore()
	if err != nil {
		return nil, err
	}
	stage, err := d.store.CommentStageInfo(ctx)
	if err != nil {
		return nil, err
	}
	if !stage.SchemaPresent || !stage.Valid || !stage.ReadCanonical {
		return nil, ErrCommentNotAvailable
	}
	return d, nil
}

// isPlatformAdmin 失败即非 admin（admin 能力只来自真实角色分配）。
func (u *Service) isPlatformAdmin(ctx context.Context, userID string) (bool, error) {
	if u == nil || u.unified == nil || u.unified.admins == nil || userID == "" {
		return false, nil
	}
	return u.unified.admins.IsPlatformAdmin(ctx, userID)
}

func commentContentState(status int16) string {
	switch status {
	case entity.CommentStatusHidden:
		return "hidden"
	case entity.CommentStatusDeleted:
		return "deleted"
	default:
		return "visible"
	}
}

func uuidPtrString(id *uuid.UUID) *string {
	if id == nil {
		return nil
	}
	s := id.String()
	return &s
}

// authorDTO 组装作者；deleted 由调用方直接给零值，不走这里。
func authorDTO(profile entity.AuthorProfile, isAuthor bool) UnifiedCommentAuthorDTO {
	return UnifiedCommentAuthorDTO{
		UserID:   profile.UserID,
		Nickname: profile.Nickname,
		Avatar:   profile.Avatar,
		IsAuthor: isAuthor,
	}
}

// assembleUnifiedDTOs 批量装配（作者/回复对象/点赞态各一次查询），无 N+1。
func (u *Service) assembleUnifiedDTOs(
	ctx context.Context,
	d *unifiedComments,
	target *CommentTarget,
	list []entity.WysComment,
	viewerID string,
	isAdmin bool,
) ([]UnifiedCommentDTO, error) {
	out := make([]UnifiedCommentDTO, 0, len(list))
	if len(list) == 0 {
		return out, nil
	}
	replyIDs := make([]uuid.UUID, 0, len(list))
	for _, c := range list {
		if c.ReplyToID != nil {
			replyIDs = append(replyIDs, *c.ReplyToID)
		}
	}
	replyTargets, err := d.store.CommentsByIDs(ctx, replyIDs)
	if err != nil {
		return nil, err
	}
	authorIDs := make([]string, 0, len(list)+len(replyTargets))
	seen := map[string]bool{}
	for _, c := range list {
		if !seen[c.AuthorID] {
			seen[c.AuthorID] = true
			authorIDs = append(authorIDs, c.AuthorID)
		}
	}
	for _, rc := range replyTargets {
		if !seen[rc.AuthorID] {
			seen[rc.AuthorID] = true
			authorIDs = append(authorIDs, rc.AuthorID)
		}
	}
	authors, err := u.repo.AuthorsByIDs(ctx, authorIDs)
	if err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(list))
	for _, c := range list {
		ids = append(ids, c.ID)
	}
	liked, err := d.store.LikedCommentIDs(ctx, viewerID, ids)
	if err != nil {
		return nil, err
	}
	targetAuthor := ""
	if target.AuthorID != nil {
		targetAuthor = *target.AuthorID
	}
	for _, c := range list {
		out = append(out, u.unifiedDTO(c, target, targetAuthor, replyTargets, authors, liked, viewerID, isAdmin))
	}
	return out, nil
}

func (u *Service) unifiedDTO(
	c entity.WysComment,
	target *CommentTarget,
	targetAuthor string,
	replyTargets map[uuid.UUID]entity.WysComment,
	authors map[string]entity.AuthorProfile,
	liked map[uuid.UUID]bool,
	viewerID string,
	isAdmin bool,
) UnifiedCommentDTO {
	state := commentContentState(c.Status)
	deleted := c.Status == entity.CommentStatusDeleted
	dto := UnifiedCommentDTO{
		ID:           c.ID.String(),
		SubjectID:    c.SubjectID.String(),
		TargetType:   target.TargetType,
		TargetID:     target.TargetID.String(),
		RootID:       uuidPtrString(c.RootID),
		ReplyToID:    uuidPtrString(c.ReplyToID),
		ContentState: state,
		IsPinned:     c.IsPinned,
		LikeCount:    c.LikeCount,
		ReplyCount:   c.ReplyCount,
		IsLiked:      liked[c.ID],
		CanReply:     viewerID != "" && !deleted && state == "visible",
		CanLike:      viewerID != "" && state == "visible",
		CanModerate:  isAdmin,
		CreatedAt:    c.CreatedAt.UTC().Format(time.RFC3339Nano),
		UpdatedAt:    c.UpdatedAt.UTC().Format(time.RFC3339Nano),
	}
	if deleted {
		// 墓碑：正文/身份/兼容回复串全部清空（身份也不参与后续判定）。
		return dto
	}
	dto.Content = ""
	if state == "visible" {
		dto.Content = c.Content
		dto.LegacyReplyToNickname = c.LegacyReplyToNickname
	} else {
		// 隐藏保留作者展示信息与旧回复昵称，但公开正文永不下发（设计 §4.3）。
		dto.LegacyReplyToNickname = c.LegacyReplyToNickname
	}
	dto.Author = authorDTO(authors[c.AuthorID], c.AuthorID == targetAuthor && targetAuthor != "")
	dto.IsAuthorReply = c.IsAuthorReply
	if c.ReplyToID != nil {
		if rc, ok := replyTargets[*c.ReplyToID]; ok && rc.Status != entity.CommentStatusDeleted {
			a := authorDTO(authors[rc.AuthorID], rc.AuthorID == targetAuthor && targetAuthor != "")
			dto.ReplyToAuthor = &a
		}
	}
	dto.CanDelete = viewerID != "" && (viewerID == c.AuthorID || isAdmin)
	dto.CanPin = c.RootID == nil && state == "visible" && targetAuthor != "" &&
		(viewerID == targetAuthor || isAdmin)
	return dto
}

// feedCanonical public feed 在 D+ 后的 canonical 计数/预览快照（整页一次批量查询）。
// C 阶段 switched=false：public feed 继续读 legacy，canonical 仅供内部核对。
type feedCanonical struct {
	switched bool
	counts   map[uuid.UUID]int64
	previews map[uuid.UUID][]CommentDTO
}

func (u *Service) loadFeedCanonical(ctx context.Context, list []entity.WysPost) (*feedCanonical, error) {
	fc := &feedCanonical{}
	if u == nil || u.unified == nil || len(list) == 0 {
		return fc, nil
	}
	switched, err := u.unified.store.CommentReadGate(ctx)
	if err != nil {
		// 阶段元数据损坏/查询失败时不得静默回退 legacy：那会展示 canonical 已隐藏的正文。
		return nil, err
	}
	if !switched {
		return fc, nil
	}
	fc.switched = true
	fc.counts = make(map[uuid.UUID]int64, len(list))
	fc.previews = make(map[uuid.UUID][]CommentDTO, len(list))
	subjectIDs := make([]uuid.UUID, 0, len(list))
	postBySubject := make(map[uuid.UUID]uuid.UUID, len(list))
	for _, p := range list {
		sid := DeterministicCommentSubjectID(entity.CommentTargetPost, p.ID)
		subjectIDs = append(subjectIDs, sid)
		postBySubject[sid] = p.ID
	}
	summaries, err := u.unified.store.PostCommentSummaries(ctx, subjectIDs, 2)
	if err != nil {
		return nil, err
	}
	all := make([]entity.WysComment, 0)
	for sid, s := range summaries {
		if _, ok := postBySubject[sid]; !ok {
			continue
		}
		fc.counts[postBySubject[sid]] = s.Count
		all = append(all, s.Preview...)
	}
	authors, err := u.repo.AuthorsByIDs(ctx, commentAuthorIDs(all))
	if err != nil {
		return nil, err
	}
	for _, c := range all {
		postID := postBySubject[c.SubjectID]
		fc.previews[postID] = append(fc.previews[postID], legacyCommentDTO(c, postID, authors))
	}
	return fc, nil
}

func commentAuthorIDs(list []entity.WysComment) []string {
	out := make([]string, 0, len(list))
	seen := make(map[string]bool, len(list))
	for _, c := range list {
		if !seen[c.AuthorID] {
			seen[c.AuthorID] = true
			out = append(out, c.AuthorID)
		}
	}
	return out
}

// legacyCommentDTO canonical 行 → 旧 CommentDTO（兼容别名/预览的字段形状）。
func legacyCommentDTO(c entity.WysComment, postID uuid.UUID, authors map[string]entity.AuthorProfile) CommentDTO {
	a := authors[c.AuthorID]
	nick := a.Nickname
	if nick == "" {
		nick = "用户"
	}
	return CommentDTO{
		ID: c.ID.String(), PostID: postID.String(), Nickname: nick, Avatar: a.Avatar,
		Content: c.Content, CreateTime: c.CreatedAt.UTC().Format(time.RFC3339),
		ReplyToNickname: c.LegacyReplyToNickname,
	}
}

// ---- 统一 API 读 ----

func (u *Service) ListUnifiedComments(ctx context.Context, viewerID, targetType, targetID, sort, cursor string, limit int) (*UnifiedCommentListDTO, error) {
	d, err := u.requireCanonicalRead(ctx)
	if err != nil {
		return nil, err
	}
	tid, err := uuid.Parse(strings.TrimSpace(targetID))
	if err != nil {
		return nil, fmt.Errorf("%w: target_id", ErrCommentInvalid)
	}
	target, err := d.store.ResolveCommentTarget(ctx, targetType, tid)
	if err != nil {
		return nil, err
	}
	// 排序/游标先校验：目标还没有任何评论（subject 不存在）时，非法参数也必须 400，
	// 不能因为「早返回空列表」而被静默吞掉。
	if err := validateCommentListQuery(sort, cursor); err != nil {
		return nil, err
	}
	if !target.SubjectExists {
		return emptyUnifiedList(), nil
	}
	page, err := d.store.ListUnifiedRoots(ctx, CommentListFilter{
		SubjectID: target.SubjectID, Sort: sort, Cursor: cursor, Limit: limit,
	})
	if err != nil {
		return nil, err
	}
	isAdmin, err := u.isPlatformAdmin(ctx, viewerID)
	if err != nil {
		return nil, err
	}
	list, err := u.assembleUnifiedDTOs(ctx, d, target, page.List, viewerID, isAdmin)
	if err != nil {
		return nil, err
	}
	out := &UnifiedCommentListDTO{
		List: list, Cursor: unifiedCursorDTO(page),
		TotalVisible: page.TotalVisible, TotalRoots: page.TotalRoots,
	}
	if page.Pinned != nil {
		pinned, err := u.assembleUnifiedDTOs(ctx, d, target, []entity.WysComment{*page.Pinned}, viewerID, isAdmin)
		if err != nil {
			return nil, err
		}
		if len(pinned) > 0 {
			out.Pinned = &pinned[0]
		}
	}
	return out, nil
}

func (u *Service) ListUnifiedReplies(ctx context.Context, viewerID, commentID, cursor string, limit int) (*UnifiedCommentListDTO, error) {
	d, err := u.requireCanonicalRead(ctx)
	if err != nil {
		return nil, err
	}
	cid, err := uuid.Parse(strings.TrimSpace(commentID))
	if err != nil {
		return nil, fmt.Errorf("%w: comment_id", ErrCommentInvalid)
	}
	page, err := d.store.ListUnifiedReplies(ctx, cid, cursor, limit)
	if err != nil {
		return nil, err
	}
	target, err := u.targetForComment(ctx, d, cid)
	if err != nil {
		return nil, err
	}
	isAdmin, err := u.isPlatformAdmin(ctx, viewerID)
	if err != nil {
		return nil, err
	}
	list, err := u.assembleUnifiedDTOs(ctx, d, target, page.List, viewerID, isAdmin)
	if err != nil {
		return nil, err
	}
	return &UnifiedCommentListDTO{
		List: list, Cursor: unifiedCursorDTO(page), Pinned: nil,
		TotalVisible: page.TotalVisible, TotalRoots: 0,
	}, nil
}

func unifiedCursorDTO(page *CommentPage) UnifiedCommentCursorDTO {
	out := UnifiedCommentCursorDTO{HasMore: page.HasMore}
	if page.NextCursor != "" {
		s := page.NextCursor
		out.Next = &s
	}
	return out
}

func emptyUnifiedList() *UnifiedCommentListDTO {
	return &UnifiedCommentListDTO{
		List: []UnifiedCommentDTO{}, Pinned: nil, Cursor: UnifiedCommentCursorDTO{},
	}
}

// targetForComment 由评论 → subject → 目标当前可见性重新解析（防止目标删除后仍可操作）。
func (u *Service) targetForComment(ctx context.Context, d *unifiedComments, commentID uuid.UUID) (*CommentTarget, error) {
	c, err := d.store.CommentByID(ctx, commentID)
	if err != nil {
		return nil, err
	}
	subject, err := d.store.CommentSubjectByID(ctx, c.SubjectID)
	if err != nil {
		return nil, err
	}
	return d.store.ResolveCommentTarget(ctx, subject.TargetType, subject.TargetID)
}

// ---- 统一 API 写 ----

// UnifiedCreateCommentInput 统一创建请求（client_msg_id 必填）。
type UnifiedCreateCommentInput struct {
	TargetType  string
	TargetID    string
	Content     string
	ReplyToID   *string
	ClientMsgID string
}

func (u *Service) CreateUnifiedComment(ctx context.Context, viewerID string, in UnifiedCreateCommentInput) (*UnifiedCommentDTO, bool, error) {
	d, err := u.unifiedStore()
	if err != nil {
		return nil, false, err
	}
	if viewerID == "" {
		return nil, false, ErrCommentUnauthenticated
	}
	write, err := d.store.CommentWriteGate(ctx)
	if err != nil {
		return nil, false, err
	}
	if !write {
		return nil, false, ErrCommentNotAvailable
	}
	targetType := strings.ToLower(strings.TrimSpace(in.TargetType))
	switch targetType {
	case entity.CommentTargetPost, entity.CommentTargetVideo, entity.CommentTargetArticle:
	default:
		return nil, false, fmt.Errorf("%w: target_type", ErrCommentInvalid)
	}
	tid, err := uuid.Parse(strings.TrimSpace(in.TargetID))
	if err != nil {
		return nil, false, fmt.Errorf("%w: target_id", ErrCommentInvalid)
	}
	if err := validateCommentContent(in.Content); err != nil {
		return nil, false, err
	}
	if err := validateClientMsgID(in.ClientMsgID); err != nil {
		return nil, false, err
	}
	key := strings.TrimSpace(in.ClientMsgID)
	target, err := d.store.ResolveCommentTarget(ctx, targetType, tid)
	if err != nil {
		return nil, false, err
	}

	// 回复目标只取不可变身份（ID/root 归属）用于算 payload hash；可见性检查必须
	// 放在幂等重放之后——父评论事后被隐藏/删除，不该让同一请求的重试变成 400/404。
	var rootID, replyToID *uuid.UUID
	var replyTargetStatus int16
	if in.ReplyToID != nil && strings.TrimSpace(*in.ReplyToID) != "" {
		rid, err := uuid.Parse(strings.TrimSpace(*in.ReplyToID))
		if err != nil {
			return nil, false, fmt.Errorf("%w: reply_to_id", ErrCommentInvalid)
		}
		rc, err := d.store.CommentByID(ctx, rid)
		if err != nil {
			return nil, false, err
		}
		if rc.SubjectID != target.SubjectID {
			return nil, false, fmt.Errorf("%w: reply_to must be same target", ErrCommentInvalid)
		}
		if rc.RootID == nil {
			root := rc.ID
			rootID = &root
		} else {
			root := *rc.RootID
			rootID = &root
		}
		replyToID = &rc.ID
		replyTargetStatus = rc.Status
	}

	hash := CanonicalPayloadHash(targetType, tid, viewerID, in.Content, rootID, replyToID)
	existing, err := d.store.FindCommentByClientMsgID(ctx, target.SubjectID, viewerID, key)
	if err != nil {
		return nil, false, err
	}
	if existing != nil {
		if existing.PayloadHash != hash {
			return nil, false, &CommentConflictError{ID: existing.ID}
		}
		// 幂等重放：原样返回首次成功结果，绝不在父评论状态变化后重建/复活正文。
		dto, err := u.oneUnifiedDTO(ctx, d, target, *existing, viewerID)
		return dto, false, err
	}

	if replyToID != nil && replyTargetStatus != entity.CommentStatusVisible {
		return nil, false, fmt.Errorf("%w: reply target not visible", ErrCommentInvalid)
	}
	if err := d.store.EnsureSubject(ctx, target.SubjectID, targetType, tid, target.AuthorID); err != nil {
		return nil, false, err
	}
	row, wasCreated, err := d.store.CreateUnifiedCommentIdempotent(ctx, CommentCreateInput{
		SubjectID: target.SubjectID, TargetType: targetType, TargetID: tid,
		SubjectAuthorID: target.AuthorID, AuthorID: viewerID, Content: in.Content,
		RootID: rootID, ReplyToID: replyToID, ClientMsgID: key,
	})
	if err != nil {
		return nil, false, err
	}
	dto, err := u.oneUnifiedDTO(ctx, d, target, *row, viewerID)
	if err != nil {
		return nil, false, err
	}
	return dto, wasCreated, nil
}

func (u *Service) oneUnifiedDTO(ctx context.Context, d *unifiedComments, target *CommentTarget, c entity.WysComment, viewerID string) (*UnifiedCommentDTO, error) {
	isAdmin, err := u.isPlatformAdmin(ctx, viewerID)
	if err != nil {
		return nil, err
	}
	list, err := u.assembleUnifiedDTOs(ctx, d, target, []entity.WysComment{c}, viewerID, isAdmin)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, ErrCommentNotFound
	}
	return &list[0], nil
}

func (u *Service) SetUnifiedCommentLike(ctx context.Context, viewerID, commentID string, liked bool) (*UnifiedLikeDTO, error) {
	d, err := u.unifiedStore()
	if err != nil {
		return nil, err
	}
	if viewerID == "" {
		return nil, ErrCommentUnauthenticated
	}
	write, err := d.store.CommentWriteGate(ctx)
	if err != nil {
		return nil, err
	}
	if !write {
		return nil, ErrCommentNotAvailable
	}
	cid, err := uuid.Parse(strings.TrimSpace(commentID))
	if err != nil {
		return nil, fmt.Errorf("%w: comment_id", ErrCommentInvalid)
	}
	if _, err := u.targetForComment(ctx, d, cid); err != nil {
		return nil, err
	}
	res, err := d.store.LikeUnifiedComment(ctx, cid, viewerID, liked)
	if err != nil {
		return nil, err
	}
	return &UnifiedLikeDTO{ID: res.ID.String(), LikeCount: res.LikeCount, IsLiked: res.IsLiked}, nil
}

func (u *Service) DeleteUnifiedComment(ctx context.Context, viewerID, commentID string) (*UnifiedStatusDTO, error) {
	d, err := u.unifiedStore()
	if err != nil {
		return nil, err
	}
	if viewerID == "" {
		return nil, ErrCommentUnauthenticated
	}
	write, err := d.store.CommentWriteGate(ctx)
	if err != nil {
		return nil, err
	}
	if !write {
		return nil, ErrCommentNotAvailable
	}
	cid, err := uuid.Parse(strings.TrimSpace(commentID))
	if err != nil {
		return nil, fmt.Errorf("%w: comment_id", ErrCommentInvalid)
	}
	c, err := d.store.CommentByID(ctx, cid)
	if err != nil {
		return nil, err
	}
	isAdmin, err := u.isPlatformAdmin(ctx, viewerID)
	if err != nil {
		return nil, err
	}
	isAuthor := c.AuthorID == viewerID
	if !isAuthor && !isAdmin {
		return nil, ErrForbidden
	}
	if c.Status == entity.CommentStatusDeleted {
		// 幂等重放：返回墓碑终态，不改状态/计数/审计。
		return &UnifiedStatusDTO{ID: cid.String(), Status: "deleted"}, nil
	}
	in := CommentStateInput{CommentID: cid, ActorID: viewerID}
	var res *CommentStateResult
	if isAuthor {
		res, err = d.store.DeleteUnifiedComment(ctx, in)
	} else {
		res, err = d.store.ModDeleteUnifiedComment(ctx, in)
	}
	if err != nil {
		return nil, err
	}
	return &UnifiedStatusDTO{ID: res.Comment.ID.String(), Status: "deleted"}, nil
}

func (u *Service) SetUnifiedCommentPin(ctx context.Context, viewerID, commentID string, pinned bool) (*UnifiedPinDTO, error) {
	d, unlockedErr := u.unifiedStore()
	if unlockedErr != nil {
		return nil, unlockedErr
	}
	if viewerID == "" {
		return nil, ErrCommentUnauthenticated
	}
	write, err := d.store.CommentWriteGate(ctx)
	if err != nil {
		return nil, err
	}
	if !write {
		return nil, ErrCommentNotAvailable
	}
	cid, err := uuid.Parse(strings.TrimSpace(commentID))
	if err != nil {
		return nil, fmt.Errorf("%w: comment_id", ErrCommentInvalid)
	}
	c, err := d.store.CommentByID(ctx, cid)
	if err != nil {
		return nil, err
	}
	subject, err := d.store.CommentSubjectByID(ctx, c.SubjectID)
	if err != nil {
		return nil, err
	}
	isAdmin, err := u.isPlatformAdmin(ctx, viewerID)
	if err != nil {
		return nil, err
	}
	owner := subject.AuthorID != nil && *subject.AuthorID == viewerID
	if !isAdmin && !owner {
		return nil, ErrForbidden
	}
	in := CommentStateInput{CommentID: cid, ActorID: viewerID}
	var res *CommentStateResult
	if pinned {
		res, err = d.store.PinUnifiedComment(ctx, in)
	} else {
		res, err = d.store.UnpinUnifiedComment(ctx, in)
	}
	if err != nil {
		return nil, err
	}
	return &UnifiedPinDTO{ID: res.Comment.ID.String(), IsPinned: res.Comment.IsPinned}, nil
}

// ModerateUnifiedComment 审核：仅 platform_admin；unhide 仅 hidden→visible，墓碑不可复活。
func (u *Service) ModerateUnifiedComment(ctx context.Context, viewerID, commentID, action string, reason *string) (*UnifiedStatusDTO, error) {
	d, err := u.unifiedStore()
	if err != nil {
		return nil, err
	}
	if viewerID == "" {
		return nil, ErrCommentUnauthenticated
	}
	isAdmin, err := u.isPlatformAdmin(ctx, viewerID)
	if err != nil {
		return nil, err
	}
	if !isAdmin {
		return nil, ErrForbidden
	}
	write, err := d.store.CommentWriteGate(ctx)
	if err != nil {
		return nil, err
	}
	if !write {
		return nil, ErrCommentNotAvailable
	}
	cid, err := uuid.Parse(strings.TrimSpace(commentID))
	if err != nil {
		return nil, fmt.Errorf("%w: comment_id", ErrCommentInvalid)
	}
	var reasonPtr *string
	if reason != nil {
		if err := validateCommentReason(*reason); err != nil {
			return nil, err
		}
		s := strings.TrimSpace(*reason)
		if s != "" {
			reasonPtr = &s
		}
	}
	in := CommentStateInput{CommentID: cid, ActorID: viewerID, Reason: reasonPtr}
	var res *CommentStateResult
	switch strings.ToLower(strings.TrimSpace(action)) {
	case entity.CommentActionHide:
		res, err = d.store.HideUnifiedComment(ctx, in)
	case entity.CommentActionUnhide:
		res, err = d.store.UnhideUnifiedComment(ctx, in)
	default:
		return nil, fmt.Errorf("%w: action", ErrCommentInvalid)
	}
	if err != nil {
		return nil, err
	}
	return &UnifiedStatusDTO{ID: res.Comment.ID.String(), Status: commentContentState(res.Comment.Status)}, nil
}

// ---- legacy 别名（cutover 后自动切 canonical） ----

// commentReadSwitched 旧别名读门：D+ 返回 true；迁移未执行返回 false, nil；
// 阶段非法/DB 故障返回错误（不得静默回退 legacy 泄露已隐藏正文）。
func (u *Service) commentReadSwitched(ctx context.Context) (bool, error) {
	if u == nil || u.unified == nil || u.unified.store == nil {
		return false, nil
	}
	return u.unified.store.CommentReadGate(ctx)
}

// listCommentsCanonical 旧 GET 别名：扁平可见评论，字段形状保持不变。
func (u *Service) listCommentsCanonical(ctx context.Context, postID uuid.UUID, offset, limit int) ([]CommentDTO, int64, bool, error) {
	d := u.unified
	if d == nil {
		return nil, 0, false, nil
	}
	target, err := d.store.ResolveCommentTarget(ctx, entity.CommentTargetPost, postID)
	if err != nil {
		if errors.Is(err, ErrCommentTargetMissing) {
			return nil, 0, true, ErrNotFound
		}
		return nil, 0, true, err
	}
	if !target.SubjectExists {
		return []CommentDTO{}, 0, true, nil
	}
	rows, total, err := d.store.ListUnifiedFlat(ctx, target.SubjectID, offset, limit)
	if err != nil {
		return nil, 0, true, err
	}
	authors, err := u.repo.AuthorsByIDs(ctx, commentAuthorIDs(rows))
	if err != nil {
		return nil, 0, true, err
	}
	out := make([]CommentDTO, 0, len(rows))
	for _, c := range rows {
		out = append(out, legacyCommentDTO(c, postID, authors))
	}
	return out, total, true, nil
}

// addCommentCanonical 旧 POST 别名：显式兼容路径（无 client_msg_id、扁平根）。
func (u *Service) addCommentCanonical(ctx context.Context, viewerID string, postID uuid.UUID, content string, replyTo *string) (*CommentDTO, bool, error) {
	d := u.unified
	if d == nil {
		return nil, false, nil
	}
	write, err := d.store.CommentWriteGate(ctx)
	if err != nil {
		return nil, true, err
	}
	if !write {
		return nil, false, nil
	}
	target, err := d.store.ResolveCommentTarget(ctx, entity.CommentTargetPost, postID)
	if err != nil {
		if errors.Is(err, ErrCommentTargetMissing) {
			return nil, true, ErrNotFound
		}
		return nil, true, err
	}
	if err := d.store.EnsureSubject(ctx, target.SubjectID, entity.CommentTargetPost, postID, target.AuthorID); err != nil {
		return nil, true, err
	}
	row, err := d.store.CreateUnifiedCommentCompat(ctx, CommentCreateInput{
		SubjectID: target.SubjectID, TargetType: entity.CommentTargetPost, TargetID: postID,
		SubjectAuthorID: target.AuthorID, AuthorID: viewerID, Content: content,
		LegacyReplyToNickname: replyTo,
	})
	if err != nil {
		return nil, true, err
	}
	authors, err := u.repo.AuthorsByIDs(ctx, []string{row.AuthorID})
	if err != nil {
		return nil, true, err
	}
	// 统一评论是生产写入路径，通知必须挂在这里；target.AuthorID 是权威的 post 作者。
	authorID := ""
	if target.AuthorID != nil {
		authorID = *target.AuthorID
	}
	u.notifyNewComment(ctx, viewerID, authorID, postID.String(), content)
	dto := legacyCommentDTO(*row, postID, authors)
	return &dto, true, nil
}
