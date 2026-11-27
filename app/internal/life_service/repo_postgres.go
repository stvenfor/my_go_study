// repo_postgres.go 生活服务 Postgres 仓储、建表兜底与种子。
package life_service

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
	return db.AutoMigrate(&Shortcut{}, &DailyItem{}, &Course{})
}

func (r *PostgresRepository) ListShortcuts(ctx context.Context) ([]Shortcut, error) {
	var rows []Shortcut
	err := r.db.WithContext(ctx).Order("sort ASC, shortcut_id ASC").Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) ListDaily(ctx context.Context) ([]DailyItem, error) {
	var rows []DailyItem
	err := r.db.WithContext(ctx).Order("sort ASC, daily_id ASC").Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) ListCourses(ctx context.Context) ([]Course, error) {
	var rows []Course
	err := r.db.WithContext(ctx).Order("sort ASC, course_id ASC").Find(&rows).Error
	return rows, err
}

// EnsureSeed 写入生活服务演示内容（幂等）。
func EnsureSeed(db *gorm.DB) error {
	if db == nil {
		return errors.New("db nil")
	}
	shortcuts := []Shortcut{
		{ID: "member", Label: "会员专享", Icon: "play", Tint: "#007AFF", Sort: 1},
		{ID: "transliter", Label: "跟读专栏", Icon: "article", Tint: "#FF9500", Sort: 2},
		{ID: "courses", Label: "其他课程", Icon: "grid", Tint: "#5856D6", Sort: 3},
		{ID: "tutorial", Label: "功能教程", Icon: "edit", Tint: "#34C759", Sort: 4},
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&shortcuts).Error; err != nil {
		return err
	}

	daily := []DailyItem{
		{ID: "etf", Title: "带你玩转 ETF", Tag: "直播中", AvatarURL: "https://picsum.photos/seed/life-v1/120/120", Sort: 1},
		{ID: "new-energy", Title: "新能源赛道解读", Tag: "回放", AvatarURL: "https://picsum.photos/seed/life-v2/120/120", Sort: 2},
		{ID: "short-video-ops", Title: "门店短视频运营", Tag: "直播中", AvatarURL: "https://picsum.photos/seed/life-v3/120/120", Sort: 3},
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&daily).Error; err != nil {
		return err
	}

	courses := []Course{
		{ID: "starship", Title: "【配置】当星舰撞上算力", Author: "尤国梁", CoverURL: "https://picsum.photos/seed/life-c1/400/240", IsLive: true, IsMember: true, Sort: 1},
		{ID: "gold", Title: "黄金恐贪定投实战", Author: "策略组", CoverURL: "https://picsum.photos/seed/life-c2/400/240", IsLive: false, IsMember: false, Sort: 2},
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&courses).Error
}
