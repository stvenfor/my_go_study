// repo_seed_content.go 首页静态内容种子（迁移自 KMP HomeMockData，幂等）。
package home

import (
	"gorm.io/gorm"
)

// seedHomeContent 写入全部服务 / 收藏 / 搜索文案 / 榜单 / 学习报告 / 投资策略。
//
// 全部使用「冲突即跳过」或 NOT EXISTS 判存，重复启动不产生重复行。
func seedHomeContent(tx *gorm.DB, userID string) error {
	if err := seedCatalogItems(tx); err != nil {
		return err
	}
	// 测试号预置 3 个常用服务（均在全部服务分组内，避免收藏解析不到）。
	for _, id := range []string{"intro", "glass", "diary"} {
		if err := tx.Exec(`
			INSERT INTO wys_home_favorites (user_id, service_id)
			VALUES (?, ?)
			ON CONFLICT (user_id, service_id) DO NOTHING
		`, userID, id).Error; err != nil {
			return err
		}
	}
	if err := seedSearchTerms(tx); err != nil {
		return err
	}
	if err := seedRankItems(tx); err != nil {
		return err
	}
	if err := seedReports(tx); err != nil {
		return err
	}
	return seedStrategy(tx)
}

// catalogSeed 一行全部服务；section 为中文分组标题。
type catalogSeed struct {
	ID      string
	Section string
	Label   string
	Icon    string
	Badge   string
	Sort    int
}

// seedCatalogItems 全部服务宫格 + 服务推荐池（section=recommend）。
//
// service_id 是主键，recommend 用 rec_ 前缀，避免与分组内同项冲突。
func seedCatalogItems(tx *gorm.DB) error {
	rows := []catalogSeed{
		// 线索服务
		{"intro", "线索服务", "引导动画", "smart_online_marketing.png", "", 1},
		{"hotel", "线索服务", "酒店预订", "customer_profile.png", "", 2},
		{"filters", "线索服务", "酒店筛选", "smart_sale.png", "", 3},
		{"fitness", "线索服务", "健身应用", "new_car_deal.png", "", 4},
		{"glass", "线索服务", "玻璃卡片", "online_customer_acquisition.png", "", 5},
		{"running", "线索服务", "跑步数据", "new_car_in_store.png", "", 6},
		{"wave", "线索服务", "波浪动画", "smart_number.png", "", 7},
		// 营销服务
		{"diary", "营销服务", "我的日记", "exhibition_hall_shooting.png", "", 101},
		{"design", "营销服务", "设计课程", "marketing.png", "", 102},
		{"training", "营销服务", "训练计划", "intelligence_task.png", "", 103},
		{"workout", "营销服务", "训练视图", "v_store.png", "", 104},
		{"diet", "营销服务", "地中海饮食", "small_video.png", "", 105},
		{"course", "营销服务", "课程详情", "business_poster.png", "", 106},
		// 教学服务
		{"classroom", "教学服务", "班级教学", "intelligence_task.png", "", 201},
		{"transliter", "教学服务", "跟读首页", "transliter_home.png", "", 202},
		{"videos", "教学服务", "视频列表", "small_video.png", "", 203},
		{"works", "教学服务", "作品列表", "exhibition_hall_shooting.png", "", 204},
		// 其他服务
		{"analytics", "其他服务", "数据分析", "smart_sale.png", "", 301},
		{"membership", "其他服务", "会员续费", "marketing.png", "", 302},
		{"help", "其他服务", "帮助中心", "after_sales_area.png", "", 303},
		{"feedback", "其他服务", "意见反馈", "calculator.png", "", 304},
		{"drawer", "其他服务", "侧滑导航", "service_management.png", "", 305},
		{"music", "其他服务", "音频列表", "used_car.png", "", 306},
		// 服务推荐 8 项
		{"rec_intro", "recommend", "引导动画", "smart_online_marketing.png", "", 401},
		{"rec_glass", "recommend", "玻璃卡片", "online_customer_acquisition.png", "", 402},
		{"rec_diet", "recommend", "地中海饮食", "small_video.png", "", 403},
		{"rec_drawer", "recommend", "侧滑导航", "service_management.png", "", 404},
		{"rec_diary", "recommend", "我的日记", "exhibition_hall_shooting.png", "", 405},
		{"rec_training", "recommend", "训练计划", "intelligence_task.png", "", 406},
		{"rec_running", "recommend", "跑步数据", "new_car_in_store.png", "", 407},
		{"rec_wave", "recommend", "波浪动画", "smart_number.png", "", 408},
	}
	for _, row := range rows {
		if err := tx.Exec(`
			INSERT INTO wys_home_catalog_items (service_id, section, label, icon, badge, sort)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (service_id) DO NOTHING
		`, row.ID, row.Section, row.Label, row.Icon, row.Badge, row.Sort).Error; err != nil {
			return err
		}
	}
	return nil
}

