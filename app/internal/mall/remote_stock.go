// remote_stock.go 库存三段式的 mall 侧实现（mall_split.mode = full 时启用）。
//
// 为什么库存要交给 catalog：
//   - 商品 / SKU / 库存流水 / 预留表的所有者是 catalog（见 internal/catalog 包注释）；
//   - full 模式下订单进程与 API 可能分属不同实例，谁都不能假设「本地 locked_qty 就是真相」。
//
// 语义约定：
//   - 下单：catalog.ReserveAndQuote 一次往返完成「预留 + 价格快照」，order_no 用
//     idempotency_key（与 proto 契约一致），重复调用不会重复锁库存；
//   - 支付：事务提交后调 ConfirmStock（locked_qty → stock_qty 实扣）；
//   - 取消 / 超时：订单事务提交后调 ReleaseStock（只回退 locked_qty）；
//   - 确认 / 释放失败只记日志：钱已经收/订单已经取消，不能因为库存 RPC 抖动
//     把已完成的资金动作回滚；由 order 进程的预留对账任务补做。
package mall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	catalogv1 "app/api/gen/go/catalog/v1"
	"app/internal/catalog"
	"go.uber.org/zap"
	"model/entity"
)

// remoteStockTimeout 确认/释放的兜底超时：这两个动作发生在主事务之后，
// 不能因为 catalog 卡住把用户请求拖成长尾。
const remoteStockTimeout = 3 * time.Second

// SetRemoteStock 启用远程库存（三段式）。c 为 catalog 契约实现，不得为 nil。
func (u *Service) SetRemoteStock(c catalog.Service, ttl time.Duration) {
	if u == nil || c == nil {
		return
	}
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	u.remoteStock = true
	u.remoteCatalog = c
	u.reserveTTL = ttl
}

// RemoteStockEnabled 当前是否走远程库存（装配日志 / 健康检查用）。
func (u *Service) RemoteStockEnabled() bool {
	return u != nil && u.remoteStock
}

