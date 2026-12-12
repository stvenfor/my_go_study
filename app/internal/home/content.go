// content.go 首页本地静态内容后端化：全部服务 / 收藏 / 搜索页 / 热榜 / 学习报告 / 投资策略。
package home

import (
	"context"
	"errors"
)

// ErrFavoriteInvalid 收藏参数不合法（service_id 为空）。
var ErrFavoriteInvalid = errors.New("service_id 无效")

// HomeCatalogItem 全部服务宫格项：icon 为客户端图标 key（历史资产文件名）。
type HomeCatalogItem struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Icon  string `json:"icon"`
	Badge string `json:"badge,omitempty"`
}

// HomeCatalogSection 服务分组；title 直接取 DB 的 section 文案。
type HomeCatalogSection struct {
	Title string            `json:"title"`
	Items []HomeCatalogItem `json:"items"`
}

// HomeCatalog GET /api/v1/home/catalog 的 data。
type HomeCatalog struct {
	Sections    []HomeCatalogSection `json:"sections"`
	FavoriteIDs []string             `json:"favorite_ids"`
}

// HomeFavoriteResult 收藏增删后的最新 id 列表。
type HomeFavoriteResult struct {
	FavoriteIDs []string `json:"favorite_ids"`
}

// HomeRankItem 榜单行；meta 承载热度/名次等展示文案，原样透传。
type HomeRankItem struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
	Meta     string `json:"meta"`
	Badge    string `json:"badge,omitempty"`
}

// HomeSearchMeta 搜索页静态文案 + 各热榜 tab 的默认分类榜单。
type HomeSearchMeta struct {
	History    []string                  `json:"history"`
	Discovery  []string                  `json:"discovery"`
	FilterTags []string                  `json:"filter_tags"`
	RankTabs   []string                  `json:"rank_tabs"`
	RankItems  map[string][]HomeRankItem `json:"rank_items"`
}

// HomeHotRank 热榜详情页：侧栏分类 + 年龄筛选 + 当前分类榜单。
type HomeHotRank struct {
	Categories []string       `json:"categories"`
	AgeFilters []string       `json:"age_filters"`
	Items      []HomeRankItem `json:"items"`
}

// HomeReportHighlight 今日高光行。
type HomeReportHighlight struct {
	Title       string `json:"title"`
	Value       string `json:"value"`
	Description string `json:"description"`
}

// HomeReportRecord 今日学习记录行。
type HomeReportRecord struct {
	Title       string `json:"title"`
	Value       string `json:"value"`
	Description string `json:"description"`
}

// HomeLearningReport 学习报告聚合。
type HomeLearningReport struct {
	Highlights []HomeReportHighlight `json:"highlights"`
	Records    []HomeReportRecord    `json:"records"`
}

// HomeStrategyAsset 大类资产；weight 为区间收益文案（如 +19.22%）。
type HomeStrategyAsset struct {
	Name   string `json:"name"`
	Code   string `json:"code"`
	Weight string `json:"weight"`
}

// HomeStrategy 投资策略页。
type HomeStrategy struct {
	Tabs    []string            `json:"tabs"`
	Periods []string            `json:"periods"`
	Assets  []HomeStrategyAsset `json:"assets"`
}

// HomeCatalogRow 全部服务原始行（含 section，仅服务端分组用）。
type HomeCatalogRow struct {
	ServiceID string
	Section   string
	Label     string
	Icon      string
	Badge     string
}

// HomeReportRow 学习报告原始行。
type HomeReportRow struct {
	Title       string
	Value       string
	Description string
}

