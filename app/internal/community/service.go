// service.go 社区（话题 / 动态 / 点赞 / 评论 / 关注 / 搜索）—— 域内业务逻辑。
//
// 由 app/internal/usecase/community_usecase.go 迁入。四处改动：
//  1. Service → Service；读模型 TopicDTO / PostDTO / CommentDTO 原名保留；
//  2. 错误哨兵 ErrCommunity* → Err*，下沉 repository.go（NotFound）与本文件；
//  3. repository.PostTab* → 域内常量；entity.AuthorProfile → entity.AuthorProfile
//     （跨域共享的展示型作者信息，上提到跨域实体层）；
//  4. 推送依赖由具体实现改为域内最小接口 PushNotifier（realtime 域属批 4，
//     装配处用适配器把 PushRequest 转成 usecase.RealtimePushInput）。
package community

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"model/entity"
)

var (
	ErrInvalid   = errors.New("community: invalid params")
	ErrForbidden = errors.New("community: forbidden")
)

// PushRequest 一条站内通知。
//
// 字段与 realtime 域 RealtimePushInput 一一对应（UserID/Topic/Title/Body/Name/Extra），
// 装配处的适配器做逐字段拷贝。刻意不改名（尤其 Name 保持原名）以免桥接时错位。
type PushRequest struct {
	UserID string
	Topic  string
	Title  string
	Body   string
	Name   string
	Extra  map[string]any
}

// PushNotifier 站内推送能力。
//
// realtime 域属批 4，尚未切片，故此处只声明消费侧所需的最小接口；装配处
// （cmd/api）用适配器把它桥到 usecase.RealtimePushUsecase。批 4 切完后
// 适配器删除，直接指向 realtime 域的公开 Service。
type PushNotifier interface {
	Notify(ctx context.Context, req PushRequest) error
}

// FanoutNotifier 互动通知扇出（点赞 / 评论 / 关注）。
//
// 与 PushNotifier 分开：这条路径走 MQ 的 notify:fanout 任务，由 worker 展开成
// 单用户推送（可重试、可死信），而不是在 HTTP 请求里同步投递。nil = 不通知。
type FanoutNotifier interface {
	NotifyFanout(ctx context.Context, userIDs []string, title, body string, extra map[string]any) error
}

// Service 社区动态。
type Service struct {
	repo          Repository
	push          PushNotifier // 可为 nil
	fanout        FanoutNotifier
	inviteUserIDs []string
	unified       *unifiedComments // 统一评论已接线（nil = 未接线，保持 legacy 行为）
}

// NewService 创建。社区媒体没有内置样例：没有真实上传 URL 的图片/视频发帖一律拒绝。
func NewService(repo Repository, push PushNotifier, inviteUserIDs []string) *Service {
	return &Service{
		repo:          repo,
		push:          push,
		inviteUserIDs: inviteUserIDs,
	}
}

// WithFanoutNotifier 注入互动通知（队列未启用时传 nil，互动行为不受影响）。
func (u *Service) WithFanoutNotifier(n FanoutNotifier) *Service {
	if u != nil {
		u.fanout = n
	}
	return u
}

// notifyFanout 互动通知：best-effort，通知失败不影响点赞/评论/关注本身
// （与 notifyAskEveryone 的降级语义一致；失败由 MQ 侧重试/告警兜住）。
func (u *Service) notifyFanout(ctx context.Context, userIDs []string, title, body string, extra map[string]any) {
	if u == nil || u.fanout == nil || len(userIDs) == 0 {
		return
	}
	_ = u.fanout.NotifyFanout(ctx, userIDs, title, body, extra)
}

// notifyNewComment 评论通知 post 作者（截断文案，避免推送体过长）。
func (u *Service) notifyNewComment(ctx context.Context, actorID, postAuthorID, postID, content string) {
	body := content
	if r := []rune(body); len(r) > 40 {
		body = string(r[:40]) + "…"
	}
	u.notifyFanout(ctx, othersExcept(actorID, postAuthorID), "有人评论了你的动态", body, map[string]any{
		"type":      "community.comment",
		"post_id":   postID,
		"deep_link": "/community?post_id=" + postID,
	})
}

