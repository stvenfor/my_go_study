// repo_postgres.go 基于 PostgreSQL 的 transactions 仓储（user_id = UUID，对齐 Supabase）。
package transaction

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"model/entity"
)

// ErrAmountPrecision 金额超过两位小数（或为负），无法精确换成分。
// 刻意复用「拒绝」而不是「四舍五入」：后者会把钱吃掉且无人知晓（见 docs/reference/money-unit-audit.md §4.6）。
var ErrAmountPrecision = errors.New("金额最多两位小数")

// amountFenOrErr 入参元 → 分。
func amountFenOrErr(yuan float64) (int64, error) {
	fen, err := entity.AmountFenFromYuan(yuan)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrAmountPrecision, yuan)
	}
	return fen, nil
}

// applyAmountFromFen 读路径以 amount_fen 为准还原对外口径（元）。
// amount_fen 为 NULL（库未迁移/未回填）时保留旧列 amount 的读值，不做任何换算。
func applyAmountFromFen(t *entity.Transaction) {
	if t == nil || t.AmountFen == nil {
		return
	}
	t.Amount = entity.YuanFromAmountFen(*t.AmountFen)
}

type PostgresRepository struct {
	db *gorm.DB
	// outbox 为真时，Create/Update/Delete 在写事务内落 search_outbox（P1）。
	outbox bool
}

// PostgresOption 构造选项。
type PostgresOption func(*PostgresRepository)

// WithSearchOutbox 开启事务内 outbox（需先执行 20261211121000 迁移）。
// 开启后 Service 不再同步写 ES，由 OutboxRelay 异步投递。
func WithSearchOutbox(enabled bool) PostgresOption {
	return func(r *PostgresRepository) { r.outbox = enabled }
}

// NewPostgresRepository 创建 transactions 仓储。
func NewPostgresRepository(db *gorm.DB, opts ...PostgresOption) Repository {
	r := &PostgresRepository{db: db}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

// CommitsSearchOutbox 供 Service 能力探测：true 表示索引事件随写事务提交。
func (r *PostgresRepository) CommitsSearchOutbox() bool {
	return r != nil && r.outbox
}

func (r *PostgresRepository) List(ctx context.Context, _, userID string, filter entity.TransactionFilter) ([]entity.Transaction, error) {
	items, _, err := r.ListPage(ctx, "", userID, filter)
	return items, err
}

func (r *PostgresRepository) ListPage(ctx context.Context, _, userID string, filter entity.TransactionFilter) ([]entity.Transaction, int64, error) {
	uid, err := requireUUID(userID)
	if err != nil {
		return nil, 0, err
	}

	query := r.db.WithContext(ctx).Model(&entity.Transaction{}).Where("user_id = ?", uid)
	if filter.Type != "" {
		query = query.Where("type = ?", filter.Type)
	}

	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("统计 transactions 失败: %w", err)
	}

	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	var items []entity.Transaction
	err = query.Order("date DESC, id DESC").Offset(offset).Limit(limit).Find(&items).Error
	if err != nil {
		return nil, 0, fmt.Errorf("查询 transactions 失败: %w", err)
	}
	for i := range items {
		applyAmountFromFen(&items[i])
	}
	return items, total, nil
}

func (r *PostgresRepository) GetByID(ctx context.Context, _, userID string, id int64) (*entity.Transaction, error) {
	uid, err := requireUUID(userID)
	if err != nil {
		return nil, err
	}

	var item entity.Transaction
	err = r.db.WithContext(ctx).Where("id = ? AND user_id = ?", id, uid).First(&item).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("交易记录不存在")
		}
		return nil, fmt.Errorf("查询 transaction 失败: %w", err)
	}
	applyAmountFromFen(&item)
	return &item, nil
}

