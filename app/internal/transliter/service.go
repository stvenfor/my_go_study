// service.go 跟读 Feed 域 —— 轮播 / 分类 / 功能区 / 最近 / 达人 / 精选 / 专辑 / 猜你喜欢。
package transliter

import "context"

// Banner 顶部轮播。
type Banner struct {
	ID       string `json:"id" gorm:"column:banner_id;primaryKey"`
	Title    string `json:"title" gorm:"column:title"`
	ImageKey string `json:"image_key" gorm:"column:image_key"`
	ImageURL string `json:"image_url" gorm:"column:image_url"`
	Tag      string `json:"tag" gorm:"column:tag"`
	Sort     int    `json:"-" gorm:"column:sort"`
}

func (Banner) TableName() string { return "wys_transliter_banners" }

// Category 分类 tab。
type Category struct {
	ID     string `json:"id" gorm:"column:category_id;primaryKey"`
	Label  string `json:"label" gorm:"column:label"`
	Accent string `json:"accent" gorm:"column:accent"`
	Sort   int    `json:"-" gorm:"column:sort"`
}

func (Category) TableName() string { return "wys_transliter_categories" }

// Feature 功能区。
type Feature struct {
	ID      string `json:"id" gorm:"column:feature_id;primaryKey"`
	Label   string `json:"label" gorm:"column:label"`
	IconKey string `json:"icon_key" gorm:"column:icon_key"`
	Action  string `json:"action" gorm:"column:action"`
	Sort    int    `json:"-" gorm:"column:sort"`
}

func (Feature) TableName() string { return "wys_transliter_features" }

// RecentItem 最近在学。
type RecentItem struct {
	ID       string `json:"id" gorm:"column:item_id;primaryKey"`
	Title    string `json:"title" gorm:"column:title"`
	Duration string `json:"duration" gorm:"column:duration"`
	CoverKey string `json:"cover_key" gorm:"column:cover_key"`
	CoverURL string `json:"cover_url" gorm:"column:cover_url"`
	Sort     int    `json:"-" gorm:"column:sort"`
}

func (RecentItem) TableName() string { return "wys_transliter_recent" }

// Expert 达人卡片。
type Expert struct {
	ID       string `json:"id" gorm:"column:expert_id;primaryKey"`
	Title    string `json:"title" gorm:"column:title"`
	UserName string `json:"user_name" gorm:"column:user_name"`
	Subtitle string `json:"subtitle" gorm:"column:subtitle"`
	Duration string `json:"duration" gorm:"column:duration"`
	CoverKey string `json:"cover_key" gorm:"column:cover_key"`
	CoverURL string `json:"cover_url" gorm:"column:cover_url"`
	Sort     int    `json:"-" gorm:"column:sort"`
}

func (Expert) TableName() string { return "wys_transliter_experts" }

// EditorPick 小编精选。
type EditorPick struct {
	ID       string `json:"id" gorm:"column:item_id;primaryKey"`
	Title    string `json:"title" gorm:"column:title"`
	Subtitle string `json:"subtitle" gorm:"column:subtitle"`
	CoverKey string `json:"cover_key" gorm:"column:cover_key"`
	CoverURL string `json:"cover_url" gorm:"column:cover_url"`
	Sort     int    `json:"-" gorm:"column:sort"`
}

func (EditorPick) TableName() string { return "wys_transliter_editor_picks" }

// Album 专属为你专辑。
type Album struct {
	ID       string `json:"id" gorm:"column:album_id;primaryKey"`
	Title    string `json:"title" gorm:"column:title"`
	Episodes string `json:"episodes" gorm:"column:episodes"`
	CoverKey string `json:"cover_key" gorm:"column:cover_key"`
	CoverURL string `json:"cover_url" gorm:"column:cover_url"`
	Sort     int    `json:"-" gorm:"column:sort"`
}

func (Album) TableName() string { return "wys_transliter_albums" }

// Guess 猜你喜欢。
type Guess struct {
	ID       string `json:"id" gorm:"column:item_id;primaryKey"`
	Title    string `json:"title" gorm:"column:title"`
	Meta     string `json:"meta" gorm:"column:meta"`
	CoverKey string `json:"cover_key" gorm:"column:cover_key"`
	CoverURL string `json:"cover_url" gorm:"column:cover_url"`
	Sort     int    `json:"-" gorm:"column:sort"`
}

func (Guess) TableName() string { return "wys_transliter_guesses" }

// Feed 跟读首页聚合。
type Feed struct {
	Banners     []Banner     `json:"banners"`
	Categories  []Category   `json:"categories"`
	Features    []Feature    `json:"features"`
	Recent      []RecentItem `json:"recent"`
	Experts     []Expert     `json:"experts"`
	EditorPicks []EditorPick `json:"editor_picks"`
	Albums      []Album      `json:"albums"`
	Guesses     []Guess      `json:"guesses"`
}

// Repository 跟读 Feed 仓储。
type Repository interface {
	ListBanners(ctx context.Context) ([]Banner, error)
	ListCategories(ctx context.Context) ([]Category, error)
	ListFeatures(ctx context.Context) ([]Feature, error)
	ListRecent(ctx context.Context) ([]RecentItem, error)
	ListExperts(ctx context.Context) ([]Expert, error)
	ListEditorPicks(ctx context.Context) ([]EditorPick, error)
	ListAlbums(ctx context.Context) ([]Album, error)
	ListGuesses(ctx context.Context) ([]Guess, error)
}

// Service 跟读 Feed 域。
type Service struct {
	repo Repository
}

func NewService(repo Repository) *Service {
	return &Service{repo: repo}
}

// Feed GET /api/v1/home/transliter-feed。
func (s *Service) Feed(ctx context.Context) (*Feed, error) {
	banners, err := s.repo.ListBanners(ctx)
	if err != nil {
		return nil, err
	}
	categories, err := s.repo.ListCategories(ctx)
	if err != nil {
		return nil, err
	}
	features, err := s.repo.ListFeatures(ctx)
	if err != nil {
		return nil, err
	}
	recent, err := s.repo.ListRecent(ctx)
	if err != nil {
		return nil, err
	}
	experts, err := s.repo.ListExperts(ctx)
	if err != nil {
		return nil, err
	}
	picks, err := s.repo.ListEditorPicks(ctx)
	if err != nil {
		return nil, err
	}
	albums, err := s.repo.ListAlbums(ctx)
	if err != nil {
		return nil, err
	}
	guesses, err := s.repo.ListGuesses(ctx)
	if err != nil {
		return nil, err
	}
	return &Feed{
		Banners:     emptyIfNil(banners),
		Categories:  emptyIfNil(categories),
		Features:    emptyIfNil(features),
		Recent:      emptyIfNil(recent),
		Experts:     emptyIfNil(experts),
		EditorPicks: emptyIfNil(picks),
		Albums:      emptyIfNil(albums),
		Guesses:     emptyIfNil(guesses),
	}, nil
}

func emptyIfNil[T any](rows []T) []T {
	if rows == nil {
		return []T{}
	}
	return rows
}