// othersExcept 过滤掉操作者自己与空串。
func othersExcept(self string, ids ...string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || id == self {
			continue
		}
		out = append(out, id)
	}
	return out
}

func (u *Service) EnsureSeed(ctx context.Context) error {
	if err := u.repo.EnsureSeed(ctx); err != nil {
		return err
	}
	return u.repo.BackfillPostHeat(ctx)
}

// CreatePostInput 发帖写模型。
type CreatePostInput struct {
	Content       string
	MediaType     string // none|image|video
	ImageURLs     []string
	VideoURL      *string
	VideoCoverURL *string
	TopicID       *string
	IsAskEveryone bool
	Source        string
}

// TopicDTO / PostDTO / CommentDTO — 读模型 snake_case。
type TopicDTO struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Heat          int64  `json:"heat"`
	IsAskEveryone bool   `json:"is_ask_everyone"`
}

type TopicBriefDTO struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	IsAskEveryone bool   `json:"is_ask_everyone"`
}

type CommentDTO struct {
	ID              string  `json:"id"`
	PostID          string  `json:"post_id"`
	Nickname        string  `json:"nickname"`
	Avatar          string  `json:"avatar"`
	Content         string  `json:"content"`
	CreateTime      string  `json:"create_time"`
	ReplyToNickname *string `json:"reply_to_nickname"`
}

type PostDTO struct {
	ID              string         `json:"id"`
	UserID          string         `json:"user_id"`
	Nickname        string         `json:"nickname"`
	Avatar          string         `json:"avatar"`
	Content         string         `json:"content"`
	PublishTime     string         `json:"publish_time"`
	Source          string         `json:"source"`
	MediaType       string         `json:"media_type"`
	Images          []string       `json:"images"`
	VideoURL        *string        `json:"video_url"`
	VideoCoverURL   *string        `json:"video_cover_url"`
	LikeCount       int            `json:"like_count"`
	CommentCount    int            `json:"comment_count"`
	IsLiked         bool           `json:"is_liked"`
	IsMine          bool           `json:"is_mine"`
	IsAskEveryone   bool           `json:"is_ask_everyone"`
	Topic           *TopicBriefDTO `json:"topic"`
	PreviewComments []CommentDTO   `json:"preview_comments"`
}

// CommunityUserDTO 搜索用户命中。
type CommunityUserDTO struct {
	UserID     string `json:"user_id"`
	Nickname   string `json:"nickname"`
	Avatar     string `json:"avatar"`
	IsFollowed bool   `json:"is_followed"`
}

// SearchListDTO 搜索分区列表（含分页元数据）。
type SearchListDTO[T any] struct {
	List       []T `json:"list"`
	Pagination any `json:"pagination"`
	page       int
	size       int
	total      int64
}

func newSearchList[T any](list []T, page, size int, total int64) SearchListDTO[T] {
	if list == nil {
		list = []T{}
	}
	totalPages := 0
	if size > 0 && total > 0 {
		totalPages = int((total + int64(size) - 1) / int64(size))
	}
	return SearchListDTO[T]{
		List: list,
		Pagination: map[string]any{
			"page": page, "size": size, "total": total, "totalPages": totalPages,
		},
		page: page, size: size, total: total,
	}
}

// CommunitySearchAllDTO type=all 响应。
type CommunitySearchAllDTO struct {
	Q      string                          `json:"q"`
	Posts  SearchListDTO[PostDTO]          `json:"posts"`
	Topics SearchListDTO[TopicDTO]         `json:"topics"`
	Users  SearchListDTO[CommunityUserDTO] `json:"users"`
}

const maxSearchQueryLen = 64

