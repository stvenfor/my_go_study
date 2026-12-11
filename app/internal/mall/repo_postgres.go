package mall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"app/internal/txdb"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"model/entity"
)

// PostgresRepository 商城 Postgres 实现。
type PostgresRepository struct {
	db *gorm.DB
}

// NewPostgresRepository 创建。
func NewPostgresRepository(db *gorm.DB) *PostgresRepository {
	return &PostgresRepository{db: db}
}

func (r *PostgresRepository) CreateProduct(ctx context.Context, p *entity.WysMallProduct) error {
	return r.db.WithContext(ctx).Create(p).Error
}

func (r *PostgresRepository) CreateSKU(ctx context.Context, sku *entity.WysMallSKU) error {
	if len(sku.Specs) == 0 {
		sku.Specs = json.RawMessage(`{}`)
	}
	return r.db.WithContext(ctx).Create(sku).Error
}

func (r *PostgresRepository) AddVirtualCodes(ctx context.Context, skuID int64, codes []string) error {
	rows := make([]entity.WysMallVirtualCode, 0, len(codes))
	for _, c := range codes {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		rows = append(rows, entity.WysMallVirtualCode{
			SKUID:  skuID,
			Code:   c,
			Status: entity.MallCodeUnused,
		})
	}
	if len(rows) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).Create(&rows).Error
}

func (r *PostgresRepository) GetProduct(ctx context.Context, productID int64) (*entity.WysMallProduct, error) {
	var p entity.WysMallProduct
	err := r.db.WithContext(ctx).Where("product_id = ? AND deleted_at IS NULL", productID).First(&p).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (r *PostgresRepository) ListOnShelfSKUs(ctx context.Context, productID int64) ([]entity.WysMallSKU, error) {
	var skus []entity.WysMallSKU
	err := r.db.WithContext(ctx).
		Where("product_id = ? AND status = ? AND deleted_at IS NULL", productID, entity.MallSKUOn).
		Order("sku_id").
		Find(&skus).Error
	return skus, err
}

func (r *PostgresRepository) GetSKU(ctx context.Context, skuID int64) (*entity.WysMallSKU, error) {
	var s entity.WysMallSKU
	err := r.db.WithContext(ctx).Where("sku_id = ? AND deleted_at IS NULL", skuID).First(&s).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func (r *PostgresRepository) ListShelfItems(ctx context.Context, storeID, offset, limit int) ([]entity.MallShelfItem, int64, error) {
	if limit <= 0 {
		limit = 10
	}
	if offset < 0 {
		offset = 0
	}
	var total int64
	countSQL := `
		SELECT COUNT(*)
		FROM wys_mall_product p
		WHERE p.store_id = ?
		  AND p.status = ?
		  AND p.deleted_at IS NULL
		  AND EXISTS (
		    SELECT 1 FROM wys_mall_sku s
		    WHERE s.product_id = p.product_id AND s.status = ? AND s.deleted_at IS NULL
		  )`
	if err := r.db.WithContext(ctx).Raw(countSQL, storeID, entity.MallProductOnShelf, entity.MallSKUOn).Scan(&total).Error; err != nil {
		return nil, 0, err
	}

	type row struct {
		ProductID   int64   `gorm:"column:product_id"`
		SKUID       int64   `gorm:"column:sku_id"`
		Title       string  `gorm:"column:title"`
		CoverURL    *string `gorm:"column:cover_url"`
		CoverAspect float64 `gorm:"column:cover_aspect"`
		Kind        int16   `gorm:"column:kind"`
		Price       string  `gorm:"column:price"`
		PricePoints int64   `gorm:"column:price_points"`
		SKUTitle    string  `gorm:"column:sku_title"`
	}
	var rows []row
	listSQL := `
		SELECT p.product_id, s.sku_id, p.title, p.cover_url, p.cover_aspect, p.kind,
		       s.price::text AS price, COALESCE(s.price_points, 0) AS price_points, s.title AS sku_title
		FROM wys_mall_product p
		INNER JOIN LATERAL (
		  SELECT sku_id, price, price_points, title
		  FROM wys_mall_sku
		  WHERE product_id = p.product_id AND status = ? AND deleted_at IS NULL
		  ORDER BY sku_id
		  LIMIT 1
		) s ON true
		WHERE p.store_id = ? AND p.status = ? AND p.deleted_at IS NULL
		ORDER BY p.product_id
		LIMIT ? OFFSET ?`
	if err := r.db.WithContext(ctx).Raw(
		listSQL,
		entity.MallSKUOn, storeID, entity.MallProductOnShelf, limit, offset,
	).Scan(&rows).Error; err != nil {
		return nil, 0, err
	}

	out := make([]entity.MallShelfItem, 0, len(rows))
	for _, rw := range rows {
		cover := ""
		if rw.CoverURL != nil {
			cover = *rw.CoverURL
		}
		aspect := rw.CoverAspect
		if aspect < 0.5 {
			aspect = 1
		}
		subtitle := rw.SKUTitle
		if subtitle == "" {
			if rw.Kind == entity.MallKindVirtual {
				subtitle = "虚拟商品"
			} else {
				subtitle = "实体发货"
			}
		}
		out = append(out, entity.MallShelfItem{
			ProductID:   rw.ProductID,
			SKUID:       rw.SKUID,
			Title:       rw.Title,
			CoverURL:    cover,
			CoverAspect: aspect,
			Kind:        rw.Kind,
			Price:       rw.Price,
			PricePoints: rw.PricePoints,
			PaymentMode: entity.MallSKUPaymentMode(rw.Price, rw.PricePoints),
			Subtitle:    subtitle,
		})
	}
	return out, total, nil
}

func (r *PostgresRepository) UpsertCartItem(ctx context.Context, item *entity.WysMallCartItem) error {
	item.UpdatedAt = time.Now()
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "sku_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"qty", "updated_at"}),
	}).Create(item).Error
}

