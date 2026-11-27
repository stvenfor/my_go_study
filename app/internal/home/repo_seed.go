package home

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"model/entity"
)

const packingDemoPhone = "13400000000"

// EnsurePackingDemo 为测试号 13400000000 准备装箱演示：
// 店管权限 + 当前店 1，领域数据支撑首页「1 大 + 3 中 + 4 小」卡面。
func EnsurePackingDemo(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var user entity.User
		err := tx.Where("(phone = ? OR email = ?) AND deleted_at IS NULL",
			packingDemoPhone, packingDemoPhone+"@dev.test.local").
			First(&user).Error
		if err != nil {
			if err == gorm.ErrRecordNotFound {
				return nil // 尚未登录创建账号，下次启动再种
			}
			return fmt.Errorf("查找测试手机号用户失败: %w", err)
		}

		storeID := 1
		if err := tx.Exec(`
			INSERT INTO wys_store (store_id, name) VALUES (?, ?)
			ON CONFLICT (store_id) DO NOTHING
		`, storeID, "[4S]北京沃德龙鼎吉利").Error; err != nil {
			return err
		}

		member := entity.WysStoreMember{UserID: user.UserID, StoreID: storeID, Position: 2}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "user_id"}, {Name: "store_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"position", "updated_at"}),
		}).Create(&member).Error; err != nil {
			return err
		}

		if err := tx.Exec(`
			INSERT INTO user_role (user_id, role_code, store_id, granted_by, created_at)
			VALUES (?, 'store_admin', ?, NULL, now())
			ON CONFLICT (user_id, role_code, store_id) WHERE store_id IS NOT NULL DO NOTHING
		`, user.UserID, storeID).Error; err != nil {
			return err
		}

		if err := tx.Model(&entity.User{}).
			Where("user_id = ?", user.UserID).
			Update("current_store_id", storeID).Error; err != nil {
			return err
		}

		if err := tx.Exec(`
			CREATE TABLE IF NOT EXISTS wys_home_todo_packing_demo (
			  store_id integer PRIMARY KEY,
			  large_n integer NOT NULL DEFAULT 1,
			  medium_n integer NOT NULL DEFAULT 3,
			  small_n integer NOT NULL DEFAULT 4,
			  created_at timestamptz NOT NULL DEFAULT now()
			)
		`).Error; err != nil {
			return err
		}
		if err := tx.Exec(`
			INSERT INTO wys_home_todo_packing_demo (store_id, large_n, medium_n, small_n)
			VALUES (?, 1, 3, 4)
			ON CONFLICT (store_id) DO UPDATE SET large_n=1, medium_n=3, small_n=4
		`, storeID).Error; err != nil {
			return err
		}

		applicantID := "todo-packing-applicant"
		if err := ensureApplicantUser(tx, applicantID); err != nil {
			return err
		}

		// 大卡：1 条 pending 入店申请
		if err := tx.Where("store_id = ? AND status = ?", storeID, entity.JoinStatusPending).
			Delete(&entity.WysStoreJoinApplication{}).Error; err != nil {
			return err
		}
		app := entity.WysStoreJoinApplication{
			StoreID:         storeID,
			ApplicantUserID: applicantID,
			Status:          entity.JoinStatusPending,
		}
		if err := tx.Create(&app).Error; err != nil {
			return err
		}

		// 中卡数据：3 待跟进 + 若干预约（聚合演示会拆成 3 张中卡）
		if err := tx.Where("store_id = ?", storeID).Delete(&entity.WysStoreCustomer{}).Error; err != nil {
			return err
		}
		past := time.Now().Add(-2 * time.Hour)
		for i := 1; i <= 3; i++ {
			row := entity.WysStoreCustomer{
				StoreID:        storeID,
				DisplayName:    fmt.Sprintf("待跟进客户-%d", i),
				Phone:          fmt.Sprintf("1380000000%d", i),
				NextFollowUpAt: &past,
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
		}
		// 首页「联系客户」再补 2 条有名字的演示客户，合计 5 条。
		for _, c := range []struct{ name, phone string }{
			{"王建国", "13910001111"},
			{"李婉婷", "13910002222"},
		} {
			row := entity.WysStoreCustomer{StoreID: storeID, DisplayName: c.name, Phone: c.phone}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
		}

		if err := tx.Where("store_id = ?", storeID).Delete(&entity.WysAfterSalesAppointment{}).Error; err != nil {
			return err
		}
		loc, err := time.LoadLocation("Asia/Shanghai")
		if err != nil {
			loc = time.FixedZone("CST", 8*3600)
		}
		local := time.Now().In(loc)
		day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
		for i := 1; i <= 3; i++ {
			row := entity.WysAfterSalesAppointment{
				StoreID:         storeID,
				CustomerName:    fmt.Sprintf("预约客户-%d", i),
				AppointmentDate: day,
				Status:          entity.AppointmentStatusPending,
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
		}

		// 小卡：4 笔待审店务单
		if err := tx.Where("store_id = ?", storeID).Delete(&entity.WysStoreReviewOrder{}).Error; err != nil {
			return err
		}
		for i := 1; i <= 4; i++ {
			row := entity.WysStoreReviewOrder{
				StoreID: storeID,
				Title:   fmt.Sprintf("店务审核单-%d", i),
				Status:  entity.ReviewOrderStatusPending,
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
		}

		// 首页资讯：3 条演示文章。按标题判存，重跑幂等。
		// 兼容 20261120120000 的 smallint status 旧形状（1 = 已发布）。
		var legacyStatus bool
		if err := tx.Raw(`
			SELECT EXISTS (
				SELECT 1 FROM information_schema.columns
				WHERE table_schema = 'public' AND table_name = 'wys_articles'
				  AND column_name = 'status' AND data_type = 'smallint'
			)
		`).Scan(&legacyStatus).Error; err != nil {
			return err
		}
		var articleStatus any = "published"
		if legacyStatus {
			articleStatus = 1
		}
		articles := []struct{ title, summary, body, ago string }{
			{"年末购车补贴政策解读", "国补与地方补贴叠加，年末换车窗口期怎么算。", "年末是厂商冲量节点，国补、地方补贴与门店优惠可以叠加。先确认旧车是否符合报废更新条件，再对比置换补贴额度，最后锁定开票时间。", "1 day"},
			{"新能源冬季续航实测", "低温开暖风后的真实续航与补能建议。", "在 0℃ 左右的城市通勤场景，开暖风后实际续航普遍打七折。建议出发前预热电池、优先使用座椅加热，并把充电安排在行程结束前。", "3 day"},
			{"二手车置换评估指南", "置换前先看懂残值、车况与手续三大变量。", "残值受品牌、车龄、里程和区域行情影响；车况重点看事故、泡水与维保记录；手续需备齐行驶证、登记证与保险单。三项清楚后再谈置换价。", "5 day"},
		}
		for _, a := range articles {
			if err := tx.Exec(`
				INSERT INTO wys_articles (author_id, title, summary, body, status, published_at)
				SELECT ?, ?, ?, ?, ?, now() - ?::interval
				WHERE NOT EXISTS (SELECT 1 FROM wys_articles WHERE title = ?)
			`, user.UserID, a.title, a.summary, a.body, articleStatus, a.ago, a.title).Error; err != nil {
				return err
			}
		}

		// 公司数据指标：今日 / 昨日 / 本月各一行，主键冲突即保留原值。
		if err := tx.Exec(`
			INSERT INTO wys_home_metrics (user_id, store_id, period, customers, new_orders, deal_amount, test_drives)
			VALUES
			  (?, ?, 'today', 99, 2, 9998000.00, 15),
			  (?, ?, 'yesterday', 88, 1, 7600000.00, 11),
			  (?, ?, 'month', 2100, 36, 128000000.00, 320)
			ON CONFLICT (user_id, store_id, period) DO NOTHING
		`, user.UserID, storeID, user.UserID, storeID, user.UserID, storeID).Error; err != nil {
			return err
		}

		// 数据台账：3 条演示收支。按 user_id+category+entry_date 查重，重跑幂等。
		ledgerRows := []struct {
			kind      string
			category  string
			amountFen int64
			entryDate string
			note      string
		}{
			{"income", "新车定金", 500000, "2026-09-24", "星越L 意向金"},
			{"expense", "售后配件", 128050, "2026-09-23", "工单 AS-441"},
			{"income", "二手车过户费", 1260000, "2026-09-22", ""},
		}
		for _, row := range ledgerRows {
			if err := tx.Exec(`
				INSERT INTO wys_home_ledger (user_id, store_id, entry_date, kind, category, amount_fen, note)
				SELECT ?, ?, ?::date, ?, ?, ?, ?
				WHERE NOT EXISTS (
					SELECT 1 FROM wys_home_ledger
					WHERE user_id = ? AND category = ? AND entry_date = ?::date
				)
			`, user.UserID, storeID, row.entryDate, row.kind, row.category, row.amountFen, row.note,
				user.UserID, row.category, row.entryDate).Error; err != nil {
				return err
			}
		}

		// 首页本地静态内容（全部服务 / 搜索 / 热榜 / 学习报告 / 投资策略）后端化种子。
		if err := seedHomeContent(tx, user.UserID); err != nil {
			return err
		}

		return nil
	})
}