func normalizeSearchQuery(q string) (string, error) {
	q = strings.TrimSpace(q)
	if len([]rune(q)) > maxSearchQueryLen {
		return "", fmt.Errorf("%w: q 最长 %d 字", ErrInvalid, maxSearchQueryLen)
	}
	return q, nil
}

func normalizeSearchType(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "post", "posts", "动态":
		return "post"
	case "topic", "topics", "话题":
		return "topic"
	case "user", "users", "用户":
		return "user"
	default:
		return "all"
	}
}

func (u *Service) ListTopics(ctx context.Context, q string, page, size int) ([]TopicDTO, int64, error) {
	q, err := normalizeSearchQuery(q)
	if err != nil {
		return nil, 0, err
	}
	offset := (page - 1) * size
	list, total, err := u.repo.ListTopics(ctx, q, offset, size)
	if err != nil {
		return nil, 0, err
	}
	out := make([]TopicDTO, 0, len(list))
	for _, t := range list {
		out = append(out, TopicDTO{
			ID: t.ID.String(), Name: t.Name, Heat: t.Heat, IsAskEveryone: t.IsAskEveryone,
		})
	}
	return out, total, nil
}

// Search 社区统一搜索。type=all 返回分区；其余返回单列表 + total。
func (u *Service) Search(ctx context.Context, viewerID, q, typ string, page, size int) (any, int64, error) {
	q, err := normalizeSearchQuery(q)
	if err != nil {
		return nil, 0, err
	}
	typ = normalizeSearchType(typ)
	if page < 1 {
		page = 1
	}
	if size < 1 {
		size = 10
	}
	if size > 100 {
		size = 100
	}
	offset := (page - 1) * size

	switch typ {
	case "post":
		posts, total, err := u.searchPosts(ctx, viewerID, q, offset, size)
		if err != nil {
			return nil, 0, err
		}
		return posts, total, nil
	case "topic":
		topics, total, err := u.ListTopics(ctx, q, page, size)
		if err != nil {
			return nil, 0, err
		}
		return topics, total, nil
	case "user":
		users, total, err := u.searchUsers(ctx, viewerID, q, offset, size)
		if err != nil {
			return nil, 0, err
		}
		return users, total, nil
	default:
		// all：各区共用 page/size（Flutter 默认 size=5）
		posts, pt, err := u.searchPosts(ctx, viewerID, q, offset, size)
		if err != nil {
			return nil, 0, err
		}
		topics, tt, err := u.ListTopics(ctx, q, page, size)
		if err != nil {
			return nil, 0, err
		}
		users, ut, err := u.searchUsers(ctx, viewerID, q, offset, size)
		if err != nil {
			return nil, 0, err
		}
		return CommunitySearchAllDTO{
			Q:      q,
			Posts:  newSearchList(posts, page, size, pt),
			Topics: newSearchList(topics, page, size, tt),
			Users:  newSearchList(users, page, size, ut),
		}, pt + tt + ut, nil
	}
}

func (u *Service) searchPosts(ctx context.Context, viewerID, q string, offset, limit int) ([]PostDTO, int64, error) {
	if q == "" {
		return []PostDTO{}, 0, nil
	}
	list, total, err := u.repo.SearchPosts(ctx, q, offset, limit)
	if err != nil {
		return nil, 0, err
	}
	out, err := u.mapPosts(ctx, list, viewerID)
	return out, total, err
}

func (u *Service) searchUsers(ctx context.Context, viewerID, q string, offset, limit int) ([]CommunityUserDTO, int64, error) {
	if q == "" {
		return []CommunityUserDTO{}, 0, nil
	}
	list, total, err := u.repo.SearchUsers(ctx, q, offset, limit)
	if err != nil {
		return nil, 0, err
	}
	ids := make([]string, 0, len(list))
	for _, a := range list {
		ids = append(ids, a.UserID)
	}
	followed, err := u.repo.FollowingSet(ctx, viewerID, ids)
	if err != nil {
		return nil, 0, err
	}
	out := make([]CommunityUserDTO, 0, len(list))
	for _, a := range list {
		out = append(out, CommunityUserDTO{
			UserID: a.UserID, Nickname: a.Nickname, Avatar: a.Avatar,
			IsFollowed: followed[a.UserID],
		})
	}
	return out, total, nil
}

