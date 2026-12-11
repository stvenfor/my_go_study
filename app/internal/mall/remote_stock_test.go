// remote_stock_test.go full 模式（库存三段式）的行为守门：
//   - 下单：一次 ReserveAndQuote，order_no 用 idempotency_key，本地不锁库存；
//   - 下单失败：释放预留（不能留下 15 分钟卖不掉的 locked_qty）；
//   - 支付：本地不扣库存，事务提交后 ConfirmStock；
//   - 取消：本地不释放，事务提交后 ReleaseStock。
package mall

import (
	"context"
	"errors"
	"testing"
	"time"

	catalogv1 "app/api/gen/go/catalog/v1"
	"app/internal/catalog"
	"model/entity"
)

type fakeCatalog struct {
	catalog.Service // 未实现的方法由 nil 兜底：full 模式下单/支付/取消只用到下面三个

	quote      *catalogv1.ReserveAndQuoteResponse
	quoteErr   error
	reserveReq *catalogv1.ReserveAndQuoteRequest
	confirmReq *catalogv1.ConfirmStockRequest
	releaseReq *catalogv1.ReleaseStockRequest
}

func (f *fakeCatalog) ReserveAndQuote(_ context.Context, req *catalogv1.ReserveAndQuoteRequest) (*catalogv1.ReserveAndQuoteResponse, error) {
	f.reserveReq = req
	return f.quote, f.quoteErr
}

func (f *fakeCatalog) ConfirmStock(_ context.Context, req *catalogv1.ConfirmStockRequest) (*catalogv1.StockAck, error) {
	f.confirmReq = req
	return &catalogv1.StockAck{}, nil
}

func (f *fakeCatalog) ReleaseStock(_ context.Context, req *catalogv1.ReleaseStockRequest) (*catalogv1.StockAck, error) {
	f.releaseReq = req
	return &catalogv1.StockAck{}, nil
}

type remoteStockRepo struct {
	Repository

	order     *entity.WysMallOrder
	items     []entity.WysMallOrderItem
	createErr error

	lockStock    *bool
	deductStock  *bool
	releaseStock *bool
}

func (r *remoteStockRepo) FindOrderByIdempotency(context.Context, string, string) (*entity.WysMallOrder, error) {
	return nil, nil
}

func (r *remoteStockRepo) CreateOrder(_ context.Context, o *entity.WysMallOrder, items []entity.WysMallOrderItem, lockStock bool) error {
	if r.createErr != nil {
		return r.createErr
	}
	r.lockStock = &lockStock
	// 模拟 gorm Create 回填主键：服务层随后会用 order.OrderID 读回详情。
	o.OrderID = 1001
	o.CreatedAt = time.Now()
	cp := *o
	r.order = &cp
	r.items = items
	return nil
}

func (r *remoteStockRepo) GetOrder(_ context.Context, orderID int64) (*entity.WysMallOrder, error) {
	if r.order == nil || r.order.OrderID != orderID {
		return nil, ErrNotFound
	}
	cp := *r.order
	return &cp, nil
}

func (r *remoteStockRepo) ListOrderItems(context.Context, int64) ([]entity.WysMallOrderItem, error) {
	return r.items, nil
}

func (r *remoteStockRepo) ListPayments(context.Context, int64) ([]entity.WysMallPayment, error) {
	return nil, nil
}