func ensureApplicantUser(tx *gorm.DB, userID string) error {
	var n int64
	if err := tx.Model(&entity.User{}).Where("user_id = ?", userID).Count(&n).Error; err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	now := time.Now()
	u := entity.User{
		UserID:       userID,
		UserName:     "待确认伙伴",
		Email:        userID + "@seed.local",
		Phone:        "",
		PasswordHash: "!", // 不可登录占位
		Status:       entity.UserStatusActive,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	return tx.Create(&u).Error
}

// GetPackingDemoSpec 若该店启用装箱演示则返回规格。
func (r *PostgresRepository) GetPackingDemoSpec(ctx context.Context, storeID int) (*HomeTodoPackingDemoSpec, error) {
	var row struct {
		LargeN  int `gorm:"column:large_n"`
		MediumN int `gorm:"column:medium_n"`
		SmallN  int `gorm:"column:small_n"`
	}
	err := r.db.WithContext(ctx).
		Table("wys_home_todo_packing_demo").
		Select("large_n, medium_n, small_n").
		Where("store_id = ?", storeID).
		Take(&row).Error
	if err == gorm.ErrRecordNotFound {
		return nil, nil
	}
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "does not exist") {
			return nil, nil
		}
		return nil, err
	}
	return &HomeTodoPackingDemoSpec{
		LargeN:  row.LargeN,
		MediumN: row.MediumN,
		SmallN:  row.SmallN,
	}, nil
}