func (u *Service) CreatePost(ctx context.Context, userID string, in CreatePostInput) (*PostDTO, error) {
	content := strings.TrimSpace(in.Content)
	mt, images, videoURL, coverURL, err := normalizeMedia(in.MediaType, in.ImageURLs, in.VideoURL, in.VideoCoverURL)
	if err != nil {
		return nil, err
	}
	if content == "" && mt == entity.MediaNone {
		return nil, fmt.Errorf("%w: 正文与媒体不能都为空", ErrInvalid)
	}

	var topicID *uuid.UUID
	var topic *entity.WysTopic
	isAsk := in.IsAskEveryone
	if in.TopicID != nil && strings.TrimSpace(*in.TopicID) != "" {
		id, err := uuid.Parse(strings.TrimSpace(*in.TopicID))
		if err != nil {
			return nil, fmt.Errorf("%w: topic_id", ErrInvalid)
		}
		t, err := u.repo.GetTopic(ctx, id)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return nil, ErrNotFound
			}
			return nil, err
		}
		topic = t
		topicID = &id
		if t.IsAskEveryone {
			isAsk = true
		}
		tag := "#" + t.Name
		if !strings.Contains(content, tag) {
			if content == "" {
				content = tag
			} else {
				content = content + "\n" + tag
			}
		}
	}

	imgBytes, _ := json.Marshal(images)
	source := strings.TrimSpace(in.Source)
	if source == "" {
		source = "来自 iPhone"
	}
	post := &entity.WysPost{
		ID:            uuid.New(),
		UserID:        userID,
		Content:       content,
		MediaType:     mt,
		ImageURLs:     imgBytes,
		VideoURL:      videoURL,
		VideoCoverURL: coverURL,
		TopicID:       topicID,
		IsAskEveryone: isAsk,
		Source:        source,
	}
	if err := u.repo.CreatePost(ctx, post); err != nil {
		return nil, err
	}

	if isAsk && u.push != nil {
		u.notifyAskEveryone(ctx, userID, post.ID.String())
	}

	_ = topic
	return u.buildPostDTO(ctx, post, userID, true)
}

func (u *Service) notifyAskEveryone(ctx context.Context, authorID, postID string) {
	for _, uid := range u.inviteUserIDs {
		uid = strings.TrimSpace(uid)
		if uid == "" || uid == authorID {
			continue
		}
		_ = u.push.Notify(ctx, PushRequest{
			UserID: uid,
			Topic:  entity.TopicSysNotify,
			Title:  "有人邀请你回答",
			Body:   "来自盘友圈·问大家",
			Name:   entity.EventSysNotifyShow,
			Extra: map[string]any{
				"type":      "community.ask_everyone",
				"post_id":   postID,
				"deep_link": "/community?post_id=" + postID,
			},
		})
	}
}

func (u *Service) ListPosts(ctx context.Context, viewerID, tab string, page, size int) ([]PostDTO, int64, error) {
	tab = normalizePostTab(tab)
	offset := (page - 1) * size
	list, total, err := u.repo.ListPosts(ctx, viewerID, tab, offset, size)
	if err != nil {
		return nil, 0, err
	}
	out, err := u.mapPosts(ctx, list, viewerID)
	return out, total, err
}

func normalizePostTab(tab string) string {
	switch strings.ToLower(strings.TrimSpace(tab)) {
	case PostTabHot, "热门":
		return PostTabHot
	case PostTabFollowing, "关注":
		return PostTabFollowing
	default:
		return PostTabLatest
	}
}

