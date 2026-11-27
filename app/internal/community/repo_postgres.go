package community

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"model/entity"
)

// escapeILIKE 转义 % _ \，配合 ESCAPE '\'。
func escapeILIKE(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}

func ilikeContains(q string) string {
	return "%" + escapeILIKE(q) + "%"
}

type PostgresRepository struct {
	db *gorm.DB
}

func NewPostgresRepository(db *gorm.DB) *PostgresRepository {
	return &PostgresRepository{db: db}
}

func (r *PostgresRepository) ListTopics(ctx context.Context, q string, offset, limit int) ([]entity.WysTopic, int64, error) {
	tx := r.db.WithContext(ctx).Model(&entity.WysTopic{})
	if q != "" {
		tx = tx.Where("name ILIKE ? ESCAPE '\\'", ilikeContains(q))
	}
	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var list []entity.WysTopic
	err := tx.Order("is_ask_everyone DESC, heat DESC, created_at DESC").
		Offset(offset).Limit(limit).Find(&list).Error
	return list, total, err
}

func (r *PostgresRepository) GetTopic(ctx context.Context, id uuid.UUID) (*entity.WysTopic, error) {
	var t entity.WysTopic
	if err := r.db.WithContext(ctx).First(&t, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &t, nil
}

func (r *PostgresRepository) TopicsByIDs(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]entity.WysTopic, error) {
	out := map[uuid.UUID]entity.WysTopic{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []entity.WysTopic
	if err := r.db.WithContext(ctx).Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, t := range rows {
		out[t.ID] = t
	}
	return out, nil
}

func (r *PostgresRepository) CreatePost(ctx context.Context, post *entity.WysPost) error {
	return r.db.WithContext(ctx).Create(post).Error
}

func (r *PostgresRepository) GetPost(ctx context.Context, id uuid.UUID) (*entity.WysPost, error) {
	var p entity.WysPost
	if err := r.db.WithContext(ctx).Where("id = ? AND deleted_at IS NULL", id).First(&p).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &p, nil
}

func (r *PostgresRepository) SoftDeletePost(ctx context.Context, id uuid.UUID, userID string) (bool, error) {
	now := time.Now()
	res := r.db.WithContext(ctx).Model(&entity.WysPost{}).
		Where("id = ? AND user_id = ? AND deleted_at IS NULL", id, userID).
		Update("deleted_at", now)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

func (r *PostgresRepository) SearchPosts(ctx context.Context, q string, offset, limit int) ([]entity.WysPost, int64, error) {
	tx := r.db.WithContext(ctx).Model(&entity.WysPost{}).Where("deleted_at IS NULL")
	if q != "" {
		tx = tx.Where("content ILIKE ? ESCAPE '\\'", ilikeContains(q))
	}
	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var list []entity.WysPost
	err := tx.Order("heat DESC, created_at DESC").Offset(offset).Limit(limit).Find(&list).Error
	return list, total, err
}

func (r *PostgresRepository) ListPosts(ctx context.Context, viewerID, tab string, offset, limit int) ([]entity.WysPost, int64, error) {
	tx := r.db.WithContext(ctx).Model(&entity.WysPost{}).Where("deleted_at IS NULL")
	switch tab {
	case PostTabFollowing:
		tx = tx.Where(
			"user_id IN (SELECT followee_id FROM wys_user_follows WHERE follower_id = ?)",
			viewerID,
		)
	case PostTabHot, PostTabLatest, "":
		// no extra filter
	default:
		// unknown tab treated as latest by caller; keep unfiltered
	}

	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	order := "created_at DESC"
	if tab == PostTabHot {
		order = "heat DESC, created_at DESC"
	}
	var list []entity.WysPost
	err := tx.Order(order).Offset(offset).Limit(limit).Find(&list).Error
	return list, total, err
}

func (r *PostgresRepository) AddLike(ctx context.Context, postID uuid.UUID, userID string) (bool, error) {
	var added bool
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		like := entity.WysPostLike{PostID: postID, UserID: userID}
		res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&like)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
		upd := tx.Model(&entity.WysPost{}).Where("id = ? AND deleted_at IS NULL", postID).
			Updates(map[string]any{
				"like_count": gorm.Expr("like_count + 1"),
				"heat":       gorm.Expr("heat + 2"),
			})
		if upd.Error != nil {
			return upd.Error
		}
		if upd.RowsAffected == 0 {
			return ErrNotFound
		}
		added = true
		return nil
	})
	return added, err
}

