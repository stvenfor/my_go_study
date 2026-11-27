// repo_postgres.go 我的服务域 Postgres 仓储、建表兜底与种子。
package mine_service

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// PostgresRepository 我的服务域 Postgres。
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
	return db.AutoMigrate(
		&SmsTemplate{},
		&ReminderRow{},
		&BuyQAItem{},
		&Poster{},
		&PaymentCode{},
		&InviteProgram{},
		&InviteChannel{},
		&CooperationApplication{},
		&FeedbackEntry{},
	)
}

func (r *PostgresRepository) ListSmsTemplates(ctx context.Context) ([]SmsTemplate, error) {
	var rows []SmsTemplate
	err := r.db.WithContext(ctx).Order("sort ASC, template_id ASC").Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) ListReminders(ctx context.Context) ([]ReminderRow, error) {
	var rows []ReminderRow
	err := r.db.WithContext(ctx).Order("day_offset ASC, sort ASC, reminder_id ASC").Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) ListBuyQA(ctx context.Context) ([]BuyQAItem, error) {
	var rows []BuyQAItem
	err := r.db.WithContext(ctx).Order("sort ASC, qa_id ASC").Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) ListPosters(ctx context.Context) ([]Poster, error) {
	var rows []Poster
	err := r.db.WithContext(ctx).Order("sort ASC, poster_id ASC").Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) GetPaymentCode(ctx context.Context) (*PaymentCode, error) {
	var row PaymentCode
	err := r.db.WithContext(ctx).Order("sort ASC, code_id ASC").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrPaymentCodeNotFound
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *PostgresRepository) GetInviteProgram(ctx context.Context) (*InviteProgram, error) {
	var row InviteProgram
	err := r.db.WithContext(ctx).Order("sort ASC, program_id ASC").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrInviteNotFound
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *PostgresRepository) ListInviteChannels(ctx context.Context, programID string) ([]InviteChannel, error) {
	var rows []InviteChannel
	err := r.db.WithContext(ctx).
		Where("program_id = ?", programID).
		Order("sort ASC, channel_id ASC").
		Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) CreateCooperation(ctx context.Context, row *CooperationApplication) error {
	return r.db.WithContext(ctx).Create(row).Error
}

func (r *PostgresRepository) CreateFeedback(ctx context.Context, row *FeedbackEntry) error {
	return r.db.WithContext(ctx).Create(row).Error
}

// EnsureSeed 写入短信模板 / 提醒 / 问答 / 海报 / 收款码 / 邀请（幂等）。
func EnsureSeed(db *gorm.DB) error {
	if db == nil {
		return errors.New("db nil")
	}
	templates := []SmsTemplate{
		{ID: "arrival-reminder", Title: "到店提醒", Body: "尊敬的客户，预约保养已排至今日 14:00，请准时到店。", Sort: 1},
		{ID: "test-drive-confirm", Title: "试驾确认", Body: "您好，试驾预约已确认，顾问将提前电话联系您。", Sort: 2},
		{ID: "campaign-invite", Title: "活动邀约", Body: "本周末门店试驾会，到店即送礼品，欢迎莅临。", Sort: 3},
		{ID: "follow-up-care", Title: "回访关怀", Body: "购车已满一周，如有用车问题请随时联系您的顾问。", Sort: 4},
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&templates).Error; err != nil {
		return err
	}

	reminders := []ReminderRow{
		{ID: "today-test-drive", Title: "14:00 张先生试驾回访", Subtitle: "高意向 · 销售顾问", DayOffset: 0, RemindTime: "14:00", Sort: 1},
		{ID: "today-delivery", Title: "16:30 保养交车提醒", Subtitle: "工单 AS-441", DayOffset: 0, RemindTime: "16:30", Sort: 2},
		{ID: "today-live-review", Title: "20:00 直播线索复盘", Subtitle: "运营协作", DayOffset: 0, RemindTime: "20:00", Sort: 3},
		{ID: "tomorrow-standup", Title: "10:00 门店晨会", Subtitle: "全员", DayOffset: 1, RemindTime: "10:00", Sort: 1},
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&reminders).Error; err != nil {
		return err
	}

	qa := []BuyQAItem{
		{ID: "full-or-loan", Question: "全款和贷款怎么选？", Answer: "全款无利息压力，贷款可保留现金流，建议按资金计划选择。", Status: "answered", StatusLabel: "已解答 · 顾问回复", Sort: 1},
		{ID: "trade-in-value", Question: "置换能抵多少？", Answer: "需评估师检测车况后给出报价，通常 30 分钟内完成。", Status: "pending", StatusLabel: "待回复 · 客户追问", Sort: 2},
		{ID: "maintenance-cycle", Question: "保养周期多久一次？", Answer: "常规建议每 5000 公里或半年保养一次，以先到者为准。", Status: "answered", StatusLabel: "已解答 · 知识库", Sort: 3},
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&qa).Error; err != nil {
		return err
	}

	posters := []Poster{
		{ID: "trade-in", Title: "置换专场", Subtitle: "旧车高价回收 · 到店即评估", ImageURL: "https://picsum.photos/seed/poster1/400/520", Sort: 1},
		{ID: "selection", Title: "专卖精选", Subtitle: "本周精选车源 · 限时权益", ImageURL: "https://picsum.photos/seed/poster2/400/520", Sort: 2},
		{ID: "valuation", Title: "估价引流", Subtitle: "线上估价 · 到店复核", ImageURL: "https://picsum.photos/seed/poster3/400/520", Sort: 3},
		{ID: "store-gift", Title: "到店礼", Subtitle: "预约到店领取专属礼品", ImageURL: "https://picsum.photos/seed/poster4/400/520", Sort: 4},
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&posters).Error; err != nil {
		return err
	}

	codes := []PaymentCode{
		{
			ID:          "store-1",
			StoreID:     1,
			StoreName:   "[4S]北京沃德龙鼎吉利",
			AccountName: "北京沃德龙鼎汽车销售有限公司",
			QRImageURL:  "https://picsum.photos/seed/storeqr1/400/400",
			QRText:      "wys://pay/store/1",
			RawChannels: "微信,支付宝",
			Tip:         "扫码向本店付款",
			Sort:        1,
		},
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&codes).Error; err != nil {
		return err
	}

	programs := []InviteProgram{
		{ID: "default", InviteCode: "DEMO2026", Title: "邀请好友", RewardDesc: "好友注册并登录 · 双方各得 50 积分", ShareURL: "https://example.com/invite/DEMO2026", Sort: 1},
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&programs).Error; err != nil {
		return err
	}

	channels := []InviteChannel{
		{ID: "default-wechat", Program: "default", Key: "wechat", Label: "微信好友", Sort: 1},
		{ID: "default-moments", Program: "default", Key: "moments", Label: "朋友圈", Sort: 2},
		{ID: "default-copy", Program: "default", Key: "copy", Label: "复制邀请链接", Sort: 3},
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&channels).Error
}
