// Package catalog 商品目录域（商品 / SKU / 库存）的对外契约。
//
// P0 阶段只冻结接口与依赖规则，不改任何业务实现：
//   - 实现仍留在 internal/mall（下单/支付/售后整体未搬动）；
//   - P1 由 gRPC server 与 mall 适配器共同实现本接口，api/worker 逐步改为依赖它；
//   - 所有权：本域独占 wys_mall_product / wys_mall_sku / wys_mall_stock_log
//     以及库存预留表；internal/order 不得直接读写这些表。
//
// 依赖规则（由 scripts/check-module-boundaries.sh 机检）：
//   - 本包只放契约，不得 import internal/order（禁止反向依赖）与 internal/mall；
//   - 本包不得出现订单域表名（订单 / 支付 / 售后表，见 order 包的所有权声明）。
package catalog

import (
	"context"
	"errors"

	catalogv1 "app/api/gen/go/catalog/v1"
)

// 领域错误：P1 的 gRPC server 把它们映射成 FailedPrecondition 等状态码，
// 调用方据此区分「业务拒绝（不重试）」与「临时故障（幂等接口可重试）」。
var (
	ErrProductOffline      = errors.New("catalog: product offline")
	ErrProductNotFound     = errors.New("catalog: product not found")
	ErrSkuNotFound         = errors.New("catalog: sku not found")
	ErrStockShort          = errors.New("catalog: stock short")
	ErrReservationNotFound = errors.New("catalog: reservation not found")
	ErrInvalidArgument     = errors.New("catalog: invalid argument")
	// ErrStoreMismatch 预留/下单请求里的门店与 SKU 归属不一致（一笔单只能是一个门店）。
	ErrStoreMismatch = errors.New("catalog: store mismatch")
)

// Service 商品目录服务契约（对应 catalog.v1.CatalogService 的业务视图）。
//
// 金额字段一律为 decimal 字符串，调用方不得转 float 参与计算。
type Service interface {
	GetProduct(ctx context.Context, req *catalogv1.GetProductRequest) (*catalogv1.Product, error)
	ListShelfItems(ctx context.Context, req *catalogv1.ListShelfItemsRequest) (*catalogv1.ListShelfItemsResponse, error)
	BatchGetSkus(ctx context.Context, req *catalogv1.BatchGetSkusRequest) (*catalogv1.BatchGetSkusResponse, error)

	// ReserveAndQuote 下单唯一入口：价格快照 + 库存预留，order_no 为幂等键。
	ReserveAndQuote(ctx context.Context, req *catalogv1.ReserveAndQuoteRequest) (*catalogv1.ReserveAndQuoteResponse, error)
	// ConfirmStock 支付成功后确认扣减；重复调用返回 already_applied。
	ConfirmStock(ctx context.Context, req *catalogv1.ConfirmStockRequest) (*catalogv1.StockAck, error)
	// ReleaseStock 取消/超时释放预留；重复调用返回 already_applied。
	ReleaseStock(ctx context.Context, req *catalogv1.ReleaseStockRequest) (*catalogv1.StockAck, error)
	// RestoreStock 售后回补；items 为空表示按原预留全额回补。
	RestoreStock(ctx context.Context, req *catalogv1.RestoreStockRequest) (*catalogv1.StockAck, error)
	GetReservation(ctx context.Context, req *catalogv1.GetReservationRequest) (*catalogv1.StockReservation, error)

	CreateProduct(ctx context.Context, req *catalogv1.CreateProductRequest) (*catalogv1.Product, error)
	CreateSku(ctx context.Context, req *catalogv1.CreateSkuRequest) (*catalogv1.Sku, error)
}
