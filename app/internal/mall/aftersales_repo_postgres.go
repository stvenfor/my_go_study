// aftersales_repo_postgres.go 售后链路的 Postgres 实现。
package mall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"app/internal/txdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"model/entity"
)

// ResolveReturnPolicy 按 子类目 → 父类目 → 门店兜底 取第一条命中；全无命中返回 (nil,nil)。
func (r *PostgresRepository) ResolveReturnPolicy(ctx context.Context, storeID int, categoryID *int64) (*entity.WysMallReturnPolicy, error) {
	db := txdb.DB(ctx, r.db).WithContext(ctx)
	if storeID <= 0 {
		return nil, nil
	}
	if categoryID != nil && *categoryID > 0 {
		ids := []int64{*categoryID}
		var cat entity.WysMallCategory
		err := db.Where("category_id = ? AND deleted_at IS NULL", *categoryID).First(&cat).Error
		if err == nil && cat.ParentID != nil && *cat.ParentID > 0 {
			ids = append(ids, *cat.ParentID)
		} else if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		for _, id := range ids {
			var p entity.WysMallReturnPolicy
			err := db.Where("store_id = ? AND category_id = ? AND deleted_at IS NULL", storeID, id).First(&p).Error
			if err == nil {
				return &p, nil
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, err
			}
		}
	}
	var fallback entity.WysMallReturnPolicy
	err := db.Where("store_id = ? AND category_id = 0 AND deleted_at IS NULL", storeID).First(&fallback).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &fallback, nil
}

func (r *PostgresRepository) UpsertReturnPolicy(ctx context.Context, p *entity.WysMallReturnPolicy) error {
	if p == nil {
		return ErrNotFound
	}
	return txdb.DB(ctx, r.db).WithContext(ctx).Exec(`
		INSERT INTO wys_mall_return_policy (store_id, category_id, returnable, window_days, restock_on_refund, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, now(), now())
		ON CONFLICT (store_id, category_id) WHERE deleted_at IS NULL
		DO UPDATE SET returnable = EXCLUDED.returnable,
		              window_days = EXCLUDED.window_days,
		              restock_on_refund = EXCLUDED.restock_on_refund,
		              updated_at = now()
	`, p.StoreID, p.CategoryID, p.Returnable, p.WindowDays, p.RestockOnRefund).Error
}