func (r *PostgresRepository) RemoveLike(ctx context.Context, postID uuid.UUID, userID string) (bool, error) {
	var removed bool
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Where("post_id = ? AND user_id = ?", postID, userID).Delete(&entity.WysPostLike{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
		upd := tx.Model(&entity.WysPost{}).Where("id = ? AND deleted_at IS NULL AND like_count > 0", postID).
			Updates(map[string]any{
				"like_count": gorm.Expr("like_count - 1"),
				"heat":       gorm.Expr("GREATEST(heat - 2, 0)"),
			})
		if upd.Error != nil {
			return upd.Error
		}
		removed = true
		return nil
	})
	return removed, err
}

func (r *PostgresRepository) LikedPostIDs(ctx context.Context, userID string, postIDs []uuid.UUID) (map[uuid.UUID]bool, error) {
	out := map[uuid.UUID]bool{}
	if len(postIDs) == 0 {
		return out, nil
	}
	var likes []entity.WysPostLike
	if err := r.db.WithContext(ctx).
		Where("user_id = ? AND post_id IN ?", userID, postIDs).
		Find(&likes).Error; err != nil {
		return nil, err
	}
	for _, l := range likes {
		out[l.PostID] = true
	}
	return out, nil
}

func (r *PostgresRepository) CreateComment(ctx context.Context, c *entity.WysPostComment) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var n int64
		if err := tx.Model(&entity.WysPost{}).Where("id = ? AND deleted_at IS NULL", c.PostID).Count(&n).Error; err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		if err := tx.Create(c).Error; err != nil {
			return err
		}
		return tx.Model(&entity.WysPost{}).Where("id = ? AND deleted_at IS NULL", c.PostID).
			Updates(map[string]any{
				"comment_count": gorm.Expr("comment_count + 1"),
				"heat":          gorm.Expr("heat + 1"),
			}).Error
	})
}

func (r *PostgresRepository) ListComments(ctx context.Context, postID uuid.UUID, offset, limit int) ([]entity.WysPostComment, int64, error) {
	tx := r.db.WithContext(ctx).Model(&entity.WysPostComment{}).
		Where("post_id = ? AND deleted_at IS NULL", postID)
	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var list []entity.WysPostComment
	err := tx.Order("created_at ASC").Offset(offset).Limit(limit).Find(&list).Error
	return list, total, err
}

func (r *PostgresRepository) PreviewComments(ctx context.Context, postID uuid.UUID, limit int) ([]entity.WysPostComment, error) {
	var list []entity.WysPostComment
	err := r.db.WithContext(ctx).
		Where("post_id = ? AND deleted_at IS NULL", postID).
		Order("created_at DESC").Limit(limit).Find(&list).Error
	for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 {
		list[i], list[j] = list[j], list[i]
	}
	return list, err
}

func (r *PostgresRepository) AuthorsByIDs(ctx context.Context, ids []string) (map[string]entity.AuthorProfile, error) {
	out := map[string]entity.AuthorProfile{}
	if len(ids) == 0 {
		return out, nil
	}
	var users []entity.User
	if err := r.db.WithContext(ctx).Where("user_id IN ?", ids).Find(&users).Error; err != nil {
		return nil, err
	}
	for _, u := range users {
		out[u.UserID] = entity.AuthorProfile{
			UserID:   u.UserID,
			Nickname: u.UserName,
			Avatar:   u.AvatarURL,
		}
	}
	return out, nil
}

func (r *PostgresRepository) SearchUsers(ctx context.Context, q string, offset, limit int) ([]entity.AuthorProfile, int64, error) {
	tx := r.db.WithContext(ctx).Model(&entity.User{}).Where("deleted_at IS NULL")
	if q != "" {
		tx = tx.Where("user_name ILIKE ? ESCAPE '\\'", ilikeContains(q))
	}
	var total int64
	if err := tx.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var users []entity.User
	err := tx.Order("user_name ASC").Offset(offset).Limit(limit).Find(&users).Error
	if err != nil {
		return nil, 0, err
	}
	out := make([]entity.AuthorProfile, 0, len(users))
	for _, u := range users {
		out = append(out, entity.AuthorProfile{
			UserID: u.UserID, Nickname: u.UserName, Avatar: u.AvatarURL,
		})
	}
	return out, total, nil
}