func (r *PostgresRepository) ListCart(ctx context.Context, userID string) ([]entity.WysMallCartItem, error) {
	var items []entity.WysMallCartItem
	err := r.db.WithContext(ctx).Where("user_id = ?", userID).Order("sku_id").Find(&items).Error
	return items, err
}

func (r *PostgresRepository) ClearCartSKUs(ctx context.Context, userID string, skuIDs []int64) error {
	if len(skuIDs) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).Where("user_id = ? AND sku_id IN ?", userID, skuIDs).Delete(&entity.WysMallCartItem{}).Error
}

func (r *PostgresRepository) FindOrderByIdempotency(ctx context.Context, buyerUserID, key string) (*entity.WysMallOrder, error) {
	var o entity.WysMallOrder
	err := r.db.WithContext(ctx).Where("buyer_user_id = ? AND idempotency_key = ?", buyerUserID, key).First(&o).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &o, nil
}

func (r *PostgresRepository) CreateOrder(ctx context.Context, order *entity.WysMallOrder, items []entity.WysMallOrderItem, lockStock bool) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(order).Error; err != nil {
			return err
		}
		for i := range items {
			items[i].OrderID = order.OrderID
			if len(items[i].Specs) == 0 {
				items[i].Specs = json.RawMessage(`{}`)
			}
		}
		if err := tx.Create(&items).Error; err != nil {
			return err
		}
		// ma-9：下单即预占实体库存，可售 = stock_qty - locked_qty。
		// 预占失败整单回滚，不再依赖服务层「先查后写」的非原子预检。
		// full 模式（lockStock=false）库存已由 catalog 预留，跳过避免双锁。
		if lockStock {
			for _, it := range items {
				if it.Kind != entity.MallKindPhysical {
					continue
				}
				res := tx.Exec(`
					UPDATE wys_mall_sku
					SET locked_qty = locked_qty + ?, updated_at = now()
					WHERE sku_id = ? AND deleted_at IS NULL AND status = ?
					  AND stock_qty - locked_qty >= ?
				`, it.Qty, it.SKUID, entity.MallSKUOn, it.Qty)
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected == 0 {
					return ErrStockInsufficient
				}
			}
		}
		from := (*int16)(nil)
		log := entity.WysMallOrderLog{
			OrderID:     order.OrderID,
			FromStatus:  from,
			ToStatus:    entity.MallOrderUnpaid,
			ActorUserID: order.BuyerUserID,
		}
		return tx.Create(&log).Error
	})
}