func (r *PostgresRepository) ListReturnPolicies(ctx context.Context, storeID int) ([]entity.WysMallReturnPolicy, error) {
	var rows []entity.WysMallReturnPolicy
	err := txdb.DB(ctx, r.db).WithContext(ctx).
		Where("store_id = ? AND deleted_at IS NULL", storeID).
		Order("category_id").Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) CreateShipment(ctx context.Context, sh *entity.WysMallShipment) error {
	if len(sh.Items) == 0 {
		sh.Items = json.RawMessage(`[]`)
	}
	return txdb.DB(ctx, r.db).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var order entity.WysMallOrder
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("order_id = ?", sh.OrderID).First(&order).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if order.StoreID != sh.StoreID {
			return ErrForbidden
		}
		if order.Status != entity.MallOrderPaid && order.Status != entity.MallOrderFulfilled {
			return ErrOrderNotPayable
		}
		if err := tx.Create(sh).Error; err != nil {
			return err
		}
		if order.Status == entity.MallOrderPaid {
			from := entity.MallOrderPaid
			if err := tx.Model(&entity.WysMallOrder{}).
				Where("order_id = ? AND status = ?", order.OrderID, entity.MallOrderPaid).
				Updates(map[string]interface{}{"status": entity.MallOrderFulfilled, "updated_at": time.Now()}).Error; err != nil {
				return err
			}
			if err := tx.Create(&entity.WysMallOrderLog{
				OrderID: order.OrderID, FromStatus: &from, ToStatus: entity.MallOrderFulfilled,
				ActorUserID: sh.OperatorUserID,
			}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *PostgresRepository) GetShipment(ctx context.Context, shipmentID int64) (*entity.WysMallShipment, error) {
	var sh entity.WysMallShipment
	err := txdb.DB(ctx, r.db).WithContext(ctx).
		Where("shipment_id = ? AND deleted_at IS NULL", shipmentID).First(&sh).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &sh, nil
}

func (r *PostgresRepository) ListShipmentsByOrder(ctx context.Context, orderID int64) ([]entity.WysMallShipment, error) {
	var rows []entity.WysMallShipment
	err := txdb.DB(ctx, r.db).WithContext(ctx).
		Where("order_id = ? AND deleted_at IS NULL", orderID).
		Order("shipment_id").Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) MarkShipmentReceived(ctx context.Context, shipmentID int64, storeID int) (*entity.WysMallShipment, error) {
	var out entity.WysMallShipment
	err := txdb.DB(ctx, r.db).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var sh entity.WysMallShipment
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("shipment_id = ? AND deleted_at IS NULL", shipmentID).First(&sh).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if sh.StoreID != storeID {
			return ErrForbidden
		}
		if sh.Status != entity.MallShipmentShipped {
			return ErrShipmentStateInvalid
		}
		now := time.Now()
		if err := tx.Model(&entity.WysMallShipment{}).
			Where("shipment_id = ? AND status = ?", shipmentID, entity.MallShipmentShipped).
			Updates(map[string]interface{}{
				"status": entity.MallShipmentReceived, "received_at": now, "updated_at": now,
			}).Error; err != nil {
			return err
		}
		if err := tx.Where("shipment_id = ?", shipmentID).First(&out).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (r *PostgresRepository) CreateReturn(ctx context.Context, ret *entity.WysMallReturn, items []entity.WysMallReturnItem) error {
	if ret.Evidence == nil {
		ret.Evidence = json.RawMessage(`[]`)
	}
	return txdb.DB(ctx, r.db).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var order entity.WysMallOrder
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("order_id = ?", ret.OrderID).First(&order).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if order.BuyerUserID != ret.BuyerUserID || order.StoreID != ret.StoreID {
			return ErrForbidden
		}
		if order.Status != entity.MallOrderPaid && order.Status != entity.MallOrderFulfilled {
			return ErrReturnNotAllowed
		}
		if err := tx.Create(ret).Error; err != nil {
			if strings.Contains(err.Error(), "uq_wys_mall_return_active_order") {
				return ErrReturnActiveExists
			}
			return err
		}
		for i := range items {
			items[i].ReturnID = ret.ReturnID
			if items[i].RefundAmount == "" {
				items[i].RefundAmount = "0.00"
			}
		}
		if len(items) > 0 {
			if err := tx.Create(&items).Error; err != nil {
				return err
			}
		}
		to := entity.MallReturnPending
		if err := tx.Create(&entity.WysMallReturnLog{
			ReturnID: ret.ReturnID, ToStatus: to, ActorUserID: ret.BuyerUserID, Note: "buyer_apply",
		}).Error; err != nil {
			return err
		}
		return tx.Create(&entity.WysMallAuditLog{
			ActorUserID: ret.BuyerUserID, Action: "return.apply", TargetType: "return",
			TargetID: fmt.Sprintf("%d", ret.ReturnID),
			Detail:   json.RawMessage(fmt.Sprintf(`{"order_id":%d,"type":%d}`, ret.OrderID, ret.Type)),
		}).Error
	})
}

func (r *PostgresRepository) GetReturn(ctx context.Context, returnID int64) (*entity.WysMallReturn, error) {
	var ret entity.WysMallReturn
	err := txdb.DB(ctx, r.db).WithContext(ctx).
		Where("return_id = ? AND deleted_at IS NULL", returnID).First(&ret).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &ret, nil
}

func (r *PostgresRepository) LockReturn(ctx context.Context, returnID int64) (*entity.WysMallReturn, error) {
	var ret entity.WysMallReturn
	err := txdb.DB(ctx, r.db).WithContext(ctx).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("return_id = ? AND deleted_at IS NULL", returnID).First(&ret).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &ret, nil
}

func (r *PostgresRepository) ListReturnsByBuyer(ctx context.Context, buyerUserID string, statuses []int16, offset, limit int) ([]entity.WysMallReturn, int64, error) {
	q := txdb.DB(ctx, r.db).WithContext(ctx).Model(&entity.WysMallReturn{}).
		Where("buyer_user_id = ? AND deleted_at IS NULL", buyerUserID)
	if len(statuses) > 0 {
		q = q.Where("status IN ?", statuses)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []entity.WysMallReturn
	err := q.Order("created_at DESC, return_id DESC").Offset(offset).Limit(limit).Find(&rows).Error
	return rows, total, err
}

func (r *PostgresRepository) ListReturnsByStore(ctx context.Context, storeID int, statuses []int16, offset, limit int) ([]entity.WysMallReturn, int64, error) {
	q := txdb.DB(ctx, r.db).WithContext(ctx).Model(&entity.WysMallReturn{}).
		Where("store_id = ? AND deleted_at IS NULL", storeID)
	if len(statuses) > 0 {
		q = q.Where("status IN ?", statuses)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []entity.WysMallReturn
	err := q.Order("created_at DESC, return_id DESC").Offset(offset).Limit(limit).Find(&rows).Error
	return rows, total, err
}

func (r *PostgresRepository) ListReturnItems(ctx context.Context, returnID int64) ([]entity.WysMallReturnItem, error) {
	var rows []entity.WysMallReturnItem
	err := txdb.DB(ctx, r.db).WithContext(ctx).
		Where("return_id = ?", returnID).Order("return_item_id").Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) ListReturnItemsByOrder(ctx context.Context, orderID int64) ([]entity.WysMallReturnItem, error) {
	var rows []entity.WysMallReturnItem
	err := txdb.DB(ctx, r.db).WithContext(ctx).Raw(`
		SELECT ri.* FROM wys_mall_return_item ri
		JOIN wys_mall_return r ON r.return_id = ri.return_id
		WHERE r.order_id = ? AND r.deleted_at IS NULL
		ORDER BY ri.return_item_id
	`, orderID).Scan(&rows).Error
	return rows, err
}

func (r *PostgresRepository) ListActiveReturnsByOrder(ctx context.Context, orderID int64) ([]entity.WysMallReturn, error) {
	var rows []entity.WysMallReturn
	err := txdb.DB(ctx, r.db).WithContext(ctx).
		Where("order_id = ? AND status IN ? AND deleted_at IS NULL", orderID,
			[]int16{entity.MallReturnPending, entity.MallReturnApproved, entity.MallReturnShippedBack, entity.MallReturnReceived}).
		Order("return_id").Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) SetReturnStatus(ctx context.Context, returnID int64, from, to int16, actor, note string, patch map[string]interface{}) error {
	return txdb.DB(ctx, r.db).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		updates := map[string]interface{}{"status": to, "updated_at": time.Now()}
		for k, v := range patch {
			updates[k] = v
		}
		res := tx.Model(&entity.WysMallReturn{}).
			Where("return_id = ? AND status = ? AND deleted_at IS NULL", returnID, from).
			Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrReturnStateInvalid
		}
		fromCopy := from
		return tx.Create(&entity.WysMallReturnLog{
			ReturnID: returnID, FromStatus: &fromCopy, ToStatus: to, ActorUserID: actor, Note: note,
		}).Error
	})
}

