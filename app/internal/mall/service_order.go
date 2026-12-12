// service_order.go 订单用例：创建（含库存锁定 / 积分抵扣）/ 详情 / 列表 /
// 取消 / 超时失效。金额一律按分计算。
package mall

import (
	"app/internal/access"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"model/entity"
	"strings"
	"time"
)

// CreateOrderInput 下单入参。
type CreateOrderInput struct {
	IdempotencyKey  string
	StoreID         int
	Lines           []CreateOrderLine
	ReceiverName    string
	ReceiverPhone   string
	ReceiverAddress string
	ClearCart       bool
}

// CreateOrderLine 下单行。
// CreateOrderLine 下单行。
type CreateOrderLine struct {
	SKUID int64
	Qty   int
}

// CreateOrder 创建待支付订单（不扣库存）。
// CreateOrder 创建待支付订单（不扣库存）。
func (u *Service) CreateOrder(ctx context.Context, buyerUserID string, in CreateOrderInput) (*entity.MallOrderDetail, error) {
	key := strings.TrimSpace(in.IdempotencyKey)
	if key == "" {
		return nil, ErrInvalidIdempotency
	}
	if existing, err := u.repo.FindOrderByIdempotency(ctx, buyerUserID, key); err != nil {
		return nil, err
	} else if existing != nil {
		return u.GetOrder(ctx, buyerUserID, existing.OrderID)
	}
	if len(in.Lines) == 0 {
		return nil, ErrEmptyCart
	}
	if in.StoreID <= 0 {
		return nil, access.ErrInvalidStoreID
	}
	// full 模式：库存与价格快照由 catalog.ReserveAndQuote 一次性给出（三段式第一步），
	// 本地只落订单与订单项，绝不碰 stock_qty / locked_qty。
	if u.remoteStock {
		return u.createOrderWithRemoteStock(ctx, buyerUserID, in, key)
	}

	var items []entity.WysMallOrderItem
	total := big.NewRat(0, 1)
	var totalPoints int64
	var orderMode int16
	modeSet := false
	needAddress := false
	for _, line := range in.Lines {
		if line.Qty <= 0 {
			return nil, ErrInvalidQty
		}
		sku, err := u.repo.GetSKU(ctx, line.SKUID)
		if err != nil {
			return nil, err
		}
		if sku.Status != entity.MallSKUOn {
			return nil, ErrSKUOffShelf
		}
		p, err := u.repo.GetProduct(ctx, sku.ProductID)
		if err != nil {
			return nil, err
		}
		if p.StoreID != in.StoreID {
			return nil, ErrMultiStore
		}
		if p.Status != entity.MallProductOnShelf {
			return nil, ErrSKUOffShelf
		}
		mode := entity.MallSKUPaymentMode(sku.Price, sku.PricePoints)
		if !modeSet {
			orderMode = mode
			modeSet = true
		} else if mode != orderMode {
			return nil, ErrPaymentModeMixed
		}
		if p.Kind == entity.MallKindPhysical {
			needAddress = true
			if sku.StockQty < line.Qty {
				return nil, ErrStockInsufficient
			}
		}
		// 口径②：现金腿（Price×qty）与积分腿（PricePoints×qty）各自独立累加，
		// 二者互不相减、互不折算。order.Amount 只来自 Price，order.TotalPoints 只来自 PricePoints。
		// 禁止在此用 entity.PointsValueFen 去净额/抵扣 —— 那是二次打折（反向资损）。
		unit, ok := new(big.Rat).SetString(sku.Price)
		if !ok {
			return nil, ErrInvalidPrice
		}
		lineAmt := new(big.Rat).Mul(unit, big.NewRat(int64(line.Qty), 1))
		total.Add(total, lineAmt)
		linePts := sku.PricePoints * int64(line.Qty)
		totalPoints += linePts
		specs := sku.Specs
		if len(specs) == 0 {
			specs = json.RawMessage(`{}`)
		}
		items = append(items, entity.WysMallOrderItem{
			SKUID:        sku.SKUID,
			ProductID:    p.ProductID,
			Kind:         p.Kind,
			ProductTitle: p.Title,
			CoverURL:     p.CoverURL,
			Specs:        specs,
			Price:        sku.Price,
			PricePoints:  sku.PricePoints,
			Qty:          line.Qty,
			LineAmount:   formatMoney(lineAmt),
			LinePoints:   linePts,
		})
	}
	if needAddress {
		if strings.TrimSpace(in.ReceiverName) == "" || strings.TrimSpace(in.ReceiverPhone) == "" || strings.TrimSpace(in.ReceiverAddress) == "" {
			return nil, ErrNeedAddress
		}
	}

	order := &entity.WysMallOrder{
		OrderNo:        newMallOrderNo(),
		StoreID:        in.StoreID,
		BuyerUserID:    buyerUserID,
		IdempotencyKey: key,
		Status:         entity.MallOrderUnpaid,
		Amount:         formatMoney(total),
		TotalPoints:    totalPoints,
		PaymentMode:    orderMode,
	}
	if needAddress {
		n := strings.TrimSpace(in.ReceiverName)
		ph := strings.TrimSpace(in.ReceiverPhone)
		addr := strings.TrimSpace(in.ReceiverAddress)
		order.ReceiverName = &n
		order.ReceiverPhone = &ph
		order.ReceiverAddress = &addr
	}
	if err := u.repo.CreateOrder(ctx, order, items, !u.remoteStock); err != nil {
		// 并发幂等：唯一约束冲突时再读一次。
		if existing, e2 := u.repo.FindOrderByIdempotency(ctx, buyerUserID, key); e2 == nil && existing != nil {
			return u.GetOrder(ctx, buyerUserID, existing.OrderID)
		}
		return nil, err
	}
	if in.ClearCart {
		ids := make([]int64, 0, len(in.Lines))
		for _, l := range in.Lines {
			ids = append(ids, l.SKUID)
		}
		_ = u.repo.ClearCartSKUs(ctx, buyerUserID, ids)
	}
	return u.GetOrder(ctx, buyerUserID, order.OrderID)
}

