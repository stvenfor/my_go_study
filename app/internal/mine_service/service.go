// service.go 我的服务域 —— 短信模板 / 提醒 / 选买问答 / 海报 / 收款码 / 邀请 / 合作 / 反馈。
package mine_service

import (
	"context"
	"errors"
	"strings"
	"time"

	"app/internal/shared"
)

var (
	ErrPaymentCodeNotFound = errors.New("收款码未配置")
	ErrInviteNotFound      = errors.New("邀请信息未配置")
	ErrCompanyRequired     = errors.New("公司/品牌不能为空")
	ErrContactRequired     = errors.New("联系人手机不能为空")
	ErrFeedbackRequired    = errors.New("反馈内容不能为空")
)

// SmsTemplate 短信模板。
type SmsTemplate struct {
	ID    string `json:"id" gorm:"column:template_id;primaryKey"`
	Title string `json:"title" gorm:"column:title"`
	Body  string `json:"body" gorm:"column:body"`
	Sort  int    `json:"-" gorm:"column:sort"`
}

func (SmsTemplate) TableName() string { return "wys_sms_templates" }

// ReminderRow 提醒事项原始行；day_offset 0=今日 1=明日。
type ReminderRow struct {
	ID         string `gorm:"column:reminder_id"`
	Title      string `gorm:"column:title"`
	Subtitle   string `gorm:"column:subtitle"`
	DayOffset  int    `gorm:"column:day_offset"`
	RemindTime string `gorm:"column:remind_time"`
	Sort       int    `gorm:"column:sort"`
}

func (ReminderRow) TableName() string { return "wys_reminder_items" }

// ReminderItem 提醒事项读模型；remind_at 为上海时区 RFC3339。
type ReminderItem struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Subtitle   string `json:"subtitle"`
	DayOffset  int    `json:"day_offset"`
	RemindTime string `json:"remind_time"`
	RemindAt   string `json:"remind_at"`
}

// Reminders 按今日/明日分组。
type Reminders struct {
	TodayDate    string         `json:"today_date"`
	TomorrowDate string         `json:"tomorrow_date"`
	Today        []ReminderItem `json:"today"`
	Tomorrow     []ReminderItem `json:"tomorrow"`
}

// BuyQAItem 选买问答行。
type BuyQAItem struct {
	ID          string `json:"id" gorm:"column:qa_id;primaryKey"`
	Question    string `json:"question" gorm:"column:question"`
	Answer      string `json:"answer" gorm:"column:answer"`
	Status      string `json:"status" gorm:"column:status"`
	StatusLabel string `json:"status_label" gorm:"column:status_label"`
	Sort        int    `json:"-" gorm:"column:sort"`
}

func (BuyQAItem) TableName() string { return "wys_buy_qa_items" }

// Poster 商家海报。
type Poster struct {
	ID       string `json:"id" gorm:"column:poster_id;primaryKey"`
	Title    string `json:"title" gorm:"column:title"`
	Subtitle string `json:"subtitle" gorm:"column:subtitle"`
	ImageURL string `json:"image_url" gorm:"column:image_url"`
	Sort     int    `json:"-" gorm:"column:sort"`
}

func (Poster) TableName() string { return "wys_business_posters" }

// PaymentCode 店铺收款码。
type PaymentCode struct {
	ID          string   `json:"id" gorm:"column:code_id;primaryKey"`
	StoreID     int      `json:"store_id" gorm:"column:store_id"`
	StoreName   string   `json:"store_name" gorm:"column:store_name"`
	AccountName string   `json:"account_name" gorm:"column:account_name"`
	QRImageURL  string   `json:"qr_image_url" gorm:"column:qr_image_url"`
	QRText      string   `json:"qr_text" gorm:"column:qr_text"`
	Channels    []string `json:"channels" gorm:"-"`
	Tip         string   `json:"tip" gorm:"column:tip"`
	RawChannels string   `json:"-" gorm:"column:channels"`
	Sort        int      `json:"-" gorm:"column:sort"`
}

func (PaymentCode) TableName() string { return "wys_store_payment_codes" }

