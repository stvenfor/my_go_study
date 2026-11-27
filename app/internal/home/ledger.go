// ledger.go 首页「公司数据 → 查看更多 → 数据台账」：收支记录列表。
package home

import "context"

// HomeLedgerEntry 台账行；type 由 kind 映射中文，amount 单位为元。
type HomeLedgerEntry struct {
	ID       int64   `json:"id"`
	Type     string  `json:"type"`
	Category string  `json:"category"`
	Amount   float64 `json:"amount"`
	Date     string  `json:"date"`
	Note     string  `json:"note"`
}

// LedgerRepository 台账表读取。
//
// 单独拆接口而不是扩 Repository：待办测试替身不必实现该查询，
// Service 用类型断言判断是否可用（与 DashboardRepository / ContentRepository 一致）。
type LedgerRepository interface {
	// ListLedgerEntries 该用户最近 N 条台账记录（entry_date 倒序）。
	ListLedgerEntries(ctx context.Context, userID string, limit int) ([]HomeLedgerEntry, error)
}

// LedgerLimitDefault 台账默认条数；LedgerLimitMax 上限。
const (
	LedgerLimitDefault = 20
	LedgerLimitMax     = 50
)

// Ledger GET /api/v1/home/ledger?limit=20 数据台账。
//
// 只按会话 user_id 过滤，不信任客户端传入的用户标识。
func (u *Service) Ledger(ctx context.Context, actorID string, limit int) ([]HomeLedgerEntry, error) {
	if limit <= 0 {
		limit = LedgerLimitDefault
	}
	if limit > LedgerLimitMax {
		limit = LedgerLimitMax
	}
	repo, ok := u.repo.(LedgerRepository)
	if !ok || actorID == "" {
		return []HomeLedgerEntry{}, nil
	}
	return repo.ListLedgerEntries(ctx, actorID, limit)
}