// seedSearchTerms 搜索历史 / 搜索发现 / 快捷筛选 / 热榜年龄段。
func seedSearchTerms(tx *gorm.DB) error {
	terms := []struct {
		Kind string
		Text string
		Sort int
	}{
		{"history", "极限文字一排两个显示", 1},
		{"history", "极限文字超出九个字...", 2},
		{"history", "宫崎骏宫漫作品", 3},

		{"discovery", "罗振宇2026跨年演讲", 1},
		{"discovery", "极限文字超出九个字...", 2},
		{"discovery", "小猪佩奇全系列", 3},
		{"discovery", "百家讲坛全集", 4},
		{"discovery", "罗振宇2026跨年演讲", 5},
		{"discovery", "百家讲坛明朝", 6},

		{"filter_tag", "3-5 个句子的跟读", 1},
		{"filter_tag", "较慢的语速", 2},
		{"filter_tag", "初级难度", 3},
		{"filter_tag", "女声", 4},
		{"filter_tag", "1 分钟以内的视频", 5},

		{"age_filter", "1-2岁", 1},
		{"age_filter", "3岁到大班", 2},
		{"age_filter", "1-3年级", 3},
		{"age_filter", "4年级以上", 4},
	}
	for _, t := range terms {
		if err := tx.Exec(`
			INSERT INTO wys_home_search_terms (kind, text, sort)
			SELECT ?, ?, ?
			WHERE NOT EXISTS (
				SELECT 1 FROM wys_home_search_terms WHERE kind = ? AND text = ?
			)
		`, t.Kind, t.Text, t.Sort, t.Kind, t.Text).Error; err != nil {
			return err
		}
	}
	return nil
}

// seedRankItems 搜索页热榜 tab（category=default）与热榜详情（tab=hot）。
func seedRankItems(tx *gorm.DB) error {
	type rankSeed struct {
		Tab      string
		Category string
		Title    string
		Subtitle string
		Meta     string
		Badge    string
		Sort     int
	}
	var rows []rankSeed
	addTab := func(tab string, base int, items [][2]string) {
		for i, it := range items {
			rows = append(rows, rankSeed{tab, "default", it[0], it[1], "", "", base + i})
		}
	}
	addTab("热配榜", 1, [][2]string{
		{"穿条纹睡衣的男孩", "某日布鲁诺决定，去铁丝网的另外..."},
		{"蛮荒故事", "六个独立故事，荒诞与黑色幽默交织..."},
		{"爱冒险的朵拉", "和朵拉一起开启奇妙冒险之旅..."},
	})
	addTab("诵读榜", 11, [][2]string{
		{"静夜思", "床前明月光，疑是地上霜..."},
		{"春晓", "春眠不觉晓，处处闻啼鸟..."},
		{"登鹳雀楼", "白日依山尽，黄河入海流..."},
	})
	addTab("剧集榜", 21, [][2]string{
		{"小猪佩奇", "佩奇和乔治的日常生活..."},
		{"汪汪队立大功", "莱德队长带领狗狗们救援..."},
		{"超级飞侠", "乐迪环游世界送包裹..."},
	})
	addTab("记录榜", 31, [][2]string{
		{"我的第一次跟读", "完成度 98%，发音清晰自然..."},
		{"英语朗读打卡", "连续打卡 30 天，进步明显..."},
		{"亲子共读记录", "与孩子一起完成的温馨朗读..."},
	})

	// 热榜详情：6 个分类 × 3 条；meta 存热度。
	hotTitles := []string{"穿条纹睡衣的男孩", "蛮荒故事", "爱冒险的朵拉"}
	hotSubtitles := []string{
		"某日布鲁诺决定...",
		"一种近似父子的不寻常感情",
		"开启你的奇幻冒险之旅",
	}
	hotHeats := []string{"39274", "28390", "22007"}
	hotCategories := []string{"热读榜", "新书榜", "童话榜", "热搜榜", "科普榜", "高分榜"}
	for i, category := range hotCategories {
		for j := 0; j < 3; j++ {
			rows = append(rows, rankSeed{
				Tab:      HotRankDefaultTab,
				Category: category,
				Title:    hotTitles[j],
				Subtitle: hotSubtitles[j],
				Meta:     hotHeats[j],
				Sort:     i*10 + j + 1,
			})
		}
	}

	for _, row := range rows {
		if err := tx.Exec(`
			INSERT INTO wys_home_rank_items (tab, category, title, subtitle, meta, badge, sort)
			SELECT ?, ?, ?, ?, ?, ?, ?
			WHERE NOT EXISTS (
				SELECT 1 FROM wys_home_rank_items
				WHERE tab = ? AND category = ? AND title = ?
			)
		`, row.Tab, row.Category, row.Title, row.Subtitle, row.Meta, row.Badge, row.Sort,
			row.Tab, row.Category, row.Title).Error; err != nil {
			return err
		}
	}
	return nil
}