// createOrderWithRemoteStock full 模式下单：远程预留 + 报价 → 本地落单。
func (u *Service) createOrderWithRemoteStock(ctx context.Context, buyerUserID string, in CreateOrderInput, key string) (*entity.MallOrderDetail, error) {
	if u.remoteCatalog == nil {
		return nil, fmt.Errorf("%w: catalog 客户端未装配", ErrStockServiceUnavailable)
	}
	lines := make([]*catalogv1.SkuQuantity, 0, len(in.Lines))
	for _, line := range in.Lines {
		if line.Qty <= 0 {
			return nil, ErrInvalidQty
		}
		lines = append(lines, &catalogv1.SkuQuantity{SkuId: line.SKUID, Qty: int32(line.Qty)})
	}
	resp, err := u.remoteCatalog.ReserveAndQuote(ctx, &catalogv1.ReserveAndQuoteRequest{
		OrderNo:           key,
		UserId:            buyerUserID,
		StoreId:           int32(in.StoreID),
		Items:             lines,
		ReserveTtlSeconds: int32(u.reserveTTL / time.Second),
	})
	if err != nil {
		return nil, remoteStockError(err)
	}
	// 预留已经生效：本函数后续任一步失败都必须释放，否则 locked_qty 要等 TTL 才回收。
	release := func(reason string) { u.releaseReservation(key, reason) }

	items := make([]entity.WysMallOrderItem, 0, len(resp.GetLines()))
	var orderMode int16
	modeSet := false
	needAddress := false
	for _, line := range resp.GetLines() {
		if line.GetQty() <= 0 {
			release("quote_invalid_qty")
			return nil, ErrInvalidQty
		}
		mode := entity.MallSKUPaymentMode(line.GetUnitPrice(), line.GetUnitPoints())
		if !modeSet {
			orderMode = mode
			modeSet = true
		} else if mode != orderMode {
			release("payment_mode_mixed")
			return nil, ErrPaymentModeMixed
		}
		if int16(line.GetKind()) == entity.MallKindPhysical {
			needAddress = true
		}
		specs := json.RawMessage(line.GetSpecsJson())
		if len(specs) == 0 {
			specs = json.RawMessage(`{}`)
		}
		var cover *string
		if line.GetCoverUrl() != "" {
			c := line.GetCoverUrl()
			cover = &c
		}
		items = append(items, entity.WysMallOrderItem{
			SKUID:        line.GetSkuId(),
			ProductID:    line.GetProductId(),
			Kind:         int16(line.GetKind()),
			ProductTitle: line.GetProductTitle(),
			CoverURL:     cover,
			Specs:        specs,
			Price:        line.GetUnitPrice(),
			PricePoints:  line.GetUnitPoints(),
			Qty:          int(line.GetQty()),
			LineAmount:   line.GetLineAmount(),
			LinePoints:   line.GetLinePoints(),
		})
	}
	if len(items) == 0 {
		release("empty_quote")
		return nil, ErrEmptyCart
	}
	if needAddress {
		if strings.TrimSpace(in.ReceiverName) == "" || strings.TrimSpace(in.ReceiverPhone) == "" ||
			strings.TrimSpace(in.ReceiverAddress) == "" {
			release("need_address")
			return nil, ErrNeedAddress
		}
	}

	order := &entity.WysMallOrder{
		OrderNo:        newMallOrderNo(),
		StoreID:        in.StoreID,
		BuyerUserID:    buyerUserID,
		IdempotencyKey: key,
		Status:         entity.MallOrderUnpaid,
		// 金额与积分直接取报价结果：价格快照与预留同一个事务口径，本地不再重算。
		Amount:      resp.GetTotalAmount(),
		TotalPoints: resp.GetTotalPoints(),
		PaymentMode: orderMode,
	}
	if needAddress {
		n := strings.TrimSpace(in.ReceiverName)
		ph := strings.TrimSpace(in.ReceiverPhone)
		addr := strings.TrimSpace(in.ReceiverAddress)
		order.ReceiverName = &n
		order.ReceiverPhone = &ph
		order.ReceiverAddress = &addr
	}
	if err := u.repo.CreateOrder(ctx, order, items, false); err != nil {
		// 并发幂等：同一 idempotency_key 的两个请求共享同一份预留（order_no 相同），
		// 命中唯一约束时只重读订单，绝不释放别人的预留。
		if existing, e2 := u.repo.FindOrderByIdempotency(ctx, buyerUserID, key); e2 == nil && existing != nil {
			return u.GetOrder(ctx, buyerUserID, existing.OrderID)
		}
		release("order_create_failed")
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

// cancelUnpaidOrder 取消未支付订单：本地订单事务 + 远程预留释放。
// 本地 releaseStock 与远程释放互斥，二者只会有一个生效（由 remoteStock 决定）。
func (u *Service) cancelUnpaidOrder(ctx context.Context, orderID int64, buyerUserID string) (*entity.WysMallOrder, error) {
	row, err := u.repo.CancelUnpaidOrder(ctx, orderID, buyerUserID, !u.remoteStock)
	if err != nil {
		return nil, err
	}
	u.releaseReservation(row.IdempotencyKey, "order_cancelled")
	return row, nil
}

// confirmRemoteStock 支付事务提交后确认扣减。非 full 模式或订单无预留键时直接返回。
//
// 刻意不用请求 ctx：事务已经提交，请求即使取消也不能跳过确认，
// 否则只能等对账任务补做（可以补，但没必要把窗口放大）。
func (u *Service) confirmRemoteStock(order *entity.WysMallOrder) {
	if u == nil || !u.remoteStock || u.remoteCatalog == nil || order == nil {
		return
	}
	key := strings.TrimSpace(order.IdempotencyKey)
	if key == "" {
		return
	}
	cctx, cancel := context.WithTimeout(context.Background(), remoteStockTimeout)
	defer cancel()
	if _, err := u.remoteCatalog.ConfirmStock(cctx, &catalogv1.ConfirmStockRequest{OrderNo: key}); err != nil {
		u.log.Warn("远程库存确认失败，等待对账兜底",
			zap.String("order_no", order.OrderNo),
			zap.String("reservation_key", key),
			zap.Error(err))
	}
}

// releaseReservation 释放远程预留。失败只记日志：本地订单状态已经推进，
// 回滚它会让用户看到「取消失败」，而预留最终会被对账任务回收。
func (u *Service) releaseReservation(key, reason string) {
	if u == nil || !u.remoteStock || u.remoteCatalog == nil {
		return
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return
	}
	cctx, cancel := context.WithTimeout(context.Background(), remoteStockTimeout)
	defer cancel()
	if _, err := u.remoteCatalog.ReleaseStock(cctx, &catalogv1.ReleaseStockRequest{
		OrderNo: key,
		Reason:  reason,
	}); err != nil {
		u.log.Warn("远程库存释放失败，等待对账兜底",
			zap.String("reservation_key", key),
			zap.String("reason", reason),
			zap.Error(err))
	}
}

// remoteStockError 把 catalog 领域错误映射回 mall 错误，
// 保证 handler 的下单分支在两种模式下语义一致（库存不足 / 下架 / 不存在）。
func remoteStockError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, catalog.ErrStockShort):
		return ErrStockInsufficient
	case errors.Is(err, catalog.ErrProductOffline), errors.Is(err, catalog.ErrSkuNotFound):
		return ErrSKUOffShelf
	case errors.Is(err, catalog.ErrStoreMismatch):
		return ErrMultiStore
	case errors.Is(err, catalog.ErrProductNotFound), errors.Is(err, catalog.ErrReservationNotFound):
		return ErrNotFound
	case errors.Is(err, catalog.ErrInvalidArgument):
		return err
	default:
		return fmt.Errorf("%w: %v", ErrStockServiceUnavailable, err)
	}
}