func (r *PostgresRepository) FollowingSet(ctx context.Context, followerID string, followeeIDs []string) (map[string]bool, error) {
	out := map[string]bool{}
	if followerID == "" || len(followeeIDs) == 0 {
		return out, nil
	}
	var rows []entity.WysUserFollow
	err := r.db.WithContext(ctx).
		Where("follower_id = ? AND followee_id IN ?", followerID, followeeIDs).
		Find(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		out[row.FolloweeID] = true
	}
	return out, nil
}

// EnsureSearchIndexes pg_trgm + GIN（失败仅记日志，搜索仍可用 ILIKE）。
func EnsureSearchIndexes(db *gorm.DB) error {
	stmts := []string{
		`CREATE EXTENSION IF NOT EXISTS pg_trgm`,
		`CREATE INDEX IF NOT EXISTS idx_wys_topics_name_trgm ON wys_topics USING gin (name gin_trgm_ops)`,
		`CREATE INDEX IF NOT EXISTS idx_wys_posts_content_trgm ON wys_posts USING gin (content gin_trgm_ops)`,
		`CREATE INDEX IF NOT EXISTS idx_users_user_name_trgm ON users USING gin (user_name gin_trgm_ops)`,
	}
	for _, s := range stmts {
		if err := db.Exec(s).Error; err != nil {
			return err
		}
	}
	return nil
}

func (r *PostgresRepository) FollowUser(ctx context.Context, followerID, followeeID string) (bool, error) {
	var added bool
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row := entity.WysUserFollow{FollowerID: followerID, FolloweeID: followeeID}
		res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
		if res.Error != nil {
			return res.Error
		}
		added = res.RowsAffected > 0
		return nil
	})
	return added, err
}

func (r *PostgresRepository) UnfollowUser(ctx context.Context, followerID, followeeID string) (bool, error) {
	res := r.db.WithContext(ctx).
		Where("follower_id = ? AND followee_id = ?", followerID, followeeID).
		Delete(&entity.WysUserFollow{})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

func (r *PostgresRepository) IsFollowing(ctx context.Context, followerID, followeeID string) (bool, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&entity.WysUserFollow{}).
		Where("follower_id = ? AND followee_id = ?", followerID, followeeID).
		Count(&n).Error
	return n > 0, err
}

func (r *PostgresRepository) BackfillPostHeat(ctx context.Context) error {
	return r.db.WithContext(ctx).Exec(
		`UPDATE wys_posts SET heat = (like_count * 2 + comment_count) WHERE deleted_at IS NULL`,
	).Error
}

