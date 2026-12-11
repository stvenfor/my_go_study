// catalog_server.go 商品目录域 gRPC 入口。
//
// P1 范围：只读 RPC 直连 mall.Service（同进程、同库），先把 gRPC 边界跑通；
// 库存三段式（ReserveAndQuote / ConfirmStock / ReleaseStock / RestoreStock）
// 与 GetReservation 在 P3 接入预留表后实现，管理写入在 P2 后补。
// 未实现的 RPC 明确返回 Unimplemented，不做「假成功」。
package grpcdelivery

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	catalogv1 "app/api/gen/go/catalog/v1"
	"app/internal/mall"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"model/entity"
)

// CatalogServer 实现 catalog.v1.CatalogServiceServer。
type CatalogServer struct {
	catalogv1.UnimplementedCatalogServiceServer
	svc  *mall.Service
	repo mall.Repository
	resv *mall.ReservationRepository
}

// NewCatalogServer 创建。svc 为 nil 时所有 RPC 返回 Unavailable。
func NewCatalogServer(svc *mall.Service, repo mall.Repository, resv *mall.ReservationRepository) *CatalogServer {
	return &CatalogServer{svc: svc, repo: repo, resv: resv}
}

func (s *CatalogServer) ready() error {
	if s == nil || s.svc == nil {
		return status.Error(codes.Unavailable, "catalog service 未装配")
	}
	return nil
}

func (s *CatalogServer) GetProduct(ctx context.Context, req *catalogv1.GetProductRequest) (*catalogv1.Product, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if req.GetProductId() <= 0 {
		return nil, status.Error(codes.InvalidArgument, "product_id 必填")
	}

	// 管理侧需要看下架商品：直连仓储，避免被 GetShelfProduct 的下架过滤挡掉。
	if req.GetIncludeOffShelf() {
		p, err := s.repo.GetProduct(ctx, req.GetProductId())
		if err != nil {
			return nil, mapMallError(err)
		}
		skus, err := s.repo.ListOnShelfSKUs(ctx, p.ProductID)
		if err != nil {
			return nil, mapMallError(err)
		}
		out := productToProto(*p)
		for _, sku := range skus {
			out.Skus = append(out.Skus, skuToProto(sku))
		}
		return out, nil
	}

	detail, err := s.svc.GetShelfProduct(ctx, int(req.GetStoreId()), req.GetProductId())
	if err != nil {
		return nil, mapMallError(err)
	}
	out := productToProto(detail.Product)
	for i := range detail.SKUs {
		offer := detail.SKUs[i]
		out.Skus = append(out.Skus, &catalogv1.Sku{
			SkuId:        offer.SKUID,
			ProductId:    detail.Product.ProductID,
			Title:        offer.Title,
			SpecsJson:    string(offer.Specs),
			Price:        offer.Price,
			PricePoints:  offer.PricePoints,
			StockQty:     int64(offer.StockQty),
			AvailableQty: int64(offer.StockQty),
			Status:       int32(detail.Product.Status),
		})
	}
	return out, nil
}

func (s *CatalogServer) ListShelfItems(ctx context.Context, req *catalogv1.ListShelfItemsRequest) (*catalogv1.ListShelfItemsResponse, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	items, total, err := s.svc.ListShelfItems(ctx, int(req.GetStoreId()), int(req.GetPage()), int(req.GetSize()))
	if err != nil {
		return nil, mapMallError(err)
	}
	out := &catalogv1.ListShelfItemsResponse{Total: total}
	for _, it := range items {
		out.Items = append(out.Items, &catalogv1.ShelfItem{
			ProductId:   it.ProductID,
			SkuId:       it.SKUID,
			Title:       it.Title,
			CoverUrl:    it.CoverURL,
			CoverAspect: it.CoverAspect,
			Price:       it.Price,
			PricePoints: it.PricePoints,
			// P3 接入预留表后由 available_qty 提供；当前货架聚合查询不含实时库存。
			AvailableQty: 0,
		})
	}
	return out, nil
}