func (u *Service) FollowUser(ctx context.Context, followerID, followeeID string) error {
	followeeID = strings.TrimSpace(followeeID)
	if followeeID == "" || followeeID == followerID {
		return fmt.Errorf("%w: followee_id", ErrInvalid)
	}
	_, err := u.repo.FollowUser(ctx, followerID, followeeID)
	if err != nil {
		return err
	}
	u.notifyFanout(ctx, othersExcept(followerID, followeeID), "有人关注了你", "有新的粉丝关注了你", map[string]any{
		"type":      "community.follow",
		"user_id":   followerID,
		"deep_link": "/community?user_id=" + followerID,
	})
	return nil
}

func (u *Service) UnfollowUser(ctx context.Context, followerID, followeeID string) error {
	followeeID = strings.TrimSpace(followeeID)
	if followeeID == "" || followeeID == followerID {
		return fmt.Errorf("%w: followee_id", ErrInvalid)
	}
	_, err := u.repo.UnfollowUser(ctx, followerID, followeeID)
	return err
}

func (u *Service) SoftDelete(ctx context.Context, viewerID, postID string) error {
	id, err := uuid.Parse(postID)
	if err != nil {
		return ErrInvalid
	}
	post, err := u.repo.GetPost(ctx, id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	if post.UserID != viewerID {
		return ErrForbidden
	}
	ok, err := u.repo.SoftDeletePost(ctx, id, viewerID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}
	return nil
}

func (u *Service) SetLike(ctx context.Context, viewerID, postID string, liked bool) (*PostDTO, error) {
	id, err := uuid.Parse(postID)
	if err != nil {
		return nil, ErrInvalid
	}
	if _, err := u.repo.GetPost(ctx, id); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if liked {
		_, err = u.repo.AddLike(ctx, id, viewerID)
	} else {
		_, err = u.repo.RemoveLike(ctx, id, viewerID)
	}
	if err != nil {
		return nil, err
	}
	post, err := u.repo.GetPost(ctx, id)
	if err != nil {
		return nil, err
	}
	if liked {
		u.notifyFanout(ctx, othersExcept(viewerID, post.UserID), "有人赞了你的动态", "你的动态收到了一个赞", map[string]any{
			"type":      "community.like",
			"post_id":   postID,
			"deep_link": "/community?post_id=" + postID,
		})
	}
	return u.buildPostDTO(ctx, post, viewerID, true)
}

func (u *Service) ListComments(ctx context.Context, postID string, page, size int) ([]CommentDTO, int64, error) {
	id, err := uuid.Parse(postID)
	if err != nil {
		return nil, 0, ErrInvalid
	}
	offset := (page - 1) * size
	// cutover 后旧别名读 canonical（与统一 API 同一 store，不产生分叉）。
	// 阶段查询失败/非法时返回错误（fail closed），绝不回退 legacy 泄露已隐藏正文。
	switched, err := u.commentReadSwitched(ctx)
	if err != nil {
		return nil, 0, err
	}
	if switched {
		list, total, handled, err := u.listCommentsCanonical(ctx, id, offset, size)
		if handled {
			return list, total, err
		}
	}
	if _, err := u.repo.GetPost(ctx, id); err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, 0, ErrNotFound
		}
		return nil, 0, err
	}
	list, total, err := u.repo.ListComments(ctx, id, offset, size)
	if err != nil {
		return nil, 0, err
	}
	dtos, err := u.mapComments(ctx, list)
	return dtos, total, err
}

func (u *Service) AddComment(ctx context.Context, viewerID, postID, content string, replyTo *string) (*CommentDTO, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return nil, fmt.Errorf("%w: content", ErrInvalid)
	}
	id, err := uuid.Parse(postID)
	if err != nil {
		return nil, ErrInvalid
	}
	var reply *string
	if replyTo != nil {
		s := strings.TrimSpace(*replyTo)
		if s != "" {
			reply = &s
		}
	}
	// 阶段 D+：旧别名写 canonical（显式兼容路径，无 client_msg_id）；阶段非法时 fail closed。
	dto, handled, err := u.addCommentCanonical(ctx, viewerID, id, content, reply)
	if handled {
		return dto, err
	}
	post, err := u.repo.GetPost(ctx, id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	c := &entity.WysPostComment{
		ID: uuid.New(), PostID: id, UserID: viewerID, Content: content, ReplyToNickname: reply,
	}
	if err := u.repo.CreateComment(ctx, c); err != nil {
		return nil, err
	}
	u.notifyNewComment(ctx, viewerID, post.UserID, postID, content)
	dtos, err := u.mapComments(ctx, []entity.WysPostComment{*c})
	if err != nil || len(dtos) == 0 {
		return nil, err
	}
	return &dtos[0], nil
}