func (r *PostgresRepository) AddReturnLog(ctx context.Context, returnID int64, from *int16, to int16, actor, note string) error {
	return txdb.DB(ctx, r.db).WithContext(ctx).Create(&entity.WysMallReturnLog{
		ReturnID: returnID, FromStatus: from, ToStatus: to, ActorUserID: actor, Note: note,
	}).Error
}

func (r *PostgresRepository) CreateRefundIfAbsent(ctx context.Context, rf *entity.WysMallRefund) (bool, error) {
	if rf.ChannelPayload == nil {
		rf.ChannelPayload = json.RawMessage(`{}`)
	}
	db := txdb.DB(ctx, r.db).WithContext(ctx)
	if rf.OutRefundNo != "" {
		var existing int64
		if err := db.Raw(
			`SELECT refund_id FROM wys_mall_refund WHERE payment_channel = ? AND out_refund_no = ? LIMIT 1`,
			rf.PaymentChannel, rf.OutRefundNo,
		).Scan(&existing).Error; err != nil {
			return false, err
		}
		if existing > 0 {
			rf.RefundID = existing
			return false, nil
		}
	}
	var id int64
	err := db.Raw(`
		INSERT INTO wys_mall_refund
			(refund_no, payment_id, order_id, return_id, user_id, payment_channel, amount, points,
			 status, out_refund_no, channel_refund_no, channel_payload, reason, operator_user_id, succeeded_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, now(), now())
		RETURNING refund_id
	`, rf.RefundNo, rf.PaymentID, rf.OrderID, rf.ReturnID, rf.UserID, rf.PaymentChannel,
		rf.Amount, rf.Points, rf.Status, rf.OutRefundNo, rf.ChannelRefundNo,
		string(rf.ChannelPayload), rf.Reason, rf.OperatorUserID, rf.SucceededAt).Scan(&id).Error
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") || strings.Contains(err.Error(), "uq_wys_mall_refund") {
			return false, nil
		}
		return false, err
	}
	rf.RefundID = id
	return id > 0, nil
}

