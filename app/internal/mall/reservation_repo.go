// reservation_repo.go 库存预留仓储（P3）：三段式库存的唯一实现。
//
// 状态机：
//
//	reserved --ConfirmStock--> confirmed（实扣 stock_qty，写 stock_log）
//	reserved --ReleaseStock--> released （只回退 locked_qty）
//	reserved --超时对账-----> expired  （同 released，仅状态不同以便排查）
//
// 幂等：
//   - Reserve 以 (order_no, sku_id) 唯一约束兜底，并发重复调用只有一次生效；
//   - Confirm / Release 只处理 status=reserved 的行，重复调用返回 alreadyApplied。
package mall

import (
	"context"
	"errors"
	"strings"
	"time"

	"app/internal/txdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"model/entity"
)

// 预留状态。
const (
	ReservationReserved  int16 = 0
	ReservationConfirmed int16 = 1
	ReservationReleased  int16 = 2
	ReservationExpired   int16 = 3
)

// ErrReservationNotFound 预留不存在（调用方应先 Reserve 再 Confirm/Release）。
var ErrReservationNotFound = errors.New("库存预留不存在")

// errDuplicateReservation 并发同单插入冲突：回滚本次库存锁后重查。
var errDuplicateReservation = errors.New("reservation already exists")

// ReservationItem 单个 SKU 的预留数量。
type ReservationItem struct {
	SKUID int64
	Qty   int
}

// ReservationRow 预留行。
type ReservationRow struct {
	ReservationID int64
	OrderNo       string
	SKUID         int64
	Qty           int
	Status        int16
	ExpiresAt     time.Time
	CreatedAt     time.Time
}

// ReservationRepository 库存预留仓储。
type ReservationRepository struct {
	db *gorm.DB
}

// NewReservationRepository 创建。
func NewReservationRepository(db *gorm.DB) *ReservationRepository {
	return &ReservationRepository{db: db}
}

// Reserve 原子占库存：任一 SKU 不足则整单回滚；重复调用返回已有预留。
func (r *ReservationRepository) Reserve(ctx context.Context, orderNo string, items []ReservationItem, expiresAt time.Time) ([]ReservationRow, bool, error) {
	fresh := false
	var rows []ReservationRow
	err := txdb.DB(ctx, r.db).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		existing, err := listReservationsTx(tx, orderNo, false)
		if err != nil {
			return err
		}
		if len(existing) > 0 {
			rows = existing
			return nil
		}
		for _, it := range items {
			res := tx.Exec(`
				UPDATE wys_mall_sku
				SET locked_qty = locked_qty + ?, updated_at = now()
				WHERE sku_id = ? AND deleted_at IS NULL AND stock_qty - locked_qty >= ?
			`, it.Qty, it.SKUID, it.Qty)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return ErrStockInsufficient
			}
		}
		for _, it := range items {
			res := tx.Exec(`
				INSERT INTO wys_mall_stock_reservation (order_no, sku_id, qty, status, expires_at)
				VALUES (?, ?, ?, ?, ?)
				ON CONFLICT (order_no, sku_id) DO NOTHING
			`, orderNo, it.SKUID, it.Qty, ReservationReserved, expiresAt)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return errDuplicateReservation
			}
		}
		fresh = true
		return nil
	})
	if errors.Is(err, errDuplicateReservation) {
		rows, err = r.Get(ctx, orderNo)
		return rows, false, err
	}
	if err != nil {
		return nil, false, err
	}
	if rows == nil {
		rows, err = r.Get(ctx, orderNo)
	}
	return rows, fresh, err
}

// Confirm 支付成功：实扣 stock_qty 并释放 locked_qty，写库存流水。
func (r *ReservationRepository) Confirm(ctx context.Context, orderNo string, operatorUserID string) (bool, error) {
	applied := false
	err := txdb.DB(ctx, r.db).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		rows, err := listReservationsTx(tx, orderNo, true)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return ErrReservationNotFound
		}
		for _, row := range rows {
			if row.Status != ReservationReserved {
				continue
			}
			applied = true
			var afterQty int
			res := tx.Raw(`
				UPDATE wys_mall_sku
				SET stock_qty = stock_qty - ?,
				    locked_qty = GREATEST(locked_qty - ?, 0),
				    updated_at = now()
				WHERE sku_id = ? AND deleted_at IS NULL AND stock_qty >= ?
				RETURNING stock_qty
			`, row.Qty, row.Qty, row.SKUID, row.Qty).Scan(&afterQty)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return ErrStockInsufficient
			}
			var owner struct {
				ProductID int64
				StoreID   int
			}
			if err := tx.Raw(`
				SELECT s.product_id, p.store_id
				FROM wys_mall_sku s
				JOIN wys_mall_product p ON p.product_id = s.product_id
				WHERE s.sku_id = ?
			`, row.SKUID).Scan(&owner).Error; err != nil {
				return err
			}
			if err := tx.Create(&entity.WysMallStockLog{
				SKUID: row.SKUID, ProductID: owner.ProductID, StoreID: owner.StoreID,
				BizType: entity.MallStockOutOrder, RefType: "order", RefID: orderNo,
				Delta: -row.Qty, BeforeQty: afterQty + row.Qty, AfterQty: afterQty,
				OperatorUserID: operatorUserID,
			}).Error; err != nil {
				return err
			}
			if err := tx.Exec(`
				UPDATE wys_mall_stock_reservation
				SET status = ?, updated_at = now()
				WHERE reservation_id = ?
			`, ReservationConfirmed, row.ReservationID).Error; err != nil {
				return err
			}
		}
		return nil
	})
	return applied, err
}

