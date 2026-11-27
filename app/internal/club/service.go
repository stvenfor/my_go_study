// service.go 车友会域 —— 会所信息 / 分类 / 帖子 / 加入。
package club

import (
	"context"
	"time"
)

// Club 车友会信息。
type Club struct {
	ID          string `json:"id" gorm:"column:club_id;primaryKey"`
	Name        string `json:"name" gorm:"column:name"`
	AvatarText  string `json:"avatar_text" gorm:"column:avatar_text"`
	AvatarURL   string `json:"avatar_url" gorm:"column:avatar_url"`
	Intro       string `json:"intro" gorm:"column:intro"`
	PostCount   int    `json:"post_count" gorm:"column:post_count"`
	MemberCount int    `json:"member_count" gorm:"column:member_count"`
	Sort        int    `json:"-" gorm:"column:sort"`
	Joined      bool   `json:"joined" gorm:"-"`
}

func (Club) TableName() string { return "wys_clubs" }

// Filter 帖子分类。
type Filter struct {
	ID     string `json:"key" gorm:"column:filter_id;primaryKey"`
	ClubID string `json:"-" gorm:"column:club_id"`
	Label  string `json:"label" gorm:"column:label"`
	Sort   int    `json:"-" gorm:"column:sort"`
}

func (Filter) TableName() string { return "wys_club_filters" }

// Post 车友会帖子。
type Post struct {
	ID             string `json:"id" gorm:"column:post_id;primaryKey"`
	ClubID         string `json:"-" gorm:"column:club_id"`
	Author         string `json:"author" gorm:"column:author"`
	AvatarURL      string `json:"avatar_url" gorm:"column:avatar_url"`
	PublishedOn    string `json:"published_on" gorm:"column:published_on"`
	Content        string `json:"content" gorm:"column:content"`
	AttachmentName string `json:"attachment_name" gorm:"column:attachment_name"`
	AttachmentURL  string `json:"attachment_url" gorm:"column:attachment_url"`
	Category       string `json:"category" gorm:"column:category"`
	LikeCount      int    `json:"like_count" gorm:"column:like_count"`
	CommentCount   int    `json:"comment_count" gorm:"column:comment_count"`
	Sort           int    `json:"-" gorm:"column:sort"`
}

func (Post) TableName() string { return "wys_club_posts" }

// Membership 成员关系。
type Membership struct {
	ClubID    string    `gorm:"column:club_id;primaryKey"`
	UserID    string    `gorm:"column:user_id;primaryKey"`
	CreatedAt time.Time `gorm:"column:created_at;autoCreateTime"`
}

func (Membership) TableName() string { return "wys_club_memberships" }

// Overview GET /api/v1/home/club 聚合。
type Overview struct {
	Club    *Club    `json:"club"`
	Filters []Filter `json:"filters"`
	Posts   []Post   `json:"posts"`
}

// Repository 车友会仓储。
type Repository interface {
	GetClub(ctx context.Context) (*Club, error)
	ListFilters(ctx context.Context, clubID string) ([]Filter, error)
	ListPosts(ctx context.Context, clubID, category string) ([]Post, error)
	IsMember(ctx context.Context, clubID, userID string) (bool, error)
	AddMember(ctx context.Context, clubID, userID string) error
}

// Service 车友会域。
type Service struct {
	repo Repository
}

func NewService(repo Repository) *Service {
	return &Service{repo: repo}
}

// Overview 会所信息 + 分类 + 帖子；joined 由当前会话决定。
func (s *Service) Overview(ctx context.Context, userID string) (*Overview, error) {
	info, err := s.repo.GetClub(ctx)
	if err != nil {
		return nil, err
	}
	filters, err := s.repo.ListFilters(ctx, info.ID)
	if err != nil {
		return nil, err
	}
	posts, err := s.repo.ListPosts(ctx, info.ID, "")
	if err != nil {
		return nil, err
	}
	joined, err := s.repo.IsMember(ctx, info.ID, userID)
	if err != nil {
		return nil, err
	}
	if filters == nil {
		filters = []Filter{}
	}
	if posts == nil {
		posts = []Post{}
	}
	info.Joined = joined
	return &Overview{Club: info, Filters: filters, Posts: posts}, nil
}

// Posts GET /api/v1/home/club/posts?filter=；filter 为空或 latest 返回全部。
func (s *Service) Posts(ctx context.Context, filter string) ([]Post, error) {
	info, err := s.repo.GetClub(ctx)
	if err != nil {
		return nil, err
	}
	category := filter
	if category == "latest" {
		category = ""
	}
	posts, err := s.repo.ListPosts(ctx, info.ID, category)
	if err != nil {
		return nil, err
	}
	if posts == nil {
		posts = []Post{}
	}
	return posts, nil
}

// Join POST /api/v1/home/club/join。
func (s *Service) Join(ctx context.Context, userID string) error {
	info, err := s.repo.GetClub(ctx)
	if err != nil {
		return err
	}
	return s.repo.AddMember(ctx, info.ID, userID)
}