func (s *CatalogServer) BatchGetSkus(ctx context.Context, req *catalogv1.BatchGetSkusRequest) (*catalogv1.BatchGetSkusResponse, error) {
	if s == nil || s.repo == nil {
		return nil, status.Error(codes.Unavailable, "catalog repository 未装配")
	}
	out := &catalogv1.BatchGetSkusResponse{}
	for _, id := range req.GetSkuIds() {
		if id <= 0 {
			continue
		}
		sku, err := s.repo.GetSKU(ctx, id)
		if err != nil {
			if errors.Is(err, mall.ErrNotFound) {
				continue // 批量接口容忍个别缺失，由调用方按返回集合判断
			}
			return nil, mapMallError(err)
		}
		out.Skus = append(out.Skus, skuToProto(*sku))
	}
	return out, nil
}

// ---- P3：库存三段式 ----

// ReserveAndQuote 下单入口：占库存 + 返回价格快照，order_no 幂等。
func (s *CatalogServer) ReserveAndQuote(ctx context.Context, req *catalogv1.ReserveAndQuoteRequest) (*catalogv1.ReserveAndQuoteResponse, error) {
	if s == nil || s.resv == nil || s.repo == nil {
		return nil, status.Error(codes.Unavailable, "库存预留仓储未装配")
	}
	orderNo := strings.TrimSpace(req.GetOrderNo())
	if orderNo == "" {
		return nil, status.Error(codes.InvalidArgument, "order_no 必填")
	}
	if len(req.GetItems()) == 0 {
		return nil, status.Error(codes.InvalidArgument, "items 不能为空")
	}
	items := make([]mall.ReservationItem, 0, len(req.GetItems()))
	for _, it := range req.GetItems() {
		if it.GetSkuId() <= 0 || it.GetQty() <= 0 {
			return nil, status.Error(codes.InvalidArgument, "sku_id / qty 非法")
		}
		items = append(items, mall.ReservationItem{SKUID: it.GetSkuId(), Qty: int(it.GetQty())})
	}
	// 门店归属 + 上下架在这里校验：full 模式下订单服务不再读商品表，
	// 若这里不拦，「跨店下单」「买下架商品」会一路走到预留成功。
	for _, it := range items {
		sku, err := s.repo.GetSKU(ctx, it.SKUID)
		if err != nil {
			return nil, mapMallError(err)
		}
		p, err := s.repo.GetProduct(ctx, sku.ProductID)
		if err != nil {
			return nil, mapMallError(err)
		}
		if req.GetStoreId() > 0 && p.StoreID != int(req.GetStoreId()) {
			return nil, status.Error(codes.FailedPrecondition, "MULTI_STORE: SKU 不属于该门店")
		}
		if p.Status != entity.MallProductOnShelf || sku.Status != entity.MallSKUOn {
			return nil, status.Error(codes.FailedPrecondition, "SKU_OFF_SHELF: 商品已下架")
		}
	}
	ttl := time.Duration(req.GetReserveTtlSeconds()) * time.Second
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}

	rows, _, err := s.resv.Reserve(ctx, orderNo, items, time.Now().Add(ttl))
	if err != nil {
		return nil, mapMallError(err)
	}

	// 报价以「预留行」为准：重复调用时数量与首次一致，不会因请求体变化而漂移。
	out := &catalogv1.ReserveAndQuoteResponse{}
	if len(rows) > 0 {
		out.ReservationId = strconv.FormatInt(rows[0].ReservationID, 10)
		out.ExpiresAtUnix = rows[0].ExpiresAt.Unix()
	}
	productCache := map[int64]*entity.WysMallProduct{}
	var totalCents int64
	var totalPoints int64
	for _, row := range rows {
		sku, err := s.repo.GetSKU(ctx, row.SKUID)
		if err != nil {
			return nil, mapMallError(err)
		}
		product, ok := productCache[sku.ProductID]
		if !ok {
			if p, pErr := s.repo.GetProduct(ctx, sku.ProductID); pErr == nil {
				product = p
				productCache[sku.ProductID] = p
			}
		}
		title := sku.Title
		kind := int32(0)
		cover := ""
		if product != nil {
			title = product.Title
			kind = int32(product.Kind)
			if product.CoverURL != nil {
				cover = *product.CoverURL
			}
		}
		unitCents, err := decimalToCents(sku.Price)
		if err != nil {
			return nil, status.Error(codes.Internal, "商品价格格式非法: "+sku.Price)
		}
		lineCents := unitCents * int64(row.Qty)
		linePoints := sku.PricePoints * int64(row.Qty)
		totalCents += lineCents
		totalPoints += linePoints
		out.Lines = append(out.Lines, &catalogv1.QuoteLine{
			SkuId:        row.SKUID,
			ProductId:    sku.ProductID,
			Kind:         kind,
			ProductTitle: title,
			CoverUrl:     cover,
			SpecsJson:    string(sku.Specs),
			UnitPrice:    sku.Price,
			UnitPoints:   sku.PricePoints,
			Qty:          int32(row.Qty),
			LineAmount:   centsToDecimal(lineCents),
			LinePoints:   linePoints,
		})
	}
	out.TotalAmount = centsToDecimal(totalCents)
	out.TotalPoints = totalPoints
	return out, nil
}

