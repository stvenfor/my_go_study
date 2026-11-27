// repo_postgres.go 跟读 Feed Postgres 仓储、建表兜底与种子。
package transliter

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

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
	return db.AutoMigrate(
		&Banner{},
		&Category{},
		&Feature{},
		&RecentItem{},
		&Expert{},
		&EditorPick{},
		&Album{},
		&Guess{},
	)
}

func (r *PostgresRepository) ListBanners(ctx context.Context) ([]Banner, error) {
	var rows []Banner
	err := r.db.WithContext(ctx).Order("sort ASC, banner_id ASC").Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) ListCategories(ctx context.Context) ([]Category, error) {
	var rows []Category
	err := r.db.WithContext(ctx).Order("sort ASC, category_id ASC").Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) ListFeatures(ctx context.Context) ([]Feature, error) {
	var rows []Feature
	err := r.db.WithContext(ctx).Order("sort ASC, feature_id ASC").Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) ListRecent(ctx context.Context) ([]RecentItem, error) {
	var rows []RecentItem
	err := r.db.WithContext(ctx).Order("sort ASC, item_id ASC").Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) ListExperts(ctx context.Context) ([]Expert, error) {
	var rows []Expert
	err := r.db.WithContext(ctx).Order("sort ASC, expert_id ASC").Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) ListEditorPicks(ctx context.Context) ([]EditorPick, error) {
	var rows []EditorPick
	err := r.db.WithContext(ctx).Order("sort ASC, item_id ASC").Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) ListAlbums(ctx context.Context) ([]Album, error) {
	var rows []Album
	err := r.db.WithContext(ctx).Order("sort ASC, album_id ASC").Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) ListGuesses(ctx context.Context) ([]Guess, error) {
	var rows []Guess
	err := r.db.WithContext(ctx).Order("sort ASC, item_id ASC").Find(&rows).Error
	return rows, err
}