// Release 取消/超时：只回退 locked_qty，不动 stock_qty。
func (r *ReservationRepository) Release(ctx context.Context, orderNo, reason string) (bool, error) {
	return r.release(ctx, orderNo, ReservationReleased)
}

// Get 查询某订单的预留行。
func (r *ReservationRepository) Get(ctx context.Context, orderNo string) ([]ReservationRow, error) {
	return listReservationsTx(r.db.WithContext(ctx), orderNo, false)
}

// ExpirePending 对账：释放已过期未确认的预留，返回处理的订单数。
//
// 已支付/已履约的订单不参与过期释放：渠道回调可能晚于 TTL，若先释放再确认，
// Confirm 找不到可扣的预留，就会「收了钱不扣库存」（超卖）。这类单走 Reconcile 确认。
func (r *ReservationRepository) ExpirePending(ctx context.Context, now time.Time, limit int) (int, error) {
	if limit <= 0 {
		limit = 200
	}
	var orderNos []string
	if err := r.db.WithContext(ctx).Raw(`
		SELECT DISTINCT res.order_no
		FROM wys_mall_stock_reservation res
		WHERE res.status = ? AND res.expires_at < ?
		  AND NOT EXISTS (
		    SELECT 1 FROM wys_mall_order o
		    WHERE o.idempotency_key = res.order_no AND o.status IN (?, ?)
		  )
		LIMIT ?
	`, ReservationReserved, now, entity.MallOrderPaid, entity.MallOrderFulfilled, limit).Scan(&orderNos).Error; err != nil {
		return 0, err
	}
	done := 0
	for _, orderNo := range orderNos {
		if _, err := r.release(ctx, orderNo, ReservationExpired); err != nil {
			return done, err
		}
		done++
	}
	return done, nil
}

// Reconcile 对账已落定的订单，补齐「钱变了、库存没跟上」的预留：
//   - 已支付/已履约但预留仍 reserved → Confirm（核销后确认失败、进程崩溃）；
//   - 已取消/已关闭但预留仍 reserved → Release（取消后释放失败）。
//
// 返回补确认与补释放的订单数；单个订单失败即返回，下一分钟继续重试（两动作都幂等）。
func (r *ReservationRepository) Reconcile(ctx context.Context, limit int) (confirmed, released int, err error) {
	if limit <= 0 {
		limit = 200
	}
	keys, err := r.pendingReservationKeys(ctx, limit, entity.MallOrderPaid, entity.MallOrderFulfilled)
	if err != nil {
		return 0, 0, err
	}
	for _, key := range keys {
		applied, cErr := r.Confirm(ctx, key, "system:reconciler")
		if cErr != nil {
			return confirmed, released, cErr
		}
		if applied {
			confirmed++
		}
	}
	keys, err = r.pendingReservationKeys(ctx, limit, entity.MallOrderCancelled, entity.MallOrderClosed)
	if err != nil {
		return confirmed, released, err
	}
	for _, key := range keys {
		applied, rErr := r.release(ctx, key, ReservationReleased)
		if rErr != nil {
			return confirmed, released, rErr
		}
		if applied {
			released++
		}
	}
	return confirmed, released, nil
}

// pendingReservationKeys 找出「订单已是给定状态、预留却仍是 reserved」的幂等键。
// 预留表的 order_no 就是下单时的 idempotency_key（见 catalog.proto ReserveAndQuote）。
func (r *ReservationRepository) pendingReservationKeys(ctx context.Context, limit int, statuses ...int16) ([]string, error) {
	if len(statuses) == 0 {
		return nil, nil
	}
	// 手写占位符：Raw 里 IN ? 对 []int16 不做切片展开，会拼出非法 SQL。
	marks := strings.TrimSuffix(strings.Repeat("?,", len(statuses)), ",")
	args := make([]any, 0, len(statuses)+2)
	args = append(args, ReservationReserved)
	for _, st := range statuses {
		args = append(args, st)
	}
	args = append(args, limit)
	var keys []string
	err := r.db.WithContext(ctx).Raw(`
		SELECT DISTINCT o.idempotency_key
		FROM wys_mall_order o
		JOIN wys_mall_stock_reservation res ON res.order_no = o.idempotency_key
		WHERE res.status = ? AND o.status IN (`+marks+`)
		LIMIT ?
	`, args...).Scan(&keys).Error
	return keys, err
}

func (r *ReservationRepository) release(ctx context.Context, orderNo string, toStatus int16) (bool, error) {
	applied := false
	err := txdb.DB(ctx, r.db).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		rows, err := listReservationsTx(tx, orderNo, true)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return ErrReservationNotFound
		}
		for _, row := range rows {
			if row.Status != ReservationReserved {
				continue
			}
			applied = true
			if err := tx.Exec(`
				UPDATE wys_mall_sku
				SET locked_qty = GREATEST(locked_qty - ?, 0), updated_at = now()
				WHERE sku_id = ?
			`, row.Qty, row.SKUID).Error; err != nil {
				return err
			}
			if err := tx.Exec(`
				UPDATE wys_mall_stock_reservation
				SET status = ?, updated_at = now()
				WHERE reservation_id = ?
			`, toStatus, row.ReservationID).Error; err != nil {
				return err
			}
		}
		return nil
	})
	return applied, err
}

func listReservationsTx(tx *gorm.DB, orderNo string, forUpdate bool) ([]ReservationRow, error) {
	q := tx.Table("wys_mall_stock_reservation").
		Select("reservation_id, order_no, sku_id, qty, status, expires_at, created_at").
		Where("order_no = ?", orderNo).
		Order("sku_id")
	if forUpdate {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var rows []ReservationRow
	if err := q.Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}