func (r *PostgresRepository) GetOrder(ctx context.Context, orderID int64) (*entity.WysMallOrder, error) {
	var o entity.WysMallOrder
	err := r.db.WithContext(ctx).Where("order_id = ?", orderID).First(&o).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &o, nil
}

func (r *PostgresRepository) ListOrdersByBuyer(ctx context.Context, buyerUserID string, statuses []int16, offset, limit int) ([]entity.WysMallOrder, int64, error) {
	q := r.db.WithContext(ctx).Model(&entity.WysMallOrder{}).Where("buyer_user_id = ?", buyerUserID)
	if len(statuses) > 0 {
		q = q.Where("status IN ?", statuses)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var orders []entity.WysMallOrder
	err := q.Order("created_at DESC, order_id DESC").Offset(offset).Limit(limit).Find(&orders).Error
	return orders, total, err
}

func (r *PostgresRepository) ListOrderItems(ctx context.Context, orderID int64) ([]entity.WysMallOrderItem, error) {
	var items []entity.WysMallOrderItem
	err := txdb.DB(ctx, r.db).WithContext(ctx).Where("order_id = ?", orderID).Order("item_id").Find(&items).Error
	return items, err
}

func (r *PostgresRepository) ListOrderItemsByOrderIDs(ctx context.Context, orderIDs []int64) ([]entity.WysMallOrderItem, error) {
	if len(orderIDs) == 0 {
		return nil, nil
	}
	var items []entity.WysMallOrderItem
	err := r.db.WithContext(ctx).Where("order_id IN ?", orderIDs).Order("order_id, item_id").Find(&items).Error
	return items, err
}

func (r *PostgresRepository) ListPayments(ctx context.Context, orderID int64) ([]entity.WysMallPayment, error) {
	var rows []entity.WysMallPayment
	err := txdb.DB(ctx, r.db).WithContext(ctx).Where("order_id = ?", orderID).Order("payment_id").Find(&rows).Error
	return rows, err
}

func (r *PostgresRepository) PayOrderLocal(ctx context.Context, orderID int64, buyerUserID string, channel int16, channelTradeNo string, deductStock bool) (*entity.MallOrderDetail, error) {
	var detail entity.MallOrderDetail
	err := txdb.DB(ctx, r.db).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var order entity.WysMallOrder
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("order_id = ? AND buyer_user_id = ?", orderID, buyerUserID).
			First(&order).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if order.Status == entity.MallOrderPaid || order.Status == entity.MallOrderFulfilled {
			items, err := listOrderItemsTx(tx, orderID)
			if err != nil {
				return err
			}
			pays, err := listPaymentsTx(tx, orderID)
			if err != nil {
				return err
			}
			detail = entity.MallOrderDetail{Order: order, Items: items, Payments: pays}
			return nil
		}
		if order.Status != entity.MallOrderUnpaid {
			return ErrOrderNotPayable
		}

		items, err := listOrderItemsTx(tx, orderID)
		if err != nil {
			return err
		}

		now := time.Now()
		for _, it := range items {
			if it.Kind == entity.MallKindPhysical {
				// full 模式：实体库存由 catalog.ConfirmStock 在订单落定后扣减，这里跳过。
				if !deductStock {
					continue
				}
				// 支付成功：实物从 stock_qty 实扣，同时释放下单时的 locked_qty。
				// GREATEST 兼容 ma-9 之前创建、未预占的存量订单。
				var afterQty int
				res := tx.Raw(`
					UPDATE wys_mall_sku
					SET stock_qty = stock_qty - ?,
					    locked_qty = GREATEST(locked_qty - ?, 0),
					    updated_at = now()
					WHERE sku_id = ? AND deleted_at IS NULL AND stock_qty >= ?
					RETURNING stock_qty
				`, it.Qty, it.Qty, it.SKUID, it.Qty).Scan(&afterQty)
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected == 0 {
					return ErrStockInsufficient
				}
				if err := tx.Create(&entity.WysMallStockLog{
					SKUID: it.SKUID, ProductID: it.ProductID, StoreID: order.StoreID,
					BizType: entity.MallStockOutOrder, RefType: "order", RefID: order.OrderNo,
					Delta: -it.Qty, BeforeQty: afterQty + it.Qty, AfterQty: afterQty,
					OperatorUserID: buyerUserID,
				}).Error; err != nil {
					return err
				}
			} else if it.Kind == entity.MallKindVirtual {
				var sku entity.WysMallSKU
				if err := tx.Where("sku_id = ? AND deleted_at IS NULL", it.SKUID).First(&sku).Error; err != nil {
					return err
				}
				if sku.DeliverType == nil {
					return ErrInvalidKind
				}
				switch *sku.DeliverType {
				case entity.MallDeliverContentURL:
					if sku.ContentURL == nil || strings.TrimSpace(*sku.ContentURL) == "" {
						return ErrInvalidKind
					}
					url := *sku.ContentURL
					if err := tx.Model(&entity.WysMallOrderItem{}).
						Where("item_id = ?", it.ItemID).
						Update("content_url", url).Error; err != nil {
						return err
					}
				case entity.MallDeliverRedeemCode:
					var codes []entity.WysMallVirtualCode
					if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
						Where("sku_id = ? AND status = ?", it.SKUID, entity.MallCodeUnused).
						Order("code_id").
						Limit(it.Qty).
						Find(&codes).Error; err != nil {
						return err
					}
					if len(codes) < it.Qty {
						return ErrCodeInsufficient
					}
					for _, c := range codes {
						itemID := it.ItemID
						if err := tx.Model(&entity.WysMallVirtualCode{}).
							Where("code_id = ? AND status = ?", c.CodeID, entity.MallCodeUnused).
							Updates(map[string]interface{}{
								"status":        entity.MallCodeIssued,
								"order_item_id": itemID,
							}).Error; err != nil {
							return err
						}
					}
				default:
					return ErrInvalidKind
				}
			}
		}

		tradeNo := channelTradeNo
		if tradeNo == "" {
			tradeNo = "local-" + uuid.NewString()
		}

		// 积分支付单（余额已由 PointsUsecase 在 usecase 层扣减）
		if order.TotalPoints > 0 {
			ptsTrade := "pts-" + uuid.NewString()
			ptsPay := entity.WysMallPayment{
				PaymentNo:      "P" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20],
				OrderID:        orderID,
				UserID:         buyerUserID,
				PaymentChannel: entity.MallPayPoints,
				Amount:         "0.00",
				RefundedAmount: "0.00",
				Status:         entity.MallPaymentSuccess,
				ChannelTradeNo: &ptsTrade,
				ChannelPayload: json.RawMessage(fmt.Sprintf(`{"points":%d}`, order.TotalPoints)),
				PaidAt:         &now,
			}
			if err := tx.Create(&ptsPay).Error; err != nil {
				return err
			}
		}

		payChannel := channel
		if entity.IsZeroMoney(order.Amount) {
			payChannel = entity.MallPayPoints
		} else {
			cnyTrade := tradeNo
			pay := entity.WysMallPayment{
				PaymentNo:      "P" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20],
				OrderID:        orderID,
				UserID:         buyerUserID,
				PaymentChannel: channel,
				Amount:         order.Amount,
				RefundedAmount: "0.00",
				Status:         entity.MallPaymentSuccess,
				ChannelTradeNo: &cnyTrade,
				ChannelPayload: json.RawMessage(`{}`),
				PaidAt:         &now,
			}
			if err := tx.Create(&pay).Error; err != nil {
				return err
			}
			payChannel = channel
		}

		from := entity.MallOrderUnpaid
		res := tx.Model(&entity.WysMallOrder{}).
			Where("order_id = ? AND status = ?", orderID, entity.MallOrderUnpaid).
			Updates(map[string]interface{}{
				"status":          entity.MallOrderPaid,
				"payment_channel": payChannel,
				"paid_at":         now,
				"updated_at":      now,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrOrderNotPayable
		}

		logRow := entity.WysMallOrderLog{
			OrderID:     orderID,
			FromStatus:  &from,
			ToStatus:    entity.MallOrderPaid,
			ActorUserID: buyerUserID,
		}
		if err := tx.Create(&logRow).Error; err != nil {
			return err
		}

		detailJSON, _ := json.Marshal(map[string]interface{}{
			"order_no":        order.OrderNo,
			"payment_channel": payChannel,
			"total_points":    order.TotalPoints,
		})
		audit := entity.WysMallAuditLog{
			ActorUserID: buyerUserID,
			Action:      "payment.success",
			TargetType:  "order",
			TargetID:    fmt.Sprintf("%d", orderID),
			Detail:      detailJSON,
		}
		if err := tx.Create(&audit).Error; err != nil {
			return err
		}

		updated, err := getOrderTx(tx, orderID)
		if err != nil {
			return err
		}
		items, err = listOrderItemsTx(tx, orderID)
		if err != nil {
			return err
		}
		pays, err := listPaymentsTx(tx, orderID)
		if err != nil {
			return err
		}
		detail = entity.MallOrderDetail{Order: *updated, Items: items, Payments: pays}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &detail, nil
}