// seedReports 学习报告：今日高光 + 今日学习记录。
func seedReports(tx *gorm.DB) error {
	type reportSeed struct {
		Kind        string
		Title       string
		Value       string
		Description string
		Sort        int
	}
	rows := []reportSeed{
		{"highlight", "《哈利波特》第3章", "100", "视频跟读 · 刚刚发布", 1},
		{"highlight", "解锁「45天」打卡勋章", "🎉", "里程碑达成 · 太棒了！", 2},
		{"highlight", "\"Wingardium Leviosa!\"", "▶", "满分句子 · 可播放原声", 3},

		{"record", "视频跟读", "18:32", "哈利波特 第3章", 1},
		{"record", "跟读闯关", "17:10", "Level 8 · 3关", 2},
		{"record", "同步练", "16:45", "PEP 五年级上册 Unit 3", 3},
		{"record", "AI 外教", "15:20", "自由对话 · Tom老师", 4},
		{"record", "听力练习", "14:00", "英美绕口令 · 5题", 5},
	}
	for _, row := range rows {
		if err := tx.Exec(`
			INSERT INTO wys_home_reports (kind, title, value, description, sort)
			SELECT ?, ?, ?, ?, ?
			WHERE NOT EXISTS (
				SELECT 1 FROM wys_home_reports WHERE kind = ? AND title = ?
			)
		`, row.Kind, row.Title, row.Value, row.Description, row.Sort, row.Kind, row.Title).Error; err != nil {
			return err
		}
	}
	return nil
}

// seedStrategy 投资策略：子 tab / 周期（assets.period 去重）/ 大类资产九宫格。
func seedStrategy(tx *gorm.DB) error {
	for i, tab := range []string{"推荐", "逆向", "趋势"} {
		if err := tx.Exec(`
			INSERT INTO wys_home_strategy_tabs (tab, sort)
			VALUES (?, ?)
			ON CONFLICT (tab) DO NOTHING
		`, tab, i+1).Error; err != nil {
			return err
		}
	}

	// period 只是为了推导周期 tab；9 条资产轮流标注，使 5 个周期都能出现且排序稳定。
	periods := []string{"今年来", "近1周", "近1月", "近3月", "近1年"}
	assets := []struct{ Name, Code, Weight string }{
		{"A股", "CN_EQ", "+19.22%"},
		{"中债", "CN_BOND", "+3.15%"},
		{"黄金", "XAU", "+8.76%"},
		{"港股", "HK_EQ", "+12.40%"},
		{"美股", "US_EQ", "+15.88%"},
		{"原油", "WTI", "-2.34%"},
		{"美元债", "USD_BOND", "-1.80%"},
		{"商品", "COMMODITY", "+4.56%"},
		{"现金", "CASH", "+1.20%"},
	}
	for i, asset := range assets {
		if err := tx.Exec(`
			INSERT INTO wys_home_strategy_assets (name, code, weight, period, sort)
			SELECT ?, ?, ?, ?, ?
			WHERE NOT EXISTS (
				SELECT 1 FROM wys_home_strategy_assets WHERE name = ?
			)
		`, asset.Name, asset.Code, asset.Weight, periods[i%len(periods)], i+1, asset.Name).Error; err != nil {
			return err
		}
	}
	return nil
}