// ContentRepository 首页静态内容表读取。
//
// 单独拆接口而不是扩 Repository：待办测试替身不必实现这些查询，
// Service 用类型断言判断是否可用（与 DashboardRepository 一致）。
type ContentRepository interface {
	// ListCatalogItems 全部服务宫格（section 直接是中文分组标题）。
	ListCatalogItems(ctx context.Context) ([]HomeCatalogRow, error)
	// ListFavoriteIDs 该用户收藏的 service_id，按加入时间升序。
	ListFavoriteIDs(ctx context.Context, userID string) ([]string, error)
	// AddFavorite 幂等新增收藏。
	AddFavorite(ctx context.Context, userID, serviceID string) error
	// RemoveFavorite 幂等删除收藏。
	RemoveFavorite(ctx context.Context, userID, serviceID string) error
	// ListSearchTerms 按 kind 取搜索页文案。
	ListSearchTerms(ctx context.Context, kind string) ([]string, error)
	// ListRankTabs 搜索页热榜 tab（排除热榜详情的 hot tab）。
	ListRankTabs(ctx context.Context) ([]string, error)
	// ListRankItems tab + category 的榜单行。
	ListRankItems(ctx context.Context, tab, category string) ([]HomeRankItem, error)
	// ListRankCategories tab 下的分类去重（热榜详情侧栏）。
	ListRankCategories(ctx context.Context, tab string) ([]string, error)
	// ListReports 按 kind（highlight / record）取报告行。
	ListReports(ctx context.Context, kind string) ([]HomeReportRow, error)
	// ListStrategyTabs 策略子 tab 文案。
	ListStrategyTabs(ctx context.Context) ([]string, error)
	// ListStrategyPeriods 周期 tab（assets.period 去重）。
	ListStrategyPeriods(ctx context.Context) ([]string, error)
	// ListStrategyAssets 大类资产九宫格。
	ListStrategyAssets(ctx context.Context) ([]HomeStrategyAsset, error)
}

// HotRankDefaultTab 热榜详情在 rank_items 里的 tab 值。
const HotRankDefaultTab = "hot"

// Catalog GET /api/v1/home/catalog 全部服务 + 当前用户收藏。
func (u *Service) Catalog(ctx context.Context, actorID string) (*HomeCatalog, error) {
	out := &HomeCatalog{Sections: []HomeCatalogSection{}, FavoriteIDs: []string{}}
	repo, ok := u.repo.(ContentRepository)
	if !ok {
		return out, nil
	}
	rows, err := repo.ListCatalogItems(ctx)
	if err != nil {
		return nil, err
	}
	// 按 sort 顺序分组；recommend 只作为服务推荐池，不进全部服务分组。
	index := map[string]int{}
	for _, row := range rows {
		if row.Section == "recommend" {
			continue
		}
		i, ok := index[row.Section]
		if !ok {
			i = len(out.Sections)
			index[row.Section] = i
			out.Sections = append(out.Sections, HomeCatalogSection{Title: row.Section, Items: []HomeCatalogItem{}})
		}
		out.Sections[i].Items = append(out.Sections[i].Items, HomeCatalogItem{
			ID:    row.ServiceID,
			Label: row.Label,
			Icon:  row.Icon,
			Badge: row.Badge,
		})
	}
	favs, err := repo.ListFavoriteIDs(ctx, actorID)
	if err != nil {
		return nil, err
	}
	if favs != nil {
		out.FavoriteIDs = favs
	}
	return out, nil
}

// AddFavorite POST /api/v1/home/favorites 新增收藏，返回最新列表。
func (u *Service) AddFavorite(ctx context.Context, actorID, serviceID string) (*HomeFavoriteResult, error) {
	repo, ok := u.repo.(ContentRepository)
	if !ok || actorID == "" || serviceID == "" {
		return nil, ErrFavoriteInvalid
	}
	if err := repo.AddFavorite(ctx, actorID, serviceID); err != nil {
		return nil, err
	}
	ids, err := repo.ListFavoriteIDs(ctx, actorID)
	if err != nil {
		return nil, err
	}
	return &HomeFavoriteResult{FavoriteIDs: ids}, nil
}

// RemoveFavorite DELETE /api/v1/home/favorites/:serviceId 删除收藏，返回最新列表。
func (u *Service) RemoveFavorite(ctx context.Context, actorID, serviceID string) (*HomeFavoriteResult, error) {
	repo, ok := u.repo.(ContentRepository)
	if !ok || actorID == "" || serviceID == "" {
		return nil, ErrFavoriteInvalid
	}
	if err := repo.RemoveFavorite(ctx, actorID, serviceID); err != nil {
		return nil, err
	}
	ids, err := repo.ListFavoriteIDs(ctx, actorID)
	if err != nil {
		return nil, err
	}
	return &HomeFavoriteResult{FavoriteIDs: ids}, nil
}