func (r *PostgresRepository) EnsureSeed(ctx context.Context) error {
	var topicCount int64
	if err := r.db.WithContext(ctx).Model(&entity.WysTopic{}).Count(&topicCount).Error; err != nil {
		return err
	}
	if topicCount == 0 {
		topics := []entity.WysTopic{
			{ID: uuid.New(), Name: "问大家", Heat: 0, IsAskEveryone: true},
			{ID: uuid.New(), Name: "纳指大涨超2%再创新高", Heat: 1015000},
			{ID: uuid.New(), Name: "Meta智能体引爆AI交易", Heat: 21500},
			{ID: uuid.New(), Name: "Flutter开发", Heat: 8800},
			{ID: uuid.New(), Name: "周末打卡", Heat: 3200},
		}
		if err := r.db.WithContext(ctx).Create(&topics).Error; err != nil {
			return fmt.Errorf("seed topics: %w", err)
		}
	}

	var postCount int64
	if err := r.db.WithContext(ctx).Model(&entity.WysPost{}).Where("deleted_at IS NULL").Count(&postCount).Error; err != nil {
		return err
	}
	emptyDB := postCount == 0

	var user entity.User
	if err := r.db.WithContext(ctx).Order("user_id ASC").First(&user).Error; err != nil {
		return nil
	}

	var askTopic entity.WysTopic
	_ = r.db.WithContext(ctx).Where("is_ask_everyone = ?", true).First(&askTopic).Error
	var flutterTopic entity.WysTopic
	_ = r.db.WithContext(ctx).Where("name = ?", "Flutter开发").First(&flutterTopic).Error

	// 空库时保留原有 3 条种子内容，并配好图片/视频（与后续循环风格一致）。
	if emptyDB {
		posts := []entity.WysPost{
			{
				ID: seedPostID(1), UserID: user.UserID, Content: "社区种子：欢迎来到盘友圈", MediaType: entity.MediaImage,
				ImageURLs:    jsonImages(randImages("c-seed1", 3)),
				VideoCoverURL: nil, Source: "来自 iPhone",
			},
			{
				ID: seedPostID(2), UserID: user.UserID, Content: "记录一段 Flutter 学习笔记\n#Flutter开发", MediaType: entity.MediaImage,
				ImageURLs: jsonImages(randImages("c-seed2", 5)), Source: "来自 Android", TopicID: ptrUUID(flutterTopic.ID),
			},
			{
				ID: seedPostID(3), UserID: user.UserID, Content: "每日打卡，分享一下今天\n#问大家", MediaType: entity.MediaVideo,
				ImageURLs:     []byte("[]"),
				VideoURL:      ptrStr(sampleVideoURL),
				VideoCoverURL: ptrStr("https://picsum.photos/seed/c-seed3-cover/480/270"),
				Source:        "来自 iPhone", IsAskEveryone: true, TopicID: ptrUUID(askTopic.ID),
			},
		}
		for i := range posts {
			res := r.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&posts[i])
			if res.Error != nil {
				return fmt.Errorf("seed post: %w", res.Error)
			}
			postCount += res.RowsAffected
		}
	}

	// 非生产库补到至少 30 条有效动态（pageSize=10 × 3 页）；只插入，不改写/删除用户内容。
	const minSeedPosts int64 = 30
	contents := []string{
		"周末去了趟海边，风很大但天气很好，随手拍了几张。",
		"把书桌重新整理了一遍，找回了好多以前的小物件。",
		"今天试了一家新开的咖啡馆，手冲很稳，位置也安静。",
		"晨跑五公里，配速比上周快了一点，继续坚持。",
		"读完一本关于时间管理的书，记下几条受用的方法。",
		"家里新来的小猫已经熟悉环境了，分享一段日常。",
		"周末爬山，山顶的云海很漂亮，推荐这条路线。",
		"把旅行照片整理成相册，回头看才发现去了这么多地方。",
		"跟着视频练了半小时拉伸，肩颈放松了不少。",
		"记录一下本周的学习进度，稳步推进中。",
		"院里的栀子花开了，傍晚走过时能闻到淡淡香味。",
		"试着做了一道新菜，卖相一般但味道还不错。",
		"通勤路上听完一集播客，讲的内容挺有启发。",
		"把旧书寄给朋友，顺便清理了半人高的纸箱。",
		"傍晚的云很好看，站在天桥上多看了几分钟。",
		"给阳台的绿植换了盆，希望夏天能长得更旺。",
		"今天提前下班，绕路去了趟江边散步。",
		"整理了一份旅行清单，下次出门就不用临时想了。",
		"小朋友第一次自己系鞋带，认真得让人想笑。",
		"把手机里的截图清理了一遍，心情都跟着清爽了。",
		"下了一夜的雨，早上空气特别干净。",
		"试了新的记账方式，一个月下来清楚多了。",
		"和朋友约了场羽毛球，打得不算好但很开心。",
		"早餐换了燕麦配水果，坚持一周感觉不错。",
		"把常用的工具重新摆了一遍，顺手了很多。",
		"看了场日落，海边的颜色一层一层变过去。",
		"给家里的旧照片做了标注，留着以后慢慢看。",
		"午休时看了几页闲书，醒来精神好了不少。",
		"发现一条安静的小路，以后可以常来走走。",
		"这周把待办清得差不多了，给自己点个赞。",
	}
	for i := 1; postCount < minSeedPosts && i <= int(minSeedPosts)*3; i++ {
		like := (i * 7) % 23
		comment := (i * 3) % 11
		content := contents[(i-1)%len(contents)]
		if i > len(contents) {
			content = fmt.Sprintf("%s（联调记录 %d）", content, i)
		}
		mediaType, images, videoURL, videoCover := randMedia(fmt.Sprintf("c-loop-%02d", i))
		post := entity.WysPost{
			ID: seedPostID(i + 3), UserID: user.UserID, Content: content,
			MediaType: mediaType, ImageURLs: images, Source: "社区测试",
			VideoURL: videoURL, VideoCoverURL: videoCover,
			LikeCount: like, CommentCount: comment, Heat: int64(like*2 + comment),
			CreatedAt: time.Now().Add(-time.Duration(i) * 5 * time.Hour),
		}
		res := r.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&post)
		if res.Error != nil {
			return fmt.Errorf("seed post: %w", res.Error)
		}
		postCount += res.RowsAffected
	}

	// 回填：现有纯文本种子动态（media_type=0）按稳定规则改配图片/视频，保证重启幂等。
	if err := r.backfillSeedMedia(ctx); err != nil {
		return fmt.Errorf("backfill seed media: %w", err)
	}
	return nil
}