// GetOrder 买家读自己的订单。待支付超时则惰性取消。
// GetOrder 买家读自己的订单。待支付超时则惰性取消。
func (u *Service) GetOrder(ctx context.Context, buyerUserID string, orderID int64) (*entity.MallOrderDetail, error) {
	order, err := u.repo.GetOrder(ctx, orderID)
	if err != nil {
		return nil, err
	}
	if order.BuyerUserID != buyerUserID {
		return nil, ErrNotFound
	}
	order, err = u.expireUnpaidIfNeeded(ctx, order)
	if err != nil {
		return nil, err
	}
	items, err := u.repo.ListOrderItems(ctx, orderID)
	if err != nil {
		return nil, err
	}
	pays, err := u.repo.ListPayments(ctx, orderID)
	if err != nil {
		return nil, err
	}
	detail := &entity.MallOrderDetail{
		Order:         *order,
		Items:         items,
		Payments:      pays,
		PayDeadlineAt: entity.MallOrderPayDeadline(order.Status, order.CreatedAt),
	}
	if u.after != nil {
		if detail.Shipments, err = u.after.ListShipmentsByOrder(ctx, orderID); err != nil {
			return nil, err
		}
		if detail.Returns, err = u.after.ListReturnsByOrder(ctx, orderID); err != nil {
			return nil, err
		}
	}
	return detail, nil
}

// ListOrders 买家分页列出自己的订单。statuses 为空表示全部；每个值必须在 0–4。
// ListOrders 买家分页列出自己的订单。statuses 为空表示全部；每个值必须在 0–4。
func (u *Service) ListOrders(ctx context.Context, buyerUserID string, statuses []int16, page, size int) ([]entity.MallOrderListItem, int64, error) {
	for _, s := range statuses {
		if s < entity.MallOrderUnpaid || s > entity.MallOrderClosed {
			return nil, 0, ErrInvalidStatus
		}
	}
	if page < 1 {
		page = 1
	}
	if size <= 0 {
		size = 10
	}
	if size > 100 {
		size = 100
	}
	offset := (page - 1) * size
	orders, total, err := u.repo.ListOrdersByBuyer(ctx, buyerUserID, statuses, offset, size)
	if err != nil {
		return nil, 0, err
	}
	if len(orders) == 0 {
		return []entity.MallOrderListItem{}, total, nil
	}
	ids := make([]int64, len(orders))
	for i := range orders {
		o, err := u.expireUnpaidIfNeeded(ctx, &orders[i])
		if err != nil {
			return nil, 0, err
		}
		orders[i] = *o
		ids[i] = orders[i].OrderID
	}
	allItems, err := u.repo.ListOrderItemsByOrderIDs(ctx, ids)
	if err != nil {
		return nil, 0, err
	}
	byOrder := make(map[int64][]entity.WysMallOrderItem, len(orders))
	for _, it := range allItems {
		byOrder[it.OrderID] = append(byOrder[it.OrderID], it)
	}
	out := make([]entity.MallOrderListItem, 0, len(orders))
	for _, o := range orders {
		items := byOrder[o.OrderID]
		if items == nil {
			items = []entity.WysMallOrderItem{}
		}
		out = append(out, entity.MallOrderListItem{
			OrderID:       o.OrderID,
			OrderNo:       o.OrderNo,
			StoreID:       o.StoreID,
			Status:        o.Status,
			Amount:        o.Amount,
			CreatedAt:     o.CreatedAt,
			PayDeadlineAt: entity.MallOrderPayDeadline(o.Status, o.CreatedAt),
			Items:         items,
		})
	}
	return out, total, nil
}

