// repo_dashboard.go 首页聚合看板的真实表读取（门店名 / 统计 / 客户 / 资讯）。
package home

import (
	"context"
	"errors"
	"strconv"
	"time"

	"gorm.io/gorm"
	"model/entity"
)

// StoreNameByID 按门店 ID 取 wys_store.name；不存在返回空串。
func (r *PostgresRepository) StoreNameByID(ctx context.Context, storeID int) (string, error) {
	var names []string
	err := r.db.WithContext(ctx).
		Table("wys_store").
		Select("name").
		Where("store_id = ?", storeID).
		Limit(1).
		Scan(&names).Error
	if err != nil {
		return "", err
	}
	if len(names) == 0 {
		return "", nil
	}
	return names[0], nil
}

// StoreNameFromStats 回退：该用户任一条 stats 里的门店名。
func (r *PostgresRepository) StoreNameFromStats(ctx context.Context, userID string) (string, error) {
	var names []string
	err := r.db.WithContext(ctx).
		Table(entity.WysUserStoreStatsTable).
		Select("store_name").
		Where("user_id = ? AND store_name <> ''", userID).
		Order("updated_at DESC, store_id ASC").
		Limit(1).
		Scan(&names).Error
	if err != nil {
		return "", err
	}
	if len(names) == 0 {
		return "", nil
	}
	return names[0], nil
}

// UserStoreStats 该用户在该店的统计行；无行返回 nil。
func (r *PostgresRepository) UserStoreStats(ctx context.Context, userID string, storeID int) (*entity.WysUserStoreStats, error) {
	var row entity.WysUserStoreStats
	err := r.db.WithContext(ctx).
		Where("user_id = ? AND store_id = ?", userID, storeID).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// ListRecentCustomers 该门店最近 N 条客户。
func (r *PostgresRepository) ListRecentCustomers(ctx context.Context, storeID, limit int) ([]HomeDashboardContact, error) {
	var rows []struct {
		CustomerID  int64  `gorm:"column:customer_id"`
		DisplayName string `gorm:"column:display_name"`
		Phone       string `gorm:"column:phone"`
	}
	err := r.db.WithContext(ctx).
		Table("wys_store_customer").
		Select("customer_id, display_name, phone").
		Where("store_id = ?", storeID).
		Order("created_at DESC, customer_id DESC").
		Limit(limit).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]HomeDashboardContact, 0, len(rows))
	for _, row := range rows {
		out = append(out, HomeDashboardContact{
			ID:       strconv.FormatInt(row.CustomerID, 10),
			Name:     row.DisplayName,
			Subtitle: row.Phone,
		})
	}
	return out, nil
}

// HomeMetrics wys_home_metrics 今日/昨日/本月三档；无行返回零值。
func (r *PostgresRepository) HomeMetrics(ctx context.Context, userID string, storeID int) (HomeDashboardMetrics, error) {
	var out HomeDashboardMetrics
	var rows []struct {
		Period     string  `gorm:"column:period"`
		Customers  int     `gorm:"column:customers"`
		NewOrders  int     `gorm:"column:new_orders"`
		DealAmount float64 `gorm:"column:deal_amount"`
		TestDrives int     `gorm:"column:test_drives"`
	}
	err := r.db.WithContext(ctx).
		Table("wys_home_metrics").
		Select("period, customers, new_orders, deal_amount, test_drives").
		Where("user_id = ? AND store_id = ?", userID, storeID).
		Scan(&rows).Error
	if err != nil {
		return out, err
	}
	for _, row := range rows {
		m := HomeDashboardMetric{
			Customers:  row.Customers,
			NewOrders:  row.NewOrders,
			DealAmount: row.DealAmount,
			TestDrives: row.TestDrives,
		}
		switch row.Period {
		case "today":
			out.Today = m
		case "yesterday":
			out.Yesterday = m
		case "month":
			out.Month = m
		}
	}
	return out, nil
}

// ListRecentArticles 已发布资讯最近 N 条；wys_articles 不存在时返回空数组。
func (r *PostgresRepository) ListRecentArticles(ctx context.Context, limit int) ([]HomeDashboardNews, error) {
	var exists bool
	if err := r.db.WithContext(ctx).Raw(
		`SELECT EXISTS (
			SELECT 1 FROM information_schema.tables
			WHERE table_schema = 'public' AND table_name = 'wys_articles'
		)`,
	).Scan(&exists).Error; err != nil {
		return nil, err
	}
	if !exists {
		return []HomeDashboardNews{}, nil
	}

	var rows []struct {
		ID          string     `gorm:"column:id"`
		Title       string     `gorm:"column:title"`
		Summary     string     `gorm:"column:summary"`
		PublishedAt *time.Time `gorm:"column:published_at"`
	}
	err := r.db.WithContext(ctx).
		Table("wys_articles").
		Select("id::text AS id, title, COALESCE(summary, '') AS summary, published_at").
		// 兼容 20261120120000 的 smallint 旧形状（1 = 已发布）；本迁移建的 text 形状用 published。
		Where("status::text IN ? AND deleted_at IS NULL", []string{"published", "1"}).
		Order("published_at DESC NULLS LAST, id DESC").
		Limit(limit).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]HomeDashboardNews, 0, len(rows))
	for _, row := range rows {
		published := ""
		if row.PublishedAt != nil {
			published = row.PublishedAt.Format(time.RFC3339)
		}
		out = append(out, HomeDashboardNews{
			ID:          row.ID,
			Title:       row.Title,
			Summary:     row.Summary,
			PublishedAt: published,
		})
	}
	return out, nil
}
