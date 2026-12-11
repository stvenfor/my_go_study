// order_settler.go 支付核销 → order 服务的适配器（mall_split.mode = full）。
//
// 为什么放在 delivery/worker 而不是 payment 域：
//   - payment 只认识 Settler 接口，不该依赖 order 的 gRPC 契约；
//   - worker 是「谁调用谁适配」的装配点，full 模式在这里把就地履约换成远程调用。
//
// 失败语义：RPC 返回错误会原样上抛，payment.settleByFact 据此回滚流水为 pending，
// 渠道重投 / 查单任务仍可补核销 —— 绝不吞掉错误变成「钱收了、单没付」。
package worker

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	orderv1 "app/api/gen/go/order/v1"
	"app/internal/order"
	"app/internal/payment"
	"model/entity"
)

// OrderSettler 实现 payment.Settler，把核销交给 order 服务。
type OrderSettler struct {
	client order.Service
}

var _ payment.Settler = (*OrderSettler)(nil)

// NewOrderSettler 创建。client 不得为 nil。
func NewOrderSettler(client order.Service) *OrderSettler {
	return &OrderSettler{client: client}
}

// SettleChannelPaid 按 ref_type 分发；当前只有商城订单走本适配器。
func (s *OrderSettler) SettleChannelPaid(ctx context.Context, refType, refID string, rec *entity.WysPaymentRecord) error {
	if s == nil || s.client == nil {
		return fmt.Errorf("order settler: 客户端未装配")
	}
	if refType != entity.PaymentRefMallOrder {
		return fmt.Errorf("order settler: 不支持的 ref_type %q", refType)
	}
	if rec == nil {
		return fmt.Errorf("order settler: 支付流水为空")
	}
	orderID, err := strconv.ParseInt(strings.TrimSpace(refID), 10, 64)
	if err != nil || orderID <= 0 {
		return fmt.Errorf("order settler: ref_id 非法 %q", refID)
	}
	channelTradeNo := ""
	if rec.ChannelTradeNo != nil {
		channelTradeNo = *rec.ChannelTradeNo
	}
	_, err = s.client.HandlePaymentPaid(ctx, &orderv1.HandlePaymentPaidRequest{
		OrderId:        orderID,
		UserId:         rec.UserID,
		ChannelName:    rec.Channel,
		ChannelTradeNo: channelTradeNo,
		OutTradeNo:     rec.OutTradeNo,
		AmountFen:      rec.AmountFen,
	})
	if err != nil {
		return fmt.Errorf("order settler: 履约 RPC 失败: %w", err)
	}
	return nil
}