func normalizeMedia(mediaType string, images []string, videoURL, coverURL *string) (int16, []string, *string, *string, error) {
	mt := strings.ToLower(strings.TrimSpace(mediaType))
	if mt == "" {
		mt = "none"
	}
	switch mt {
	case "none", "0":
		return entity.MediaNone, []string{}, nil, nil, nil
	case "image", "1":
		imgs := make([]string, 0, len(images))
		for _, u := range images {
			if strings.TrimSpace(u) != "" {
				imgs = append(imgs, u)
			}
		}
		if len(imgs) == 0 {
			return 0, nil, nil, nil, fmt.Errorf("%w: 缺少真实图片 URL，媒体上传通道未接入", ErrInvalid)
		}
		if len(imgs) > 9 {
			return 0, nil, nil, nil, fmt.Errorf("%w: 图片最多 9 张", ErrInvalid)
		}
		return entity.MediaImage, imgs, nil, nil, nil
	case "video", "2":
		if videoURL == nil || strings.TrimSpace(*videoURL) == "" {
			return 0, nil, nil, nil, fmt.Errorf("%w: 缺少真实视频 URL，媒体上传通道未接入", ErrInvalid)
		}
		if coverURL == nil || strings.TrimSpace(*coverURL) == "" {
			return 0, nil, nil, nil, fmt.Errorf("%w: 缺少真实视频封面 URL，媒体上传通道未接入", ErrInvalid)
		}
		return entity.MediaVideo, []string{}, videoURL, coverURL, nil
	default:
		return 0, nil, nil, nil, fmt.Errorf("%w: media_type", ErrInvalid)
	}
}

func mediaTypeString(mt int16) string {
	switch mt {
	case entity.MediaImage:
		return "image"
	case entity.MediaVideo:
		return "video"
	default:
		return "none"
	}
}

func (u *Service) mapPosts(ctx context.Context, list []entity.WysPost, viewerID string) ([]PostDTO, error) {
	if len(list) == 0 {
		return []PostDTO{}, nil
	}
	ids := make([]uuid.UUID, 0, len(list))
	authorIDs := make([]string, 0, len(list))
	topicIDs := map[uuid.UUID]struct{}{}
	for _, p := range list {
		ids = append(ids, p.ID)
		authorIDs = append(authorIDs, p.UserID)
		if p.TopicID != nil {
			topicIDs[*p.TopicID] = struct{}{}
		}
	}
	liked, err := u.repo.LikedPostIDs(ctx, viewerID, ids)
	if err != nil {
		return nil, err
	}
	authors, err := u.repo.AuthorsByIDs(ctx, authorIDs)
	if err != nil {
		return nil, err
	}
	topicIDList := make([]uuid.UUID, 0, len(topicIDs))
	for tid := range topicIDs {
		topicIDList = append(topicIDList, tid)
	}
	topics, err := u.repo.TopicsByIDs(ctx, topicIDList)
	if err != nil {
		return nil, err
	}
	feed, err := u.loadFeedCanonical(ctx, list)
	if err != nil {
		return nil, err
	}
	out := make([]PostDTO, 0, len(list))
	for _, p := range list {
		dto, err := u.projectPost(ctx, &p, viewerID, authors, liked, topics, feed)
		if err != nil {
			return nil, err
		}
		out = append(out, *dto)
	}
	return out, nil
}