func (r *PostgresRepository) CancelUnpaidOrder(ctx context.Context, orderID int64, buyerUserID string, releaseStock bool) (*entity.WysMallOrder, error) {
	var out entity.WysMallOrder
	err := txdb.DB(ctx, r.db).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var order entity.WysMallOrder
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("order_id = ? AND buyer_user_id = ?", orderID, buyerUserID).
			First(&order).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if order.Status != entity.MallOrderUnpaid {
			return ErrOrderNotCancelable
		}
		items, err := listOrderItemsTx(tx, orderID)
		if err != nil {
			return err
		}
		// full 模式：本地没有预占过 locked_qty，释放由 catalog.ReleaseStock 完成。
		if releaseStock {
			for _, it := range items {
				if it.Kind != entity.MallKindPhysical {
					continue
				}
				if err := tx.Exec(`
					UPDATE wys_mall_sku
					SET locked_qty = GREATEST(locked_qty - ?, 0), updated_at = now()
					WHERE sku_id = ?
				`, it.Qty, it.SKUID).Error; err != nil {
					return err
				}
			}
		}
		from := entity.MallOrderUnpaid
		now := time.Now()
		if err := tx.Model(&entity.WysMallOrder{}).
			Where("order_id = ? AND status = ?", orderID, entity.MallOrderUnpaid).
			Updates(map[string]interface{}{
				"status":     entity.MallOrderCancelled,
				"updated_at": now,
			}).Error; err != nil {
			return err
		}
		logRow := entity.WysMallOrderLog{
			OrderID:     orderID,
			FromStatus:  &from,
			ToStatus:    entity.MallOrderCancelled,
			ActorUserID: buyerUserID,
		}
		if err := tx.Create(&logRow).Error; err != nil {
			return err
		}
		updated, err := getOrderTx(tx, orderID)
		if err != nil {
			return err
		}
		out = *updated
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func (r *PostgresRepository) CancelPaidOrder(ctx context.Context, orderID int64, buyerUserID string) (*entity.WysMallOrder, error) {
	var out entity.WysMallOrder
	err := txdb.DB(ctx, r.db).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var order entity.WysMallOrder
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("order_id = ? AND buyer_user_id = ?", orderID, buyerUserID).
			First(&order).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if order.Status != entity.MallOrderPaid {
			return ErrOrderNotCancelable
		}
		items, err := listOrderItemsTx(tx, orderID)
		if err != nil {
			return err
		}
		// ADR-0021：仅「已付未履约」可取消，因此这里回补的是支付时实扣的库存，
		// 并把已发出的兑换码回收成未使用；任一码不可回收就整单回滚（少卖优于白送）。
		for _, it := range items {
			switch it.Kind {
			case entity.MallKindPhysical:
				var sku entity.WysMallSKU
				if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
					Where("sku_id = ?", it.SKUID).First(&sku).Error; err != nil {
					return err
				}
				if err := tx.Exec(`
					UPDATE wys_mall_sku SET stock_qty = stock_qty + ?, updated_at = now()
					WHERE sku_id = ?
				`, it.Qty, it.SKUID).Error; err != nil {
					return err
				}
				if err := tx.Create(&entity.WysMallStockLog{
					SKUID: it.SKUID, ProductID: it.ProductID, StoreID: order.StoreID,
					BizType: entity.MallStockInCancel, RefType: "order", RefID: order.OrderNo,
					Delta: it.Qty, BeforeQty: sku.StockQty, AfterQty: sku.StockQty + it.Qty,
					OperatorUserID: buyerUserID,
				}).Error; err != nil {
					return err
				}
			case entity.MallKindVirtual:
				var sku entity.WysMallSKU
				if err := tx.Where("sku_id = ?", it.SKUID).First(&sku).Error; err != nil {
					return err
				}
				if sku.DeliverType == nil {
					return ErrInvalidKind
				}
				switch *sku.DeliverType {
				case entity.MallDeliverContentURL:
					if err := tx.Model(&entity.WysMallOrderItem{}).
						Where("item_id = ?", it.ItemID).
						Update("content_url", nil).Error; err != nil {
						return err
					}
				case entity.MallDeliverRedeemCode:
					var codes []entity.WysMallVirtualCode
					if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
						Where("order_item_id = ? AND sku_id = ?", it.ItemID, it.SKUID).
						Find(&codes).Error; err != nil {
						return err
					}
					if len(codes) != it.Qty {
						return ErrCodeNotRecoverable
					}
					for _, c := range codes {
						if c.Status != entity.MallCodeIssued {
							return ErrCodeNotRecoverable
						}
					}
					if err := tx.Model(&entity.WysMallVirtualCode{}).
						Where("order_item_id = ? AND status = ?", it.ItemID, entity.MallCodeIssued).
						Updates(map[string]interface{}{
							"status": entity.MallCodeUnused, "order_item_id": nil,
						}).Error; err != nil {
						return err
					}
				default:
					return ErrInvalidKind
				}
			}
		}
		from := entity.MallOrderPaid
		now := time.Now()
		if err := tx.Model(&entity.WysMallOrder{}).
			Where("order_id = ? AND status = ?", orderID, entity.MallOrderPaid).
			Updates(map[string]interface{}{
				"status":     entity.MallOrderCancelled,
				"updated_at": now,
			}).Error; err != nil {
			return err
		}
		logRow := entity.WysMallOrderLog{
			OrderID:     orderID,
			FromStatus:  &from,
			ToStatus:    entity.MallOrderCancelled,
			ActorUserID: buyerUserID,
		}
		if err := tx.Create(&logRow).Error; err != nil {
			return err
		}
		updated, err := getOrderTx(tx, orderID)
		if err != nil {
			return err
		}
		out = *updated
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// WithTx 见 Repository.WithTx。
func (r *PostgresRepository) WithTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return txdb.Begin(ctx, r.db, fn)
}

// LockOrderForSettle 见 Repository.LockOrderForSettle：只加行锁 + 校验归属，不改状态。
func (r *PostgresRepository) LockOrderForSettle(ctx context.Context, orderID int64, buyerUserID string) (*entity.WysMallOrder, error) {
	var order entity.WysMallOrder
	err := txdb.DB(ctx, r.db).WithContext(ctx).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("order_id = ? AND buyer_user_id = ?", orderID, buyerUserID).
		First(&order).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &order, nil
}

func getOrderTx(tx *gorm.DB, orderID int64) (*entity.WysMallOrder, error) {
	var o entity.WysMallOrder
	if err := tx.Where("order_id = ?", orderID).First(&o).Error; err != nil {
		return nil, err
	}
	return &o, nil
}

func listOrderItemsTx(tx *gorm.DB, orderID int64) ([]entity.WysMallOrderItem, error) {
	var items []entity.WysMallOrderItem
	err := tx.Where("order_id = ?", orderID).Order("item_id").Find(&items).Error
	return items, err
}

func listPaymentsTx(tx *gorm.DB, orderID int64) ([]entity.WysMallPayment, error) {
	var rows []entity.WysMallPayment
	err := tx.Where("order_id = ?", orderID).Order("payment_id").Find(&rows).Error
	return rows, err
}