func (r *PostgresRepository) ListRefundsByOrder(ctx context.Context, orderID int64) ([]entity.WysMallRefund, error) {
	var rows []entity.WysMallRefund
	err := txdb.DB(ctx, r.db).WithContext(ctx).
		Where("order_id = ?", orderID).Order("refund_id").Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) ListRefundsByReturn(ctx context.Context, returnID int64) ([]entity.WysMallRefund, error) {
	var rows []entity.WysMallRefund
	err := txdb.DB(ctx, r.db).WithContext(ctx).
		Where("return_id = ?", returnID).Order("refund_id").Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) AddPaymentRefunded(ctx context.Context, paymentID int64, amountFen int64) error {
	if paymentID <= 0 || amountFen <= 0 {
		return nil
	}
	yuan := entity.FormatFenToYuan(amountFen)
	res := txdb.DB(ctx, r.db).WithContext(ctx).Exec(`
		UPDATE wys_mall_payment
		SET refunded_amount = refunded_amount + ?, updated_at = now()
		WHERE payment_id = ? AND refunded_amount + ? <= amount
	`, yuan, paymentID, yuan)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrRefundUnavailable
	}
	return nil
}

func (r *PostgresRepository) ListOrdersByStore(ctx context.Context, storeID int, statuses []int16, offset, limit int) ([]entity.WysMallOrder, int64, error) {
	q := txdb.DB(ctx, r.db).WithContext(ctx).Model(&entity.WysMallOrder{}).Where("store_id = ?", storeID)
	if len(statuses) > 0 {
		q = q.Where("status IN ?", statuses)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []entity.WysMallOrder
	err := q.Order("created_at DESC, order_id DESC").Offset(offset).Limit(limit).Find(&rows).Error
	return rows, total, err
}

func (r *PostgresRepository) ListProductsByStore(ctx context.Context, storeID int, offset, limit int) ([]entity.WysMallProduct, int64, error) {
	q := txdb.DB(ctx, r.db).WithContext(ctx).Model(&entity.WysMallProduct{}).
		Where("store_id = ? AND deleted_at IS NULL", storeID)
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []entity.WysMallProduct
	err := q.Order("product_id DESC").Offset(offset).Limit(limit).Find(&rows).Error
	return rows, total, err
}

func (r *PostgresRepository) ListAllSKUsByProduct(ctx context.Context, productID int64) ([]entity.WysMallSKU, error) {
	var rows []entity.WysMallSKU
	err := txdb.DB(ctx, r.db).WithContext(ctx).
		Where("product_id = ? AND deleted_at IS NULL", productID).
		Order("sku_id").Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) UpdateProduct(ctx context.Context, productID int64, patch map[string]interface{}) error {
	if len(patch) == 0 {
		return nil
	}
	patch["updated_at"] = time.Now()
	res := txdb.DB(ctx, r.db).WithContext(ctx).Model(&entity.WysMallProduct{}).
		Where("product_id = ? AND deleted_at IS NULL", productID).Updates(patch)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *PostgresRepository) SoftDeleteProduct(ctx context.Context, productID int64) error {
	return txdb.DB(ctx, r.db).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now()
		res := tx.Model(&entity.WysMallProduct{}).
			Where("product_id = ? AND deleted_at IS NULL", productID).
			Updates(map[string]interface{}{"deleted_at": now, "updated_at": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrNotFound
		}
		return tx.Model(&entity.WysMallSKU{}).
			Where("product_id = ? AND deleted_at IS NULL", productID).
			Updates(map[string]interface{}{"deleted_at": now, "updated_at": now}).Error
	})
}

