// repo_ledger.go 数据台账真实表读取（wys_home_ledger）。
package home

import (
	"context"
)

// ListLedgerEntries 该用户最近 N 条台账记录，按日期倒序。
func (r *PostgresRepository) ListLedgerEntries(ctx context.Context, userID string, limit int) ([]HomeLedgerEntry, error) {
	var rows []struct {
		ID        int64  `gorm:"column:id"`
		Kind      string `gorm:"column:kind"`
		Category  string `gorm:"column:category"`
		AmountFen int64  `gorm:"column:amount_fen"`
		EntryDate string `gorm:"column:entry_date"`
		Note      string `gorm:"column:note"`
	}
	err := r.db.WithContext(ctx).
		Table("wys_home_ledger").
		Select("id, kind, category, amount_fen, entry_date::text AS entry_date, COALESCE(note, '') AS note").
		Where("user_id = ?", userID).
		Order("entry_date DESC, id DESC").
		Limit(limit).
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]HomeLedgerEntry, 0, len(rows))
	for _, row := range rows {
		out = append(out, HomeLedgerEntry{
			ID:       row.ID,
			Type:     ledgerKindLabel(row.Kind),
			Category: row.Category,
			Amount:   float64(row.AmountFen) / 100,
			Date:     row.EntryDate,
			Note:     row.Note,
		})
	}
	return out, nil
}

// ledgerKindLabel kind 中文文案：income→收入，其余按支出。
func ledgerKindLabel(kind string) string {
	if kind == "income" {
		return "收入"
	}
	return "支出"
}
