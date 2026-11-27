// dashboard.go 首页聚合看板：服务端宫格配置 + 门店/统计/联系人/资讯。
package home

import (
	"context"

	"model/entity"
)

// HomeDashboard 首页看板聚合结果（snake_case，直接作为 response.Success 的 data）。
type HomeDashboard struct {
	StoreName string                 `json:"store_name"`
	Stats     HomeDashboardStats     `json:"stats"`
	Metrics   HomeDashboardMetrics   `json:"metrics"`
	Features  []HomeDashboardItem    `json:"features"`
	Services  []HomeDashboardItem    `json:"services"`
	Contacts  []HomeDashboardContact `json:"contacts"`
	News      []HomeDashboardNews    `json:"news"`
}

// HomeDashboardMetrics 公司数据三档；无行时各档四项为 0。
type HomeDashboardMetrics struct {
	Today     HomeDashboardMetric `json:"today"`
	Yesterday HomeDashboardMetric `json:"yesterday"`
	Month     HomeDashboardMetric `json:"month"`
}

// HomeDashboardMetric 单档四项指标；deal_amount 单位为元。
type HomeDashboardMetric struct {
	Customers  int     `json:"customers"`
	NewOrders  int     `json:"new_orders"`
	DealAmount float64 `json:"deal_amount"`
	TestDrives int     `json:"test_drives"`
}

// HomeDashboardStats 门店统计数字；无统计行时全 0。
type HomeDashboardStats struct {
	DaysJoined     int `json:"days_joined"`
	EmployeeCount  int `json:"employee_count"`
	StoreDays      int `json:"store_days"`
	TotalCustomers int `json:"total_customers"`
}

// HomeDashboardItem 宫格项：icon 为客户端图标 key，badge 沿用原角标文案。
type HomeDashboardItem struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Icon  string `json:"icon"`
	Badge string `json:"badge,omitempty"`
}

// HomeDashboardContact 门店客户行。
type HomeDashboardContact struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Subtitle string `json:"subtitle"`
}

// HomeDashboardNews 资讯行。
type HomeDashboardNews struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Summary     string `json:"summary"`
	PublishedAt string `json:"published_at"`
}

// DashboardRepository 首页看板需要读取的真实表。
//
// 单独拆接口而不是扩 Repository：首页待办的测试替身不必实现这些查询，
// Service 用类型断言判断是否可用。
type DashboardRepository interface {
	// StoreNameByID users.current_store_id → wys_store.name
	StoreNameByID(ctx context.Context, storeID int) (string, error)
	// StoreNameFromStats 回退：wys_user_store_stats 里该用户任一非空 store_name
	StoreNameFromStats(ctx context.Context, userID string) (string, error)
	// UserStoreStats 该用户在该店的统计行；无行返回 nil
	UserStoreStats(ctx context.Context, userID string, storeID int) (*entity.WysUserStoreStats, error)
	// HomeMetrics wys_home_metrics 今日/昨日/本月；无行返回零值
	HomeMetrics(ctx context.Context, userID string, storeID int) (HomeDashboardMetrics, error)
	// ListRecentCustomers wys_store_customer 最近 N 条
	ListRecentCustomers(ctx context.Context, storeID, limit int) ([]HomeDashboardContact, error)
	// ListRecentArticles wys_articles 已发布最近 N 条；表不存在返回空
	ListRecentArticles(ctx context.Context, limit int) ([]HomeDashboardNews, error)
}

// HomeDashboardFeatureItems 功能宫格（服务端常量，迁移自 KMP HomeMockData）。
func HomeDashboardFeatureItems() []HomeDashboardItem {
	return []HomeDashboardItem{
		{Key: "h5", Label: "H5 调试", Icon: "h5"},
		{Key: "life", Label: "生活服务", Icon: "life"},
		{Key: "used_car", Label: "二手车", Icon: "used_car"},
		{Key: "new_car_deal", Label: "新车成交", Icon: "new_car_deal"},
		{Key: "new_car_follow", Label: "新车跟进", Icon: "new_car_follow"},
		{Key: "ai_stone", Label: "AI小石头", Icon: "ai_stone"},
		{Key: "club", Label: "Club", Icon: "club"},
		{Key: "live", Label: "直播带货", Icon: "live"},
		{Key: "more", Label: "更多", Icon: "more"},
	}
}

// HomeDashboardServiceItems 服务宫格（服务端常量，保留原顺序、文案与角标）。
func HomeDashboardServiceItems() []HomeDashboardItem {
	return []HomeDashboardItem{
		{Key: "moments", Label: "朋友圈", Icon: "moments", Badge: "热门"},
		{Key: "channels", Label: "视频号", Icon: "channels"},
		{Key: "live", Label: "直播", Icon: "live", Badge: "新品"},
		{Key: "material", Label: "素材库", Icon: "material"},
		{Key: "scripts", Label: "话术库", Icon: "scripts"},
		{Key: "training", Label: "培训", Icon: "training"},
		{Key: "competitor", Label: "竞品分析", Icon: "competitor"},
		{Key: "more", Label: "更多", Icon: "more"},
	}
}

// Dashboard GET /api/v1/home/dashboard 聚合首页看板。
//
// 身份只取会话 actorID；宫格是服务端配置，contact/news 查真实表，查不到给空数组。
func (u *Service) Dashboard(ctx context.Context, actorID string) (*HomeDashboard, error) {
	out := &HomeDashboard{
		Features: HomeDashboardFeatureItems(),
		Services: HomeDashboardServiceItems(),
		Contacts: []HomeDashboardContact{},
		News:     []HomeDashboardNews{},
	}
	repo, ok := u.repo.(DashboardRepository)
	if !ok {
		// 非 Postgres 实现（测试替身）：只回服务端宫格，列表为空。
		return out, nil
	}

	storeID, err := u.currentStore(ctx, actorID)
	if err != nil {
		return nil, err
	}
	if storeID > 0 {
		name, err := repo.StoreNameByID(ctx, storeID)
		if err != nil {
			return nil, err
		}
		out.StoreName = name

		stats, err := repo.UserStoreStats(ctx, actorID, storeID)
		if err != nil {
			return nil, err
		}
		if stats != nil {
			out.Stats = HomeDashboardStats{
				DaysJoined:     stats.DaysJoined,
				EmployeeCount:  stats.EmployeeCount,
				StoreDays:      stats.StoreDays,
				TotalCustomers: stats.TotalCustomers,
			}
		}

		metrics, err := repo.HomeMetrics(ctx, actorID, storeID)
		if err != nil {
			return nil, err
		}
		out.Metrics = metrics

		contacts, err := repo.ListRecentCustomers(ctx, storeID, 5)
		if err != nil {
			return nil, err
		}
		if contacts != nil {
			out.Contacts = contacts
		}
	}

	if out.StoreName == "" {
		name, err := repo.StoreNameFromStats(ctx, actorID)
		if err != nil {
			return nil, err
		}
		out.StoreName = name
	}

	news, err := repo.ListRecentArticles(ctx, 3)
	if err != nil {
		return nil, err
	}
	if news != nil {
		out.News = news
	}
	return out, nil
}