// PayOrder 支付入口。
//
// 微信 / 支付宝是「客户端在 App 里付款」，本地无权判定成功：改走 StartChannelPay
// 落 pending 流水，等渠道回调（或查单）核销后由 SettleChannelPaid 推进订单，
// 消除 P0-2 之前「调用即已付、无流水」的假成功。
// 余额 / 积分 / IAP 占位渠道仍走 settleLocal。
// CancelOrder 取消未支付订单；已支付未履约则取消并按 ADR-0015 将人民币退回钱包、积分退回积分账。
func (u *Service) CancelOrder(ctx context.Context, buyerUserID string, orderID int64) (*entity.WysMallOrder, error) {
	order, err := u.repo.GetOrder(ctx, orderID)
	if err != nil {
		return nil, err
	}
	if order.BuyerUserID != buyerUserID {
		return nil, ErrNotFound
	}
	if order.Status == entity.MallOrderUnpaid {
		return u.cancelUnpaidOrder(ctx, orderID, buyerUserID)
	}
	if order.Status != entity.MallOrderPaid {
		return nil, ErrOrderNotCancelable
	}
	ref := fmt.Sprintf("%d", orderID)
	var cancelled *entity.WysMallOrder
	// 改单 + 退款同事务：退款入账失败（含金额解析失败、服务未配置）不再静默跳过，直接回滚取消动作。
	err = u.repo.WithTx(ctx, func(ctx context.Context) error {
		// 与支付一致：先锁订单行，再动钱包/积分。
		if _, err := u.repo.LockOrderForSettle(ctx, orderID, buyerUserID); err != nil {
			return err
		}
		row, err := u.repo.CancelPaidOrder(ctx, orderID, buyerUserID)
		if err != nil {
			return err
		}
		// ADR-0020：退款按原支付渠道。余额回钱包、积分回积分账；
		// 微信/支付宝落 mock 退款单（渠道 API 未接），IAP 直接拒绝。
		if u.after != nil {
			fen, err := entity.ParseYuanToFen(row.Amount)
			if err != nil {
				return fmt.Errorf("%w: 订单金额无法解析: %v", ErrRefundUnavailable, err)
			}
			if err := u.issueRefund(ctx, row, 0, fen, row.TotalPoints, row.OrderNo, buyerUserID, "order_cancel"); err != nil {
				return err
			}
		} else {
			// 测试替身没有售后仓储：保留旧的钱包/积分退款路径。
			if !entity.IsZeroMoney(row.Amount) {
				fen, err := entity.ParseYuanToFen(row.Amount)
				if err != nil {
					return fmt.Errorf("%w: 订单金额无法解析: %v", ErrRefundUnavailable, err)
				}
				if fen > 0 {
					if u.walletSvc == nil {
						return ErrRefundUnavailable
					}
					if _, err := u.walletSvc.Credit(ctx, buyerUserID, fen, entity.CashReasonMallRefund, ref); err != nil {
						return err
					}
				}
			}
			// 退款对称：现金按 row.Amount 全额退、积分按 row.TotalPoints 全额退，
			// 与实付现金 / 实扣积分一一对应；不做任何净额，也不调用 entity.PointsValueFen。
			if row.TotalPoints > 0 {
				if u.pointsSvc == nil {
					return ErrRefundUnavailable
				}
				if _, err := u.pointsSvc.Credit(ctx, buyerUserID, row.TotalPoints, entity.PointsReasonMallRefund, ref); err != nil {
					return err
				}
			}
		}
		cancelled = row
		return nil
	})
	if err != nil {
		return nil, err
	}
	return cancelled, nil
}

// expireUnpaidIfNeeded 待支付超过 TTL 则取消并返回最新行。
// expireUnpaidIfNeeded 待支付超过 TTL 则取消并返回最新行。
func (u *Service) expireUnpaidIfNeeded(ctx context.Context, order *entity.WysMallOrder) (*entity.WysMallOrder, error) {
	if order == nil {
		return nil, ErrNotFound
	}
	if !entity.MallOrderPayExpired(order.Status, order.CreatedAt, time.Now()) {
		return order, nil
	}
	cancelled, err := u.cancelUnpaidOrder(ctx, order.OrderID, order.BuyerUserID)
	if err != nil {
		if errors.Is(err, ErrOrderNotCancelable) {
			// 并发下已被支付/取消，重读。
			return u.repo.GetOrder(ctx, order.OrderID)
		}
		return nil, err
	}
	return cancelled, nil
}
