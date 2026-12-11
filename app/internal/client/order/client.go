// Package orderclient 订单服务 gRPC 客户端。
//
// 业务层只依赖本类型（实现 internal/order.Service），不得直接使用 grpc.ClientConn。
// 幂等语义：CreateOrder（idempotency_key）与 HandlePaymentPaid（order_no）
// 允许对网络类错误重试一次；查询类不重试。
package orderclient

import (
	"context"
	"fmt"
	"strings"
	"time"

	orderv1 "app/api/gen/go/order/v1"
	"app/internal/order"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// Client 实现 order.Service 的远程版本。
type Client struct {
	conn    *grpc.ClientConn
	rpc     orderv1.OrderServiceClient
	timeout time.Duration
	// token 内部服务凭证：非空时每次调用带 x-internal-token，跳过用户鉴权。
	token string
}

var _ order.Service = (*Client)(nil)

// New 创建客户端。timeout<=0 时使用 800ms 默认值。
func New(addr string, timeout time.Duration, internalToken string) (*Client, error) {
	if strings.TrimSpace(addr) == "" {
		return nil, fmt.Errorf("order client: 缺少 order_addr")
	}
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("order client dial %s: %w", addr, err)
	}
	if timeout <= 0 {
		timeout = 800 * time.Millisecond
	}
	return &Client{conn: conn, rpc: orderv1.NewOrderServiceClient(conn), timeout: timeout, token: strings.TrimSpace(internalToken)}, nil
}

// Close 关闭连接。
func (c *Client) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

// CreateOrder 幂等（idempotency_key），网络类错误重试一次。
func (c *Client) CreateOrder(ctx context.Context, req *orderv1.CreateOrderRequest) (*orderv1.OrderDetail, error) {
	return invoke(ctx, c.timeout, c.token, true, func(ctx context.Context) (*orderv1.OrderDetail, error) {
		return c.rpc.CreateOrder(ctx, req)
	})
}

func (c *Client) GetOrder(ctx context.Context, req *orderv1.GetOrderRequest) (*orderv1.OrderDetail, error) {
	return invoke(ctx, c.timeout, c.token, false, func(ctx context.Context) (*orderv1.OrderDetail, error) {
		return c.rpc.GetOrder(ctx, req)
	})
}

func (c *Client) ListOrders(ctx context.Context, req *orderv1.ListOrdersRequest) (*orderv1.ListOrdersResponse, error) {
	return invoke(ctx, c.timeout, c.token, false, func(ctx context.Context) (*orderv1.ListOrdersResponse, error) {
		return c.rpc.ListOrders(ctx, req)
	})
}

func (c *Client) CancelOrder(ctx context.Context, req *orderv1.CancelOrderRequest) (*orderv1.Order, error) {
	return invoke(ctx, c.timeout, c.token, false, func(ctx context.Context) (*orderv1.Order, error) {
		return c.rpc.CancelOrder(ctx, req)
	})
}

// HandlePaymentPaid 幂等（order_no），网络类错误重试一次。
func (c *Client) HandlePaymentPaid(ctx context.Context, req *orderv1.HandlePaymentPaidRequest) (*orderv1.HandlePaymentPaidResponse, error) {
	return invoke(ctx, c.timeout, c.token, true, func(ctx context.Context) (*orderv1.HandlePaymentPaidResponse, error) {
		return c.rpc.HandlePaymentPaid(ctx, req)
	})
}

func invoke[T any](ctx context.Context, timeout time.Duration, token string, idempotent bool, fn func(context.Context) (*T, error)) (*T, error) {
	if token != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "x-internal-token", token)
	}
	attempts := 1
	if idempotent {
		attempts = 2
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		cctx, cancel := context.WithTimeout(ctx, timeout)
		out, err := fn(cctx)
		cancel()
		if err == nil {
			return out, nil
		}
		lastErr = err
		if !idempotent || !retryable(err) || ctx.Err() != nil {
			break
		}
	}
	return nil, mapError(lastErr)
}

func retryable(err error) bool {
	switch status.Code(err) {
	case codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted:
		return true
	default:
		return false
	}
}

// mapError 把 gRPC 状态映射为 order 领域错误。
func mapError(err error) error {
	if err == nil {
		return nil
	}
	st, ok := status.FromError(err)
	if !ok {
		return err
	}
	switch st.Code() {
	case codes.NotFound:
		return fmt.Errorf("%w: %s", order.ErrOrderNotFound, st.Message())
	case codes.InvalidArgument:
		return fmt.Errorf("%w: %s", order.ErrInvalidArgument, st.Message())
	case codes.FailedPrecondition:
		return fmt.Errorf("%w: %s", order.ErrOrderNotPayable, st.Message())
	case codes.Unavailable:
		return fmt.Errorf("%w: %s", order.ErrCatalogUnavailable, st.Message())
	}
	return err
}
