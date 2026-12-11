// Package order 订单域（订单 / 订单项 / 支付履约）的对外契约。
//
// P0 阶段只冻结接口与依赖规则，不改任何业务实现：
//   - 实现仍留在 internal/mall；
//   - P1 由 gRPC server 与 mall 适配器共同实现本接口，worker 的支付后履约改为调它。
//
// 依赖规则（由 scripts/check-module-boundaries.sh 机检）：
//   - 本包只放契约，不得 import internal/catalog 之外的域实现，也不得 import internal/mall；
//   - 本包不得出现商品域表名（商品 / SKU / 库存流水表，见 catalog 包的所有权声明）：
//     订单项只允许使用下单时落库的商品快照。
//   - 允许依赖 internal/catalog 的**契约**（ReserveAndQuote / ConfirmStock / ReleaseStock），
//     依赖方向固定为 order → catalog。
package order

import (
	"context"
	"errors"

	orderv1 "app/api/gen/go/order/v1"
)

// 领域错误：P1 的 gRPC server 映射为 NotFound / FailedPrecondition / Aborted 等。
var (
	ErrOrderNotFound   = errors.New("order: not found")
	ErrOrderNotPayable = errors.New("order: status not payable")
	ErrInvalidArgument = errors.New("order: invalid argument")
	// ErrCatalogUnavailable 表示库存侧不可用：订单不落库，直接失败让用户重试，
	// 避免「订单已建、库存未预留」的悬挂单。
	ErrCatalogUnavailable = errors.New("order: catalog unavailable")
)

// Service 订单服务契约（对应 order.v1.OrderService 的业务视图）。
//
// 幂等约定：
//   - CreateOrder 以 idempotency_key 幂等，重复调用返回同一订单；
//   - HandlePaymentPaid 以 order_no 幂等，重复调用返回 already_applied。
type Service interface {
	CreateOrder(ctx context.Context, req *orderv1.CreateOrderRequest) (*orderv1.OrderDetail, error)
	GetOrder(ctx context.Context, req *orderv1.GetOrderRequest) (*orderv1.OrderDetail, error)
	ListOrders(ctx context.Context, req *orderv1.ListOrdersRequest) (*orderv1.ListOrdersResponse, error)
	CancelOrder(ctx context.Context, req *orderv1.CancelOrderRequest) (*orderv1.Order, error)
	HandlePaymentPaid(ctx context.Context, req *orderv1.HandlePaymentPaidRequest) (*orderv1.HandlePaymentPaidResponse, error)
}