func (r *remoteStockRepo) WithTx(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

func (r *remoteStockRepo) LockOrderForSettle(_ context.Context, orderID int64, buyerUserID string) (*entity.WysMallOrder, error) {
	if r.order == nil || r.order.OrderID != orderID || r.order.BuyerUserID != buyerUserID {
		return nil, ErrNotFound
	}
	cp := *r.order
	return &cp, nil
}

func (r *remoteStockRepo) PayOrderLocal(_ context.Context, orderID int64, buyerUserID string, channel int16, channelTradeNo string, deductStock bool) (*entity.MallOrderDetail, error) {
	r.deductStock = &deductStock
	r.order.Status = entity.MallOrderPaid
	ch := channel
	r.order.PaymentChannel = &ch
	return &entity.MallOrderDetail{Order: *r.order}, nil
}

func (r *remoteStockRepo) CancelUnpaidOrder(_ context.Context, orderID int64, buyerUserID string, releaseStock bool) (*entity.WysMallOrder, error) {
	if r.order == nil || r.order.OrderID != orderID || r.order.BuyerUserID != buyerUserID {
		return nil, ErrNotFound
	}
	r.releaseStock = &releaseStock
	r.order.Status = entity.MallOrderCancelled
	cp := *r.order
	return &cp, nil
}

func physicalQuote() *catalogv1.ReserveAndQuoteResponse {
	return &catalogv1.ReserveAndQuoteResponse{
		ReservationId: "1",
		TotalAmount:   "20.00",
		TotalPoints:   0,
		Lines: []*catalogv1.QuoteLine{{
			SkuId:        9,
			ProductId:    7,
			Kind:         int32(entity.MallKindPhysical),
			ProductTitle: "轮胎",
			SpecsJson:    `{}`,
			UnitPrice:    "10.00",
			UnitPoints:   0,
			Qty:          2,
			LineAmount:   "20.00",
			LinePoints:   0,
		}},
	}
}

func TestCreateOrderFullModeReservesRemoteStock(t *testing.T) {
	ctx := context.Background()
	repo := &remoteStockRepo{}
	fc := &fakeCatalog{quote: physicalQuote()}
	svc := NewService(repo, nil, nil, nil)
	svc.SetRemoteStock(fc, 15*time.Minute)

	detail, err := svc.CreateOrder(ctx, "u1", CreateOrderInput{
		IdempotencyKey:  "idem-1",
		StoreID:         5,
		Lines:           []CreateOrderLine{{SKUID: 9, Qty: 2}},
		ReceiverName:    "张三",
		ReceiverPhone:   "13800000000",
		ReceiverAddress: "门店自提",
	})
	if err != nil {
		t.Fatal(err)
	}
	if fc.reserveReq == nil || fc.reserveReq.GetOrderNo() != "idem-1" {
		t.Fatalf("预留幂等键应为 idempotency_key，实际 %+v", fc.reserveReq)
	}
	if fc.reserveReq.GetStoreId() != 5 || len(fc.reserveReq.GetItems()) != 1 {
		t.Fatalf("预留请求门店/行数不符: %+v", fc.reserveReq)
	}
	if repo.lockStock == nil || *repo.lockStock {
		t.Fatal("full 模式下单必须跳过本地库存预占")
	}
	if detail.Order.Amount != "20.00" || detail.Order.IdempotencyKey != "idem-1" {
		t.Fatalf("订单金额/幂等键应以报价为准: %+v", detail.Order)
	}
	if len(detail.Items) != 1 || detail.Items[0].Price != "10.00" || detail.Items[0].Qty != 2 {
		t.Fatalf("订单项应来自报价快照: %+v", detail.Items)
	}
}

func TestCreateOrderFullModeReleasesOnFailure(t *testing.T) {
	ctx := context.Background()
	repo := &remoteStockRepo{createErr: errors.New("db down")}
	fc := &fakeCatalog{quote: physicalQuote()}
	svc := NewService(repo, nil, nil, nil)
	svc.SetRemoteStock(fc, 15*time.Minute)

	if _, err := svc.CreateOrder(ctx, "u1", CreateOrderInput{
		IdempotencyKey: "idem-2",
		StoreID:        5,
		Lines:          []CreateOrderLine{{SKUID: 9, Qty: 2}},
	}); err == nil {
		t.Fatal("落单失败必须返回错误")
	}
	if fc.releaseReq == nil || fc.releaseReq.GetOrderNo() != "idem-2" {
		t.Fatalf("落单失败必须释放预留，实际 %+v", fc.releaseReq)
	}
}

func TestPayOrderFullModeConfirmsRemoteStock(t *testing.T) {
	ctx := context.Background()
	repo := &remoteStockRepo{order: &entity.WysMallOrder{
		OrderID: 1001, OrderNo: "O1001", BuyerUserID: "u1", IdempotencyKey: "idem-3",
		Status: entity.MallOrderUnpaid, Amount: "0.00", TotalPoints: 0, CreatedAt: time.Now(),
	}}
	fc := &fakeCatalog{}
	svc := NewService(repo, nil, nil, nil)
	svc.SetRemoteStock(fc, 15*time.Minute)

	if _, err := svc.PayOrder(ctx, "u1", 1001, entity.MallPayPoints); err != nil {
		t.Fatal(err)
	}
	if repo.deductStock == nil || *repo.deductStock {
		t.Fatal("full 模式支付必须跳过本地库存扣减")
	}
	if fc.confirmReq == nil || fc.confirmReq.GetOrderNo() != "idem-3" {
		t.Fatalf("支付成功后必须确认远程预留，实际 %+v", fc.confirmReq)
	}
}

func TestCancelOrderFullModeReleasesRemoteStock(t *testing.T) {
	ctx := context.Background()
	repo := &remoteStockRepo{order: &entity.WysMallOrder{
		OrderID: 1001, OrderNo: "O1001", BuyerUserID: "u1", IdempotencyKey: "idem-4",
		Status: entity.MallOrderUnpaid, Amount: "20.00", CreatedAt: time.Now(),
	}}
	fc := &fakeCatalog{}
	svc := NewService(repo, nil, nil, nil)
	svc.SetRemoteStock(fc, 15*time.Minute)

	if _, err := svc.CancelOrder(ctx, "u1", 1001); err != nil {
		t.Fatal(err)
	}
	if repo.releaseStock == nil || *repo.releaseStock {
		t.Fatal("full 模式取消必须跳过本地库存释放")
	}
	if fc.releaseReq == nil || fc.releaseReq.GetOrderNo() != "idem-4" {
		t.Fatalf("取消后必须释放远程预留，实际 %+v", fc.releaseReq)
	}
}