// SearchMeta GET /api/v1/home/search/meta 搜索页文案与热榜 tab 默认榜单。
func (u *Service) SearchMeta(ctx context.Context) (*HomeSearchMeta, error) {
	repo, ok := u.repo.(ContentRepository)
	out := &HomeSearchMeta{
		History:    []string{},
		Discovery:  []string{},
		FilterTags: []string{},
		RankTabs:   []string{},
		RankItems:  map[string][]HomeRankItem{},
	}
	if !ok {
		return out, nil
	}
	for _, spec := range []struct {
		kind string
		dst  *[]string
	}{
		{"history", &out.History},
		{"discovery", &out.Discovery},
		{"filter_tag", &out.FilterTags},
	} {
		terms, err := repo.ListSearchTerms(ctx, spec.kind)
		if err != nil {
			return nil, err
		}
		if terms != nil {
			*spec.dst = terms
		}
	}
	tabs, err := repo.ListRankTabs(ctx)
	if err != nil {
		return nil, err
	}
	if tabs != nil {
		out.RankTabs = tabs
	}
	for _, tab := range out.RankTabs {
		items, err := repo.ListRankItems(ctx, tab, "default")
		if err != nil {
			return nil, err
		}
		if items == nil {
			items = []HomeRankItem{}
		}
		out.RankItems[tab] = items
	}
	return out, nil
}

// HotRank GET /api/v1/home/hot-rank 热榜详情页。
//
// tab 为空默认 hot；category 为空默认该 tab 的第一个分类。
func (u *Service) HotRank(ctx context.Context, tab, category string) (*HomeHotRank, error) {
	repo, ok := u.repo.(ContentRepository)
	out := &HomeHotRank{Categories: []string{}, AgeFilters: []string{}, Items: []HomeRankItem{}}
	if !ok {
		return out, nil
	}
	if tab == "" {
		tab = HotRankDefaultTab
	}
	categories, err := repo.ListRankCategories(ctx, tab)
	if err != nil {
		return nil, err
	}
	if categories != nil {
		out.Categories = categories
	}
	if category == "" && len(out.Categories) > 0 {
		category = out.Categories[0]
	}
	ages, err := repo.ListSearchTerms(ctx, "age_filter")
	if err != nil {
		return nil, err
	}
	if ages != nil {
		out.AgeFilters = ages
	}
	items, err := repo.ListRankItems(ctx, tab, category)
	if err != nil {
		return nil, err
	}
	if items != nil {
		out.Items = items
	}
	return out, nil
}

// LearningReport GET /api/v1/home/learning-report 学习报告页。
func (u *Service) LearningReport(ctx context.Context) (*HomeLearningReport, error) {
	repo, ok := u.repo.(ContentRepository)
	out := &HomeLearningReport{Highlights: []HomeReportHighlight{}, Records: []HomeReportRecord{}}
	if !ok {
		return out, nil
	}
	highlights, err := repo.ListReports(ctx, "highlight")
	if err != nil {
		return nil, err
	}
	for _, row := range highlights {
		out.Highlights = append(out.Highlights, HomeReportHighlight{
			Title:       row.Title,
			Value:       row.Value,
			Description: row.Description,
		})
	}
	records, err := repo.ListReports(ctx, "record")
	if err != nil {
		return nil, err
	}
	for _, row := range records {
		out.Records = append(out.Records, HomeReportRecord{
			Title:       row.Title,
			Value:       row.Value,
			Description: row.Description,
		})
	}
	return out, nil
}

// Strategy GET /api/v1/home/strategy 投资策略页。
func (u *Service) Strategy(ctx context.Context) (*HomeStrategy, error) {
	repo, ok := u.repo.(ContentRepository)
	out := &HomeStrategy{Tabs: []string{}, Periods: []string{}, Assets: []HomeStrategyAsset{}}
	if !ok {
		return out, nil
	}
	tabs, err := repo.ListStrategyTabs(ctx)
	if err != nil {
		return nil, err
	}
	if tabs != nil {
		out.Tabs = tabs
	}
	periods, err := repo.ListStrategyPeriods(ctx)
	if err != nil {
		return nil, err
	}
	if periods != nil {
		out.Periods = periods
	}
	assets, err := repo.ListStrategyAssets(ctx)
	if err != nil {
		return nil, err
	}
	if assets != nil {
		out.Assets = assets
	}
	return out, nil
}
