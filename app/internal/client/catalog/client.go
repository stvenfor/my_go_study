// Package catalogclient 商品目录服务 gRPC 客户端。
//
// 业务层只依赖本类型（实现 internal/catalog.Service），不得直接使用
// grpc.ClientConn。这里统一负责：连接复用、单次超时、幂等重试、错误映射。
//
// 重试策略：只有声明为幂等的调用（ReserveAndQuote / ConfirmStock /
// ReleaseStock / RestoreStock）才对 Unavailable / DeadlineExceeded 重试一次；
// 其余调用一次失败即返回，避免把下单链路拖成双倍长尾。
package catalogclient

import (
	"context"
	"fmt"
	"strings"
	"time"

	catalogv1 "app/api/gen/go/catalog/v1"
	"app/internal/catalog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// Client 实现 catalog.Service 的远程版本。
type Client struct {
	conn    *grpc.ClientConn
	rpc     catalogv1.CatalogServiceClient
	timeout time.Duration
	// token 内部服务凭证：非空时每次调用带 x-internal-token，跳过用户鉴权。
	token string
}

var _ catalog.Service = (*Client)(nil)

// New 创建客户端。timeout<=0 时使用 800ms 默认值。
func New(addr string, timeout time.Duration, internalToken string) (*Client, error) {
	if strings.TrimSpace(addr) == "" {
		return nil, fmt.Errorf("catalog client: 缺少 catalog_addr")
	}
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("catalog client dial %s: %w", addr, err)
	}
	if timeout <= 0 {
		timeout = 800 * time.Millisecond
	}
	return &Client{conn: conn, rpc: catalogv1.NewCatalogServiceClient(conn), timeout: timeout, token: strings.TrimSpace(internalToken)}, nil
}

// Close 关闭连接。
func (c *Client) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

func (c *Client) GetProduct(ctx context.Context, req *catalogv1.GetProductRequest) (*catalogv1.Product, error) {
	return invoke(ctx, c.timeout, c.token, false, func(ctx context.Context) (*catalogv1.Product, error) {
		return c.rpc.GetProduct(ctx, req)
	})
}

func (c *Client) ListShelfItems(ctx context.Context, req *catalogv1.ListShelfItemsRequest) (*catalogv1.ListShelfItemsResponse, error) {
	return invoke(ctx, c.timeout, c.token, false, func(ctx context.Context) (*catalogv1.ListShelfItemsResponse, error) {
		return c.rpc.ListShelfItems(ctx, req)
	})
}

func (c *Client) BatchGetSkus(ctx context.Context, req *catalogv1.BatchGetSkusRequest) (*catalogv1.BatchGetSkusResponse, error) {
	return invoke(ctx, c.timeout, c.token, false, func(ctx context.Context) (*catalogv1.BatchGetSkusResponse, error) {
		return c.rpc.BatchGetSkus(ctx, req)
	})
}

// ReserveAndQuote 幂等（order_no），网络类错误重试一次。
func (c *Client) ReserveAndQuote(ctx context.Context, req *catalogv1.ReserveAndQuoteRequest) (*catalogv1.ReserveAndQuoteResponse, error) {
	return invoke(ctx, c.timeout, c.token, true, func(ctx context.Context) (*catalogv1.ReserveAndQuoteResponse, error) {
		return c.rpc.ReserveAndQuote(ctx, req)
	})
}

func (c *Client) ConfirmStock(ctx context.Context, req *catalogv1.ConfirmStockRequest) (*catalogv1.StockAck, error) {
	return invoke(ctx, c.timeout, c.token, true, func(ctx context.Context) (*catalogv1.StockAck, error) {
		return c.rpc.ConfirmStock(ctx, req)
	})
}

func (c *Client) ReleaseStock(ctx context.Context, req *catalogv1.ReleaseStockRequest) (*catalogv1.StockAck, error) {
	return invoke(ctx, c.timeout, c.token, true, func(ctx context.Context) (*catalogv1.StockAck, error) {
		return c.rpc.ReleaseStock(ctx, req)
	})
}

func (c *Client) RestoreStock(ctx context.Context, req *catalogv1.RestoreStockRequest) (*catalogv1.StockAck, error) {
	return invoke(ctx, c.timeout, c.token, true, func(ctx context.Context) (*catalogv1.StockAck, error) {
		return c.rpc.RestoreStock(ctx, req)
	})
}

func (c *Client) GetReservation(ctx context.Context, req *catalogv1.GetReservationRequest) (*catalogv1.StockReservation, error) {
	return invoke(ctx, c.timeout, c.token, false, func(ctx context.Context) (*catalogv1.StockReservation, error) {
		return c.rpc.GetReservation(ctx, req)
	})
}

func (c *Client) CreateProduct(ctx context.Context, req *catalogv1.CreateProductRequest) (*catalogv1.Product, error) {
	return invoke(ctx, c.timeout, c.token, false, func(ctx context.Context) (*catalogv1.Product, error) {
		return c.rpc.CreateProduct(ctx, req)
	})
}

func (c *Client) CreateSku(ctx context.Context, req *catalogv1.CreateSkuRequest) (*catalogv1.Sku, error) {
	return invoke(ctx, c.timeout, c.token, false, func(ctx context.Context) (*catalogv1.Sku, error) {
		return c.rpc.CreateSku(ctx, req)
	})
}

// invoke 统一超时 + 幂等重试 + 错误映射。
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

// mapError 把 gRPC 状态映射为 catalog 领域错误，调用方据此决定是否重试/提示。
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
		return fmt.Errorf("%w: %s", catalog.ErrProductNotFound, st.Message())
	case codes.InvalidArgument:
		return fmt.Errorf("%w: %s", catalog.ErrInvalidArgument, st.Message())
	case codes.FailedPrecondition:
		switch {
		case strings.Contains(st.Message(), reasonStockShort):
			return fmt.Errorf("%w: %s", catalog.ErrStockShort, st.Message())
		case strings.Contains(st.Message(), reasonProductOffline), strings.Contains(st.Message(), reasonSKUOffShelf):
			return fmt.Errorf("%w: %s", catalog.ErrProductOffline, st.Message())
		case strings.Contains(st.Message(), reasonMultiStore):
			return fmt.Errorf("%w: %s", catalog.ErrStoreMismatch, st.Message())
		}
	}
	return err
}

// 与 server 侧约定的 reason 前缀（gRPC Message 里携带）。
const (
	reasonStockShort     = "STOCK_SHORT"
	reasonProductOffline = "PRODUCT_OFFLINE"
	reasonSKUOffShelf    = "SKU_OFF_SHELF"
	reasonMultiStore     = "MULTI_STORE"
)