func (s *CatalogServer) ConfirmStock(ctx context.Context, req *catalogv1.ConfirmStockRequest) (*catalogv1.StockAck, error) {
	if s == nil || s.resv == nil {
		return nil, status.Error(codes.Unavailable, "库存预留仓储未装配")
	}
	orderNo := strings.TrimSpace(req.GetOrderNo())
	if orderNo == "" {
		return nil, status.Error(codes.InvalidArgument, "order_no 必填")
	}
	applied, err := s.resv.Confirm(ctx, orderNo, "system:catalog")
	if err != nil {
		return nil, mapMallError(err)
	}
	return &catalogv1.StockAck{AlreadyApplied: !applied}, nil
}

func (s *CatalogServer) ReleaseStock(ctx context.Context, req *catalogv1.ReleaseStockRequest) (*catalogv1.StockAck, error) {
	if s == nil || s.resv == nil {
		return nil, status.Error(codes.Unavailable, "库存预留仓储未装配")
	}
	orderNo := strings.TrimSpace(req.GetOrderNo())
	if orderNo == "" {
		return nil, status.Error(codes.InvalidArgument, "order_no 必填")
	}
	applied, err := s.resv.Release(ctx, orderNo, req.GetReason())
	if err != nil {
		return nil, mapMallError(err)
	}
	return &catalogv1.StockAck{AlreadyApplied: !applied}, nil
}

// RestoreStock 售后回补：仍由 mall 内部售后事务处理，避免与现有逻辑双写。
func (s *CatalogServer) RestoreStock(context.Context, *catalogv1.RestoreStockRequest) (*catalogv1.StockAck, error) {
	return nil, status.Error(codes.Unimplemented, "售后回补仍在 mall 售后事务内，后续单独迁移")
}

func (s *CatalogServer) GetReservation(ctx context.Context, req *catalogv1.GetReservationRequest) (*catalogv1.StockReservation, error) {
	if s == nil || s.resv == nil {
		return nil, status.Error(codes.Unavailable, "库存预留仓储未装配")
	}
	orderNo := strings.TrimSpace(req.GetOrderNo())
	if orderNo == "" {
		return nil, status.Error(codes.InvalidArgument, "order_no 必填")
	}
	rows, err := s.resv.Get(ctx, orderNo)
	if err != nil {
		return nil, mapMallError(err)
	}
	if len(rows) == 0 {
		return nil, status.Error(codes.NotFound, "预留不存在")
	}
	out := &catalogv1.StockReservation{
		ReservationId: strconv.FormatInt(rows[0].ReservationID, 10),
		OrderNo:       rows[0].OrderNo,
		Status:        reservationStatusName(rows[0].Status),
		ExpiresAtUnix: rows[0].ExpiresAt.Unix(),
		CreatedAtUnix: rows[0].CreatedAt.Unix(),
	}
	for _, row := range rows {
		out.Items = append(out.Items, &catalogv1.SkuQuantity{SkuId: row.SKUID, Qty: int32(row.Qty)})
	}
	return out, nil
}

func reservationStatusName(st int16) string {
	switch st {
	case mall.ReservationReserved:
		return "reserved"
	case mall.ReservationConfirmed:
		return "confirmed"
	case mall.ReservationReleased:
		return "released"
	case mall.ReservationExpired:
		return "expired"
	default:
		return "unknown"
	}
}