// EnsureSeed 写入跟读 Feed 全部区块（幂等）。
func EnsureSeed(db *gorm.DB) error {
	if db == nil {
		return errors.New("db nil")
	}
	banners := []Banner{
		{ID: "banner-1", Title: "每日跟读挑战", ImageKey: "home_transliter_home_banner_main", ImageURL: "https://picsum.photos/seed/transliter-banner/800/320", Tag: "AD", Sort: 1},
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&banners).Error; err != nil {
		return err
	}

	categories := []Category{
		{ID: "svip", Label: "SVIP", Accent: "#E6A23C", Sort: 1},
		{ID: "transliter", Label: "跟读", Accent: "", Sort: 2},
		{ID: "listening", Label: "听力", Accent: "", Sort: 3},
		{ID: "theater", Label: "小剧场", Accent: "", Sort: 4},
		{ID: "topic", Label: "专题", Accent: "", Sort: 5},
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&categories).Error; err != nil {
		return err
	}

	features := []Feature{
		{ID: "check-in", Label: "每日打卡", IconKey: "home_transliter_home_feature_check_in", Action: "check_in", Sort: 1},
		{ID: "movie-words", Label: "影视单词", IconKey: "home_transliter_home_feature_movie_words", Action: "movie_words", Sort: 2},
		{ID: "classic-theater", Label: "经典剧场", IconKey: "home_transliter_home_feature_classic_theater", Action: "classic_theater", Sort: 3},
		{ID: "rank", Label: "排行榜", IconKey: "home_transliter_home_feature_rank", Action: "hot_rank", Sort: 4},
		{ID: "all-videos", Label: "全部视频", IconKey: "home_transliter_home_feature_all_videos", Action: "all_videos", Sort: 5},
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&features).Error; err != nil {
		return err
	}

	recent := []RecentItem{
		{ID: "recent-1", Title: "穿梭在迷宫的勇士", Duration: "03:24", CoverKey: "home_transliter_home_cover_05", CoverURL: "https://picsum.photos/seed/transliter-r1/240/136", Sort: 1},
		{ID: "recent-2", Title: "萌宠部落", Duration: "02:18", CoverKey: "home_transliter_home_cover_06", CoverURL: "https://picsum.photos/seed/transliter-r2/240/136", Sort: 2},
		{ID: "recent-3", Title: "完美的世界", Duration: "04:05", CoverKey: "home_transliter_home_cover_07", CoverURL: "https://picsum.photos/seed/transliter-r3/240/136", Sort: 3},
		{ID: "recent-4", Title: "小猪佩奇", Duration: "01:56", CoverKey: "home_transliter_home_cover_08", CoverURL: "https://picsum.photos/seed/transliter-r4/240/136", Sort: 4},
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&recent).Error; err != nil {
		return err
	}

	experts := []Expert{
		{ID: "expert-1", Title: "英语启蒙课堂", UserName: "蓝儿老师Joyue", Subtitle: "跟读练习 · 初级", Duration: "02:30", CoverKey: "home_transliter_home_cover_09", CoverURL: "https://picsum.photos/seed/transliter-e1/320/192", Sort: 1},
		{ID: "expert-2", Title: "趣味跟读挑战", UserName: "跟读达人", Subtitle: "动画跟读 · 中级", Duration: "02:30", CoverKey: "home_transliter_home_cover_10", CoverURL: "https://picsum.photos/seed/transliter-e2/320/192", Sort: 2},
		{ID: "expert-3", Title: "诵读之星", UserName: "朗读爱好者", Subtitle: "经典诵读", Duration: "02:30", CoverKey: "home_transliter_home_cover_11", CoverURL: "https://picsum.photos/seed/transliter-e3/320/192", Sort: 3},
		{ID: "expert-4", Title: "动画跟读秀", UserName: "动画迷", Subtitle: "角色模仿", Duration: "02:30", CoverKey: "home_transliter_home_cover_12", CoverURL: "https://picsum.photos/seed/transliter-e4/320/192", Sort: 4},
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&experts).Error; err != nil {
		return err
	}

	picks := []EditorPick{
		{ID: "pick-1", Title: "经典动画跟读", Subtitle: "跟佩奇一起快乐学英语", CoverKey: "home_transliter_home_cover_01", CoverURL: "https://picsum.photos/seed/transliter-p1/280/168", Sort: 1},
		{ID: "pick-2", Title: "英语启蒙课堂", Subtitle: "零基础也能开口说", CoverKey: "home_transliter_home_cover_02", CoverURL: "https://picsum.photos/seed/transliter-p2/280/168", Sort: 2},
		{ID: "pick-3", Title: "趣味跟读挑战", Subtitle: "模仿经典电影片段", CoverKey: "home_transliter_home_cover_03", CoverURL: "https://picsum.photos/seed/transliter-p3/280/168", Sort: 3},
		{ID: "pick-4", Title: "每日跟读练习", Subtitle: "坚持打卡领奖励", CoverKey: "home_transliter_home_cover_04", CoverURL: "https://picsum.photos/seed/transliter-p4/280/168", Sort: 4},
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&picks).Error; err != nil {
		return err
	}

	albums := []Album{
		{ID: "album-1", Title: "小猪佩奇", Episodes: "52集", CoverKey: "home_transliter_home_cover_05", CoverURL: "https://picsum.photos/seed/transliter-a1/220/160", Sort: 1},
		{ID: "album-2", Title: "冰雪奇缘", Episodes: "12集", CoverKey: "home_transliter_home_cover_06", CoverURL: "https://picsum.photos/seed/transliter-a2/220/160", Sort: 2},
		{ID: "album-3", Title: "狮子王", Episodes: "8集", CoverKey: "home_transliter_home_cover_07", CoverURL: "https://picsum.photos/seed/transliter-a3/220/160", Sort: 3},
		{ID: "album-4", Title: "海底总动员", Episodes: "16集", CoverKey: "home_transliter_home_cover_08", CoverURL: "https://picsum.photos/seed/transliter-a4/220/160", Sort: 4},
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&albums).Error; err != nil {
		return err
	}

	guesses := []Guess{
		{ID: "guess-1", Title: "趣味英语跟读", Meta: "6.8万播放 · 05:12", CoverKey: "home_transliter_home_cover_09", CoverURL: "https://picsum.photos/seed/transliter-g1/112/112", Sort: 1},
		{ID: "guess-2", Title: "经典电影片段", Meta: "9.2万播放 · 03:45", CoverKey: "home_transliter_home_cover_10", CoverURL: "https://picsum.photos/seed/transliter-g2/112/112", Sort: 2},
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&guesses).Error
}