func (r *PostgresRepository) Create(ctx context.Context, _, userID string, input entity.CreateTransactionInput) (*entity.Transaction, error) {
	uid, err := requireUUID(userID)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	uidCopy := uid
	fen, err := amountFenOrErr(input.Amount)
	if err != nil {
		return nil, err
	}
	fenCopy := fen
	item := entity.Transaction{
		UserID:    &uidCopy,
		Type:      input.Type,
		Category:  input.Category,
		Amount:    input.Amount, // 旧列，双写保留
		AmountFen: &fenCopy,     // 存储口径
		Date:      input.Date,
		Note:      input.Note,
		CreatedAt: &now,
		UpdatedAt: &now,
	}
	if r.outbox {
		err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Create(&item).Error; err != nil {
				return fmt.Errorf("创建 transaction 失败: %w", err)
			}
			return enqueueSearchIndex(tx, &item)
		})
		if err != nil {
			return nil, err
		}
		return &item, nil
	}
	if err := r.db.WithContext(ctx).Create(&item).Error; err != nil {
		return nil, fmt.Errorf("创建 transaction 失败: %w", err)
	}
	return &item, nil
}

func (r *PostgresRepository) Update(ctx context.Context, _, userID string, id int64, input entity.UpdateTransactionInput) (*entity.Transaction, error) {
	uid, err := requireUUID(userID)
	if err != nil {
		return nil, err
	}

	var item entity.Transaction
	err = r.db.WithContext(ctx).Where("id = ? AND user_id = ?", id, uid).First(&item).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("交易记录不存在")
		}
		return nil, fmt.Errorf("查询 transaction 失败: %w", err)
	}

	updates := map[string]any{}
	if input.Type != nil {
		updates["type"] = *input.Type
	}
	if input.Category != nil {
		updates["category"] = *input.Category
	}
	if input.Amount != nil {
		fen, err := amountFenOrErr(*input.Amount)
		if err != nil {
			return nil, err
		}
		updates["amount"] = *input.Amount // 旧列，双写保留
		updates["amount_fen"] = fen       // 存储口径
	}
	if input.Date != nil {
		updates["date"] = *input.Date
	}
	if input.Note != nil {
		updates["note"] = *input.Note
	}
	if len(updates) == 0 {
		applyAmountFromFen(&item)
		return &item, nil
	}
	now := time.Now().UTC()
	updates["updated_at"] = now

	if r.outbox {
		err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Model(&item).Updates(updates).Error; err != nil {
				return fmt.Errorf("更新 transaction 失败: %w", err)
			}
			if err := tx.First(&item, item.ID).Error; err != nil {
				return fmt.Errorf("刷新 transaction 失败: %w", err)
			}
			applyAmountFromFen(&item)
			return enqueueSearchIndex(tx, &item)
		})
		if err != nil {
			return nil, err
		}
		return &item, nil
	}

	if err := r.db.WithContext(ctx).Model(&item).Updates(updates).Error; err != nil {
		return nil, fmt.Errorf("更新 transaction 失败: %w", err)
	}
	if err := r.db.WithContext(ctx).First(&item, item.ID).Error; err != nil {
		return nil, fmt.Errorf("刷新 transaction 失败: %w", err)
	}
	applyAmountFromFen(&item)
	return &item, nil
}

func (r *PostgresRepository) Delete(ctx context.Context, _, userID string, id int64) error {
	uid, err := requireUUID(userID)
	if err != nil {
		return err
	}
	if r.outbox {
		err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			result := tx.Where("id = ? AND user_id = ?", id, uid).Delete(&entity.Transaction{})
			if result.Error != nil {
				return fmt.Errorf("删除 transaction 失败: %w", result.Error)
			}
			if result.RowsAffected == 0 {
				return fmt.Errorf("交易记录不存在")
			}
			return enqueueSearchDelete(tx, id, uid)
		})
		if err != nil {
			return err
		}
		return nil
	}

	result := r.db.WithContext(ctx).Where("id = ? AND user_id = ?", id, uid).Delete(&entity.Transaction{})
	if result.Error != nil {
		return fmt.Errorf("删除 transaction 失败: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("交易记录不存在")
	}
	return nil
}

func requireUUID(userID string) (string, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return "", fmt.Errorf("无效的用户 ID")
	}
	return userID, nil
}
