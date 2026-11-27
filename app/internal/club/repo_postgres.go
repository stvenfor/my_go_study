// repo_postgres.go 车友会 Postgres 仓储、建表兜底与种子。
package club

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ErrClubNotFound 车友会不存在。
var ErrClubNotFound = errors.New("车友会不存在")

type PostgresRepository struct {
	db *gorm.DB
}

func NewPostgresRepository(db *gorm.DB) *PostgresRepository {
	return &PostgresRepository{db: db}
}

// EnsureSchema 幂等建表兜底（权威 DDL 见 migrations/）。
func EnsureSchema(db *gorm.DB) error {
	if db == nil {
		return errors.New("db nil")
	}
	return db.AutoMigrate(&Club{}, &Filter{}, &Post{}, &Membership{})
}

func (r *PostgresRepository) GetClub(ctx context.Context) (*Club, error) {
	var row Club
	err := r.db.WithContext(ctx).Order("sort ASC, club_id ASC").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrClubNotFound
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *PostgresRepository) ListFilters(ctx context.Context, clubID string) ([]Filter, error) {
	var rows []Filter
	err := r.db.WithContext(ctx).
		Where("club_id = ?", clubID).
		Order("sort ASC, filter_id ASC").
		Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) ListPosts(ctx context.Context, clubID, category string) ([]Post, error) {
	var rows []Post
	q := r.db.WithContext(ctx).Where("club_id = ?", clubID)
	if category != "" {
		q = q.Where("category = ?", category)
	}
	err := q.Order("sort ASC, post_id ASC").Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) IsMember(ctx context.Context, clubID, userID string) (bool, error) {
	var count int64
	err := r.db.WithContext(ctx).
		Model(&Membership{}).
		Where("club_id = ? AND user_id = ?", clubID, userID).
		Count(&count).Error
	return count > 0, err
}

func (r *PostgresRepository) AddMember(ctx context.Context, clubID, userID string) error {
	return r.db.WithContext(ctx).Exec(`
		INSERT INTO wys_club_memberships (club_id, user_id)
		VALUES (?, ?)
		ON CONFLICT (club_id, user_id) DO NOTHING
	`, clubID, userID).Error
}

// EnsureSeed 写入车友会信息 / 分类 / 帖子（幂等）。
func EnsureSeed(db *gorm.DB) error {
	if db == nil {
		return errors.New("db nil")
	}
	clubs := []Club{
		{ID: "moting", Name: "莫听Club", AvatarText: "Club", AvatarURL: "https://picsum.photos/seed/club-cover/160/160", Intro: "AI 算力与产业趋势交流社区", PostCount: 127, MemberCount: 1040, Sort: 1},
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&clubs).Error; err != nil {
		return err
	}

	filters := []Filter{
		{ID: "latest", ClubID: "moting", Label: "最新", Sort: 1},
		{ID: "guest", ClubID: "moting", Label: "嘉宾分享", Sort: 2},
		{ID: "docs", ClubID: "moting", Label: "资料", Sort: 3},
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&filters).Error; err != nil {
		return err
	}

	posts := []Post{
		{
			ID: "post-78", ClubID: "moting", Author: "莫听官方", AvatarURL: "https://picsum.photos/seed/club1/80/80",
			PublishedOn: "06-24", Category: "docs", LikeCount: 32, CommentCount: 8, Sort: 1,
			Content:        "【官方纪要】本期聚焦 AI 算力与产业趋势，内容仅供合格投资者参考。",
			AttachmentName: "【莫听Club第78期】聊聊AI最靓的仔.pdf",
			AttachmentURL:  "https://example.com/club/78.pdf",
		},
		{
			ID: "post-77", ClubID: "moting", Author: "策略研究员", AvatarURL: "https://picsum.photos/seed/club2/80/80",
			PublishedOn: "06-20", Category: "guest", LikeCount: 18, CommentCount: 5, Sort: 2,
			Content: "当星舰遇到算力：嘉宾分享回顾与延伸阅读。",
		},
		{
			ID: "post-76", ClubID: "moting", Author: "运营小助手", AvatarURL: "https://picsum.photos/seed/club3/80/80",
			PublishedOn: "06-18", Category: "latest", LikeCount: 9, CommentCount: 2, Sort: 3,
			Content: "本周 Club 直播回放已上传，欢迎在资料区自取。",
		},
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&posts).Error
}
