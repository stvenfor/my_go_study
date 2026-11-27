// service.go 生活服务域 —— 快捷入口 / 每日推荐 / 热门课程。
package life_service

import (
	"context"
)

// Shortcut 快捷入口。
type Shortcut struct {
	ID    string `json:"id" gorm:"column:shortcut_id;primaryKey"`
	Label string `json:"label" gorm:"column:label"`
	Icon  string `json:"icon" gorm:"column:icon"`
	Tint  string `json:"tint" gorm:"column:tint"`
	Sort  int    `json:"-" gorm:"column:sort"`
}

func (Shortcut) TableName() string { return "wys_life_shortcuts" }

// DailyItem 每日推荐。
type DailyItem struct {
	ID        string `json:"id" gorm:"column:daily_id;primaryKey"`
	Title     string `json:"title" gorm:"column:title"`
	Tag       string `json:"tag" gorm:"column:tag"`
	AvatarURL string `json:"avatar_url" gorm:"column:avatar_url"`
	Sort      int    `json:"-" gorm:"column:sort"`
}

func (DailyItem) TableName() string { return "wys_life_daily_items" }

// Course 热门课程。
type Course struct {
	ID       string `json:"id" gorm:"column:course_id;primaryKey"`
	Title    string `json:"title" gorm:"column:title"`
	Author   string `json:"author" gorm:"column:author"`
	CoverURL string `json:"cover_url" gorm:"column:cover_url"`
	IsLive   bool   `json:"is_live" gorm:"column:is_live"`
	IsMember bool   `json:"is_member" gorm:"column:is_member"`
	Sort     int    `json:"-" gorm:"column:sort"`
}

func (Course) TableName() string { return "wys_life_courses" }

// Feed 生活服务页聚合。
type Feed struct {
	Shortcuts []Shortcut  `json:"shortcuts"`
	Daily     []DailyItem `json:"daily"`
	Courses   []Course    `json:"courses"`
}

// Repository 生活服务仓储。
type Repository interface {
	ListShortcuts(ctx context.Context) ([]Shortcut, error)
	ListDaily(ctx context.Context) ([]DailyItem, error)
	ListCourses(ctx context.Context) ([]Course, error)
}

// Service 生活服务域。
type Service struct {
	repo Repository
}

func NewService(repo Repository) *Service {
	return &Service{repo: repo}
}

// Feed GET /api/v1/home/life-service。
func (s *Service) Feed(ctx context.Context) (*Feed, error) {
	shortcuts, err := s.repo.ListShortcuts(ctx)
	if err != nil {
		return nil, err
	}
	daily, err := s.repo.ListDaily(ctx)
	if err != nil {
		return nil, err
	}
	courses, err := s.repo.ListCourses(ctx)
	if err != nil {
		return nil, err
	}
	if shortcuts == nil {
		shortcuts = []Shortcut{}
	}
	if daily == nil {
		daily = []DailyItem{}
	}
	if courses == nil {
		courses = []Course{}
	}
	return &Feed{Shortcuts: shortcuts, Daily: daily, Courses: courses}, nil
}