// InviteChannel 邀请分享渠道。
type InviteChannel struct {
	ID      string `json:"-" gorm:"column:channel_id;primaryKey"`
	Program string `json:"-" gorm:"column:program_id"`
	Key     string `json:"key" gorm:"column:channel_key"`
	Label   string `json:"label" gorm:"column:label"`
	Sort    int    `json:"-" gorm:"column:sort"`
}

func (InviteChannel) TableName() string { return "wys_invite_channels" }

// InviteProgram 邀请好友活动。
type InviteProgram struct {
	ID         string          `json:"-" gorm:"column:program_id;primaryKey"`
	InviteCode string          `json:"invite_code" gorm:"column:invite_code"`
	Title      string          `json:"title" gorm:"column:title"`
	RewardDesc string          `json:"reward_desc" gorm:"column:reward_desc"`
	ShareURL   string          `json:"share_url" gorm:"column:share_url"`
	Sort       int             `json:"-" gorm:"column:sort"`
	Channels   []InviteChannel `json:"channels" gorm:"-"`
}

func (InviteProgram) TableName() string { return "wys_invite_programs" }

// CooperationApplication 商务合作申请。
type CooperationApplication struct {
	ID        int64     `json:"id" gorm:"column:application_id;primaryKey"`
	UserID    string    `json:"-" gorm:"column:user_id"`
	Company   string    `json:"company" gorm:"column:company"`
	Contact   string    `json:"contact" gorm:"column:contact"`
	Note      string    `json:"note" gorm:"column:note"`
	Status    string    `json:"status" gorm:"column:status"`
	CreatedAt time.Time `json:"created_at" gorm:"column:created_at"`
}

func (CooperationApplication) TableName() string { return "wys_cooperation_applications" }

// FeedbackEntry 意见反馈。
type FeedbackEntry struct {
	ID        int64     `json:"id" gorm:"column:feedback_id;primaryKey"`
	UserID    string    `json:"-" gorm:"column:user_id"`
	Content   string    `json:"content" gorm:"column:content"`
	Status    string    `json:"status" gorm:"column:status"`
	CreatedAt time.Time `json:"created_at" gorm:"column:created_at"`
}

func (FeedbackEntry) TableName() string { return "wys_feedback_entries" }

// CooperationInput POST 商务合作入参。
type CooperationInput struct {
	Company string
	Contact string
	Note    string
}

// Repository 我的服务域仓储。
type Repository interface {
	ListSmsTemplates(ctx context.Context) ([]SmsTemplate, error)
	ListReminders(ctx context.Context) ([]ReminderRow, error)
	ListBuyQA(ctx context.Context) ([]BuyQAItem, error)
	ListPosters(ctx context.Context) ([]Poster, error)
	GetPaymentCode(ctx context.Context) (*PaymentCode, error)
	GetInviteProgram(ctx context.Context) (*InviteProgram, error)
	ListInviteChannels(ctx context.Context, programID string) ([]InviteChannel, error)
	CreateCooperation(ctx context.Context, row *CooperationApplication) error
	CreateFeedback(ctx context.Context, row *FeedbackEntry) error
}

// Service 我的服务域。
type Service struct {
	repo Repository
	now  func() time.Time
}

func NewService(repo Repository) *Service {
	return &Service{repo: repo, now: time.Now}
}

func (s *Service) SmsTemplates(ctx context.Context) ([]SmsTemplate, error) {
	list, err := s.repo.ListSmsTemplates(ctx)
	if err != nil {
		return nil, err
	}
	if list == nil {
		list = []SmsTemplate{}
	}
	return list, nil
}

// Reminders 按上海时区把 day_offset 映射成今日/明日，种子不会随日期失效。
func (s *Service) Reminders(ctx context.Context) (*Reminders, error) {
	rows, err := s.repo.ListReminders(ctx)
	if err != nil {
		return nil, err
	}
	today := shared.ShanghaiDate(s.now())
	out := &Reminders{
		TodayDate:    today.Format("2006-01-02"),
		TomorrowDate: today.AddDate(0, 0, 1).Format("2006-01-02"),
		Today:        []ReminderItem{},
		Tomorrow:     []ReminderItem{},
	}
	for _, row := range rows {
		item := toReminderItem(row, today)
		if row.DayOffset >= 1 {
			out.Tomorrow = append(out.Tomorrow, item)
		} else {
			out.Today = append(out.Today, item)
		}
	}
	return out, nil
}