func (u *Service) buildPostDTO(ctx context.Context, p *entity.WysPost, viewerID string, withPreview bool) (*PostDTO, error) {
	authors, err := u.repo.AuthorsByIDs(ctx, []string{p.UserID})
	if err != nil {
		return nil, err
	}
	liked, err := u.repo.LikedPostIDs(ctx, viewerID, []uuid.UUID{p.ID})
	if err != nil {
		return nil, err
	}
	topics := map[uuid.UUID]entity.WysTopic{}
	if p.TopicID != nil {
		if t, err := u.repo.GetTopic(ctx, *p.TopicID); err == nil {
			topics[*p.TopicID] = *t
		}
	}
	feed, err := u.loadFeedCanonical(ctx, []entity.WysPost{*p})
	if err != nil {
		return nil, err
	}
	dto, err := u.projectPost(ctx, p, viewerID, authors, liked, topics, feed)
	if err != nil {
		return nil, err
	}
	if !withPreview {
		dto.PreviewComments = []CommentDTO{}
	}
	return dto, nil
}

func (u *Service) projectPost(
	ctx context.Context,
	p *entity.WysPost,
	viewerID string,
	authors map[string]entity.AuthorProfile,
	liked map[uuid.UUID]bool,
	topics map[uuid.UUID]entity.WysTopic,
	feed *feedCanonical,
) (*PostDTO, error) {
	images := []string{}
	_ = json.Unmarshal(p.ImageURLs, &images)
	if images == nil {
		images = []string{}
	}
	a := authors[p.UserID]
	nickname := a.Nickname
	if nickname == "" {
		nickname = "用户"
	}
	var topic *TopicBriefDTO
	if p.TopicID != nil {
		if t, ok := topics[*p.TopicID]; ok {
			topic = &TopicBriefDTO{ID: t.ID.String(), Name: t.Name, IsAskEveryone: t.IsAskEveryone}
		}
	}
	previewDTOs := []CommentDTO{}
	commentCount := p.CommentCount
	if feed != nil && feed.switched {
		// cutover 后 feed 必须读 canonical，否则旧列会显示过期总数/预览。
		commentCount = int(feed.counts[p.ID])
		if cached, ok := feed.previews[p.ID]; ok {
			previewDTOs = cached
		}
	} else {
		previews, err := u.repo.PreviewComments(ctx, p.ID, 2)
		if err != nil {
			return nil, err
		}
		previewDTOs, err = u.mapComments(ctx, previews)
		if err != nil {
			return nil, err
		}
	}
	return &PostDTO{
		ID: p.ID.String(), UserID: p.UserID, Nickname: nickname, Avatar: a.Avatar,
		Content: p.Content, PublishTime: p.CreatedAt.UTC().Format(time.RFC3339),
		Source: p.Source, MediaType: mediaTypeString(p.MediaType), Images: images,
		VideoURL: p.VideoURL, VideoCoverURL: p.VideoCoverURL,
		LikeCount: p.LikeCount, CommentCount: commentCount,
		IsLiked: liked[p.ID], IsMine: p.UserID == viewerID,
		IsAskEveryone: p.IsAskEveryone, Topic: topic, PreviewComments: previewDTOs,
	}, nil
}

func (u *Service) mapComments(ctx context.Context, list []entity.WysPostComment) ([]CommentDTO, error) {
	if len(list) == 0 {
		return []CommentDTO{}, nil
	}
	ids := make([]string, 0, len(list))
	for _, c := range list {
		ids = append(ids, c.UserID)
	}
	authors, err := u.repo.AuthorsByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]CommentDTO, 0, len(list))
	for _, c := range list {
		a := authors[c.UserID]
		nick := a.Nickname
		if nick == "" {
			nick = "用户"
		}
		out = append(out, CommentDTO{
			ID: c.ID.String(), PostID: c.PostID.String(), Nickname: nick, Avatar: a.Avatar,
			Content: c.Content, CreateTime: c.CreatedAt.UTC().Format(time.RFC3339),
			ReplyToNickname: c.ReplyToNickname,
		})
	}
	return out, nil
}