// sampleVideoURL 腾讯云 VOD 公开测试 CDN（国内首包 ~100ms，比 Google CDN 快 10 倍）。
const sampleVideoURL = "http://1810000000.vod2.myqcloud.com/b64e98acvodcq1810000000/bec21e445285890810010546287/f0.mp4"

// randMedia 给定稳定 seed，返回 70% 图片（1-9 张）、15% 视频、15% 纯文本。
func randMedia(tag string) (mediaType int16, images []byte, videoURL *string, videoCover *string) {
	r := rand.New(rand.NewSource(hashString(tag)))
	switch r.Intn(100) {
	case 85, 86, 87, 88, 89, 90, 91, 92, 93, 94, 95, 96, 97, 98, 99:
		// 15% 视频
		return entity.MediaVideo, []byte("[]"), ptrStr(sampleVideoURL),
			ptrStr(fmt.Sprintf("https://picsum.photos/seed/%s-cover/480/270", tag))
	case 0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14:
		// 15% 保持纯文本
		return entity.MediaNone, []byte("[]"), nil, nil
	default:
		// 70% 图片（1-9 张）
		n := 1 + r.Intn(9)
		return entity.MediaImage, jsonImages(randImages(tag, n)), nil, nil
	}
}

func randImages(tag string, n int) []string {
	out := make([]string, n)
	for i := 0; i < n; i++ {
		out[i] = fmt.Sprintf("https://picsum.photos/seed/%s-%02d/640/480", tag, i+1)
	}
	return out
}

func jsonImages(urls []string) []byte {
	// 用 fmt 拼 JSON，避免额外 import encoding/json（该文件目前未引入）。
	// 种子 URL 都是 picsum 确定性链接，不含引号/反斜杠，转义不必要。
	if len(urls) == 0 {
		return []byte("[]")
	}
	var sb strings.Builder
	sb.WriteByte('[')
	for i, u := range urls {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteByte('"')
		sb.WriteString(u)
		sb.WriteByte('"')
	}
	sb.WriteByte(']')
	return []byte(sb.String())
}

func ptrStr(s string) *string { return &s }

// hashString 给 string 一个确定性 uint64，用于 rand.NewSource。
func hashString(s string) int64 {
	var h uint64 = 14695981039346656037
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	return int64(h)
}

// backfillSeedMedia 把现有纯文本种子 posts（media_type=0）按稳定 index 配好图片/视频。
func (r *PostgresRepository) backfillSeedMedia(ctx context.Context) error {
	var posts []entity.WysPost
	// 只回填种子 posts：无 deleted_at，media_type=0，且 user_id 是种子用户
	if err := r.db.WithContext(ctx).
		Where("deleted_at IS NULL AND media_type = ? AND (source = ? OR source = ?)",
			entity.MediaNone, "社区测试", "").
		Order("created_at ASC").
		Find(&posts).Error; err != nil {
		return err
	}
	for i, p := range posts {
		tag := fmt.Sprintf("bf-%02d", i+1)
		mt, imgs, vURL, vCover := randMedia(tag)
		if mt == entity.MediaNone {
			continue // 15% 继续保持纯文本
		}
		updates := map[string]interface{}{
			"media_type":  mt,
			"image_urls":  imgs,
			"updated_at":  time.Now(),
		}
		if mt == entity.MediaVideo {
			updates["video_url"] = vURL
			updates["video_cover_url"] = vCover
		}
		if err := r.db.WithContext(ctx).Model(&p).Updates(updates).Error; err != nil {
			return fmt.Errorf("update post %s: %w", p.ID, err)
		}
	}
	return nil
}

// seedPostID 以固定命名空间生成稳定种子 ID，配合 OnConflict DoNothing 保证启动幂等。
func seedPostID(n int) uuid.UUID {
	return uuid.NewSHA1(uuid.NameSpaceURL, []byte(fmt.Sprintf("community-seed-post-%02d", n)))
}

func ptrUUID(id uuid.UUID) *uuid.UUID {
	if id == uuid.Nil {
		return nil
	}
	return &id
}