func (r *PostgresRepository) UpdateSKU(ctx context.Context, skuID int64, patch map[string]interface{}) error {
	if len(patch) == 0 {
		return nil
	}
	patch["updated_at"] = time.Now()
	res := txdb.DB(ctx, r.db).WithContext(ctx).Model(&entity.WysMallSKU{}).
		Where("sku_id = ? AND deleted_at IS NULL", skuID).Updates(patch)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *PostgresRepository) SoftDeleteSKU(ctx context.Context, skuID int64) error {
	res := txdb.DB(ctx, r.db).WithContext(ctx).Model(&entity.WysMallSKU{}).
		Where("sku_id = ? AND deleted_at IS NULL", skuID).
		Updates(map[string]interface{}{"deleted_at": time.Now(), "updated_at": time.Now()})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *PostgresRepository) AddStockLog(ctx context.Context, l *entity.WysMallStockLog) error {
	if l == nil {
		return nil
	}
	return txdb.DB(ctx, r.db).WithContext(ctx).Create(l).Error
}

func (r *PostgresRepository) ListReturnsByOrder(ctx context.Context, orderID int64) ([]entity.WysMallReturn, error) {
	var rows []entity.WysMallReturn
	err := txdb.DB(ctx, r.db).WithContext(ctx).
		Where("order_id = ? AND deleted_at IS NULL", orderID).
		Order("return_id").Find(&rows).Error
	return rows, err
}

// GetProductCategory 只取类目，软删商品也照查：退货政策不能因商品下架而消失。
func (r *PostgresRepository) GetProductCategory(ctx context.Context, productID int64) (*int64, error) {
	var row struct {
		CategoryID *int64
	}
	err := txdb.DB(ctx, r.db).WithContext(ctx).Raw(
		`SELECT category_id FROM wys_mall_product WHERE product_id = ?`, productID,
	).Scan(&row).Error
	if err != nil {
		return nil, err
	}
	return row.CategoryID, nil
}

func (r *PostgresRepository) GetCategory(ctx context.Context, categoryID int64) (*entity.WysMallCategory, error) {
	var c entity.WysMallCategory
	err := txdb.DB(ctx, r.db).WithContext(ctx).
		Where("category_id = ? AND deleted_at IS NULL", categoryID).First(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (r *PostgresRepository) AddOrderItemReturnedQty(ctx context.Context, itemID int64, qty int) error {
	res := txdb.DB(ctx, r.db).WithContext(ctx).Exec(`
		UPDATE wys_mall_order_item
		SET returned_qty = returned_qty + ?
		WHERE item_id = ? AND returned_qty + ? <= qty
	`, qty, itemID, qty)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrReturnQtyExceeded
	}
	return nil
}

func (r *PostgresRepository) CloseOrderIfFullyReturned(ctx context.Context, orderID int64, actor string) (bool, error) {
	var closed bool
	err := txdb.DB(ctx, r.db).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Exec(`
			UPDATE wys_mall_order o
			SET status = ?, updated_at = now()
			WHERE o.order_id = ? AND o.status IN (?, ?)
			  AND NOT EXISTS (
			    SELECT 1 FROM wys_mall_order_item i
			    WHERE i.order_id = o.order_id AND i.returned_qty < i.qty
			  )
		`, entity.MallOrderClosed, orderID, entity.MallOrderPaid, entity.MallOrderFulfilled)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
		closed = true
		from := entity.MallOrderFulfilled
		return tx.Create(&entity.WysMallOrderLog{
			OrderID: orderID, FromStatus: &from, ToStatus: entity.MallOrderClosed, ActorUserID: actor,
		}).Error
	})
	return closed, err
}

// RestockSKU 行锁内回补库存并返回前后值，供流水记录使用。
func (r *PostgresRepository) RestockSKU(ctx context.Context, skuID int64, qty int) (int, int, error) {
	var before, after int
	err := txdb.DB(ctx, r.db).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var sku entity.WysMallSKU
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("sku_id = ?", skuID).First(&sku).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		before = sku.StockQty
		if err := tx.Exec(`
			UPDATE wys_mall_sku SET stock_qty = stock_qty + ?, updated_at = now()
			WHERE sku_id = ?
		`, qty, skuID).Error; err != nil {
			return err
		}
		after = before + qty
		return nil
	})
	return before, after, err
}