func (s *Service) BuyQA(ctx context.Context) ([]BuyQAItem, error) {
	list, err := s.repo.ListBuyQA(ctx)
	if err != nil {
		return nil, err
	}
	if list == nil {
		list = []BuyQAItem{}
	}
	return list, nil
}

func (s *Service) Posters(ctx context.Context) ([]Poster, error) {
	list, err := s.repo.ListPosters(ctx)
	if err != nil {
		return nil, err
	}
	if list == nil {
		list = []Poster{}
	}
	return list, nil
}

func (s *Service) PaymentCode(ctx context.Context) (*PaymentCode, error) {
	row, err := s.repo.GetPaymentCode(ctx)
	if err != nil {
		return nil, err
	}
	row.Channels = splitCSV(row.RawChannels)
	if row.Channels == nil {
		row.Channels = []string{}
	}
	return row, nil
}

func (s *Service) Invite(ctx context.Context) (*InviteProgram, error) {
	row, err := s.repo.GetInviteProgram(ctx)
	if err != nil {
		return nil, err
	}
	channels, err := s.repo.ListInviteChannels(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	if channels == nil {
		channels = []InviteChannel{}
	}
	row.Channels = channels
	return row, nil
}

func (s *Service) CreateCooperation(ctx context.Context, userID string, in CooperationInput) (*CooperationApplication, error) {
	company := strings.TrimSpace(in.Company)
	contact := strings.TrimSpace(in.Contact)
	if company == "" {
		return nil, ErrCompanyRequired
	}
	if contact == "" {
		return nil, ErrContactRequired
	}
	row := &CooperationApplication{
		UserID:    userID,
		Company:   company,
		Contact:   contact,
		Note:      strings.TrimSpace(in.Note),
		Status:    "pending",
		CreatedAt: s.now(),
	}
	if err := s.repo.CreateCooperation(ctx, row); err != nil {
		return nil, err
	}
	return row, nil
}

func (s *Service) CreateFeedback(ctx context.Context, userID, content string) (*FeedbackEntry, error) {
	text := strings.TrimSpace(content)
	if text == "" {
		return nil, ErrFeedbackRequired
	}
	row := &FeedbackEntry{
		UserID:    userID,
		Content:   text,
		Status:    "pending",
		CreatedAt: s.now(),
	}
	if err := s.repo.CreateFeedback(ctx, row); err != nil {
		return nil, err
	}
	return row, nil
}

func toReminderItem(row ReminderRow, today time.Time) ReminderItem {
	at := today
	if row.DayOffset > 0 {
		at = at.AddDate(0, 0, row.DayOffset)
	}
	hour, minute := parseClock(row.RemindTime)
	at = time.Date(at.Year(), at.Month(), at.Day(), hour, minute, 0, 0, at.Location())
	return ReminderItem{
		ID:         row.ID,
		Title:      row.Title,
		Subtitle:   row.Subtitle,
		DayOffset:  row.DayOffset,
		RemindTime: row.RemindTime,
		RemindAt:   at.Format(time.RFC3339),
	}
}

func parseClock(raw string) (int, int) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) != 2 {
		return 9, 0
	}
	hour := atoi(parts[0], 9)
	minute := atoi(parts[1], 0)
	if hour < 0 || hour > 23 {
		hour = 9
	}
	if minute < 0 || minute > 59 {
		minute = 0
	}
	return hour, minute
}

func atoi(raw string, fallback int) int {
	n := 0
	if raw == "" {
		return fallback
	}
	for _, ch := range raw {
		if ch < '0' || ch > '9' {
			return fallback
		}
		n = n*10 + int(ch-'0')
	}
	return n
}

func splitCSV(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}