// decimalToCents "12.34" -> 1234，避免浮点误差。
func decimalToCents(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	parts := strings.SplitN(s, ".", 2)
	whole, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return 0, err
	}
	var frac int64
	if len(parts) == 2 {
		f := parts[1]
		if len(f) > 2 {
			f = f[:2]
		}
		for len(f) < 2 {
			f += "0"
		}
		frac, err = strconv.ParseInt(f, 10, 64)
		if err != nil {
			return 0, err
		}
	}
	v := whole*100 + frac
	if neg {
		v = -v
	}
	return v, nil
}

func centsToDecimal(c int64) string {
	neg := c < 0
	if neg {
		c = -c
	}
	s := fmt.Sprintf("%d.%02d", c/100, c%100)
	if neg {
		return "-" + s
	}
	return s
}

func (s *CatalogServer) CreateProduct(context.Context, *catalogv1.CreateProductRequest) (*catalogv1.Product, error) {
	return nil, status.Error(codes.Unimplemented, "商品创建（管理侧）尚未启用")
}

func (s *CatalogServer) CreateSku(context.Context, *catalogv1.CreateSkuRequest) (*catalogv1.Sku, error) {
	return nil, status.Error(codes.Unimplemented, "SKU 创建（管理侧）尚未启用")
}

// ---- 映射 ----

func productToProto(p entity.WysMallProduct) *catalogv1.Product {
	out := &catalogv1.Product{
		ProductId:     p.ProductID,
		StoreId:       int32(p.StoreID),
		Kind:          int32(p.Kind),
		Title:         p.Title,
		CoverAspect:   p.CoverAspect,
		Status:        int32(p.Status),
		CreatedAtUnix: p.CreatedAt.Unix(),
		UpdatedAtUnix: p.UpdatedAt.Unix(),
	}
	if p.CategoryID != nil {
		out.CategoryId = p.CategoryID
	}
	if p.CoverURL != nil {
		out.CoverUrl = *p.CoverURL
	}
	return out
}

func skuToProto(sku entity.WysMallSKU) *catalogv1.Sku {
	out := &catalogv1.Sku{
		SkuId:        sku.SKUID,
		ProductId:    sku.ProductID,
		Title:        sku.Title,
		SpecsJson:    string(sku.Specs),
		Price:        sku.Price,
		PricePoints:  sku.PricePoints,
		StockQty:     int64(sku.StockQty),
		LockedQty:    int64(sku.LockedQty),
		AvailableQty: int64(sku.StockQty - sku.LockedQty),
		Status:       int32(sku.Status),
	}
	if sku.ContentURL != nil {
		out.ImageUrl = *sku.ContentURL
	}
	return out
}

// mapMallError 把 mall 领域错误映射成 gRPC 状态码。
// reason 前缀供客户端 mapError 识别（见 internal/client/catalog）。
func mapMallError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, mall.ErrNotFound):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, mall.ErrStockInsufficient), errors.Is(err, mall.ErrCodeInsufficient):
		return status.Error(codes.FailedPrecondition, "STOCK_SHORT: "+err.Error())
	case errors.Is(err, mall.ErrSKUOffShelf):
		return status.Error(codes.FailedPrecondition, "SKU_OFF_SHELF: "+err.Error())
	case errors.Is(err, mall.ErrMultiStore):
		return status.Error(codes.FailedPrecondition, "MULTI_STORE: "+err.Error())
	case errors.Is(err, mall.ErrForbidden):
		return status.Error(codes.PermissionDenied, err.Error())
	case errors.Is(err, mall.ErrInvalidKind), errors.Is(err, mall.ErrKindMismatch),
		errors.Is(err, mall.ErrInvalidPrice), errors.Is(err, mall.ErrInvalidQty),
		errors.Is(err, mall.ErrInvalidChannel), errors.Is(err, mall.ErrNeedAddress),
		errors.Is(err, mall.ErrInvalidIdempotency),
		errors.Is(err, mall.ErrInvalidTitle), errors.Is(err, mall.ErrInvalidStatus),
		errors.Is(err, mall.ErrPaymentModeMixed):
		return status.Error(codes.InvalidArgument, err.Error())
	default:
		return status.Error(codes.Internal, err.Error())
	}
}
