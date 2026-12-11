// order_settler_test.go 支付履约适配器的字段映射与错误传播守门。
//
// 关键约束：RPC 错误必须原样上抛（否则 payment 会把流水置 paid 却没人发货），
// 且请求里的 order_id / user_id / channel 必须来自已核销流水，不能靠调用方自报。
package worker

import (
	"context"
	"errors"
	"testing"

	orderv1 "app/api/gen/go/order/v1"
	"model/entity"
)

type fakeOrderClient struct {
	req *orderv1.HandlePaymentPaidRequest
	err error
}

func (f *fakeOrderClient) CreateOrder(context.Context, *orderv1.CreateOrderRequest) (*orderv1.OrderDetail, error) {
	return nil, errors.New("unexpected CreateOrder")
}

func (f *fakeOrderClient) GetOrder(context.Context, *orderv1.GetOrderRequest) (*orderv1.OrderDetail, error) {
	return nil, errors.New("unexpected GetOrder")
}

func (f *fakeOrderClient) ListOrders(context.Context, *orderv1.ListOrdersRequest) (*orderv1.ListOrdersResponse, error) {
	return nil, errors.New("unexpected ListOrders")
}

func (f *fakeOrderClient) CancelOrder(context.Context, *orderv1.CancelOrderRequest) (*orderv1.Order, error) {
	return nil, errors.New("unexpected CancelOrder")
}

func (f *fakeOrderClient) HandlePaymentPaid(_ context.Context, req *orderv1.HandlePaymentPaidRequest) (*orderv1.HandlePaymentPaidResponse, error) {
	f.req = req
	return &orderv1.HandlePaymentPaidResponse{}, f.err
}

func TestOrderSettlerMapsPaymentRecord(t *testing.T) {
	client := &fakeOrderClient{}
	settler := NewOrderSettler(client)
	tradeNo := "T-9"
	err := settler.SettleChannelPaid(context.Background(), entity.PaymentRefMallOrder, "42", &entity.WysPaymentRecord{
		OutTradeNo:     "P-1",
		UserID:         "u1",
		Channel:        entity.PaymentChannelWeChat,
		AmountFen:      1990,
		ChannelTradeNo: &tradeNo,
	})
	if err != nil {
		t.Fatal(err)
	}
	if client.req == nil {
		t.Fatal("必须调用 HandlePaymentPaid")
	}
	if client.req.GetOrderId() != 42 || client.req.GetUserId() != "u1" ||
		client.req.GetChannelName() != entity.PaymentChannelWeChat ||
		client.req.GetOutTradeNo() != "P-1" || client.req.GetAmountFen() != 1990 ||
		client.req.GetChannelTradeNo() != tradeNo {
		t.Fatalf("履约请求字段映射错误: %+v", client.req)
	}
}

func TestOrderSettlerRejectsOtherRefType(t *testing.T) {
	client := &fakeOrderClient{}
	settler := NewOrderSettler(client)
	if err := settler.SettleChannelPaid(context.Background(), "membership_order", "42", &entity.WysPaymentRecord{}); err == nil {
		t.Fatal("非商城订单必须拒绝")
	}
	if client.req != nil {
		t.Fatal("拒绝时不得调用远端")
	}
}

func TestOrderSettlerPropagatesRPCError(t *testing.T) {
	boom := errors.New("order unavailable")
	client := &fakeOrderClient{err: boom}
	settler := NewOrderSettler(client)
	err := settler.SettleChannelPaid(context.Background(), entity.PaymentRefMallOrder, "42", &entity.WysPaymentRecord{
		UserID:  "u1",
		Channel: entity.PaymentChannelWeChat,
	})
	if !errors.Is(err, boom) {
		t.Fatalf("RPC 错误必须上抛（否则流水会被误置为 paid）: %v", err)
	}
}
