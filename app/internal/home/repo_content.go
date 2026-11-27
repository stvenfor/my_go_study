// repo_content.go 首页静态内容表（全部服务 / 收藏 / 搜索 / 榜单 / 报告 / 策略）读取。
package home

import (
	"context"
)

// ListCatalogItems 全部服务宫格；sort 升序保证分组内顺序，分组顺序取首次出现顺序。
func (r *PostgresRepository) ListCatalogItems(ctx context.Context) ([]HomeCatalogRow, error) {
	var rows []struct {
		ServiceID string `gorm:"column:service_id"`
		Section   string `gorm:"column:section"`
		Label     string `gorm:"column:label"`
		Icon      string `gorm:"column:icon"`
		Badge     string `gorm:"column:badge"`
	}
	err := r.db.WithContext(ctx).
		Table("wys_home_catalog_items").
		Select("service_id, section, label, icon, badge").
		Order("sort ASC, service_id ASC").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]HomeCatalogRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, HomeCatalogRow{
			ServiceID: row.ServiceID,
			Section:   row.Section,
			Label:     row.Label,
			Icon:      row.Icon,
			Badge:     row.Badge,
		})
	}
	return out, nil
}

// ListFavoriteIDs 该用户收藏的 service_id，按加入时间升序。
func (r *PostgresRepository) ListFavoriteIDs(ctx context.Context, userID string) ([]string, error) {
	ids := make([]string, 0, 8)
	err := r.db.WithContext(ctx).
		Table("wys_home_favorites").
		Where("user_id = ?", userID).
		Order("created_at ASC, service_id ASC").
		Pluck("service_id", &ids).Error
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// AddFavorite 幂等新增收藏。
func (r *PostgresRepository) AddFavorite(ctx context.Context, userID, serviceID string) error {
	return r.db.WithContext(ctx).Exec(`
		INSERT INTO wys_home_favorites (user_id, service_id)
		VALUES (?, ?)
		ON CONFLICT (user_id, service_id) DO NOTHING
	`, userID, serviceID).Error
}

// RemoveFavorite 幂等删除收藏。
func (r *PostgresRepository) RemoveFavorite(ctx context.Context, userID, serviceID string) error {
	return r.db.WithContext(ctx).
		Exec(`DELETE FROM wys_home_favorites WHERE user_id = ? AND service_id = ?`, userID, serviceID).Error
}

// ListSearchTerms 按 kind 取文案，sort 升序。
func (r *PostgresRepository) ListSearchTerms(ctx context.Context, kind string) ([]string, error) {
	terms := make([]string, 0, 8)
	err := r.db.WithContext(ctx).
		Table("wys_home_search_terms").
		Where("kind = ?", kind).
		Order("sort ASC, id ASC").
		Pluck("text", &terms).Error
	if err != nil {
		return nil, err
	}
	return terms, nil
}

// ListRankTabs 搜索页热榜 tab（排除 hot 详情 tab），按各组最小 sort 排序。
func (r *PostgresRepository) ListRankTabs(ctx context.Context) ([]string, error) {
	tabs := make([]string, 0, 4)
	err := r.db.WithContext(ctx).
		Table("wys_home_rank_items").
		Select("tab").
		Where("tab <> ?", HotRankDefaultTab).
		Group("tab").
		Order("MIN(sort) ASC, tab ASC").
		Pluck("tab", &tabs).Error
	if err != nil {
		return nil, err
	}
	return tabs, nil
}

// ListRankItems tab + category 的榜单行，sort 升序。
func (r *PostgresRepository) ListRankItems(ctx context.Context, tab, category string) ([]HomeRankItem, error) {
	var rows []struct {
		ID       int64  `gorm:"column:id"`
		Title    string `gorm:"column:title"`
		Subtitle string `gorm:"column:subtitle"`
		Meta     string `gorm:"column:meta"`
		Badge    string `gorm:"column:badge"`
	}
	err := r.db.WithContext(ctx).
		Table("wys_home_rank_items").
		Select("id, title, subtitle, meta, badge").
		Where("tab = ? AND category = ?", tab, category).
		Order("sort ASC, id ASC").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]HomeRankItem, 0, len(rows))
	for _, row := range rows {
		out = append(out, HomeRankItem{
			ID:       row.ID,
			Title:    row.Title,
			Subtitle: row.Subtitle,
			Meta:     row.Meta,
			Badge:    row.Badge,
		})
	}
	return out, nil
}

// ListRankCategories tab 下的分类去重（热榜详情侧栏），按最小 sort 排序。
func (r *PostgresRepository) ListRankCategories(ctx context.Context, tab string) ([]string, error) {
	categories := make([]string, 0, 6)
	err := r.db.WithContext(ctx).
		Table("wys_home_rank_items").
		Select("category").
		Where("tab = ?", tab).
		Group("category").
		Order("MIN(sort) ASC, category ASC").
		Pluck("category", &categories).Error
	if err != nil {
		return nil, err
	}
	return categories, nil
}

// ListReports 按 kind 取报告行，sort 升序。
func (r *PostgresRepository) ListReports(ctx context.Context, kind string) ([]HomeReportRow, error) {
	var rows []struct {
		Title       string `gorm:"column:title"`
		Value       string `gorm:"column:value"`
		Description string `gorm:"column:description"`
	}
	err := r.db.WithContext(ctx).
		Table("wys_home_reports").
		Select("title, value, description").
		Where("kind = ?", kind).
		Order("sort ASC, id ASC").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]HomeReportRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, HomeReportRow{
			Title:       row.Title,
			Value:       row.Value,
			Description: row.Description,
		})
	}
	return out, nil
}

// ListStrategyTabs 策略子 tab 文案。
func (r *PostgresRepository) ListStrategyTabs(ctx context.Context) ([]string, error) {
	tabs := make([]string, 0, 3)
	err := r.db.WithContext(ctx).
		Table("wys_home_strategy_tabs").
		Order("sort ASC, tab ASC").
		Pluck("tab", &tabs).Error
	if err != nil {
		return nil, err
	}
	return tabs, nil
}

// ListStrategyPeriods 周期 tab：assets.period 去重，按最小 sort 排序。
func (r *PostgresRepository) ListStrategyPeriods(ctx context.Context) ([]string, error) {
	periods := make([]string, 0, 5)
	err := r.db.WithContext(ctx).
		Table("wys_home_strategy_assets").
		Select("period").
		Where("period <> ''").
		Group("period").
		Order("MIN(sort) ASC, period ASC").
		Pluck("period", &periods).Error
	if err != nil {
		return nil, err
	}
	return periods, nil
}

// ListStrategyAssets 大类资产九宫格，sort 升序。
func (r *PostgresRepository) ListStrategyAssets(ctx context.Context) ([]HomeStrategyAsset, error) {
	var rows []struct {
		Name   string `gorm:"column:name"`
		Code   string `gorm:"column:code"`
		Weight string `gorm:"column:weight"`
	}
	err := r.db.WithContext(ctx).
		Table("wys_home_strategy_assets").
		Select("name, code, weight").
		Where("name <> ''").
		Order("sort ASC, id ASC").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]HomeStrategyAsset, 0, len(rows))
	for _, row := range rows {
		out = append(out, HomeStrategyAsset{Name: row.Name, Code: row.Code, Weight: row.Weight})
	}
	return out, nil
}
