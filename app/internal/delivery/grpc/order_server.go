// order_server.go 订单域 gRPC 入口。
//
// 读写路径都直连 mall.Service（同库）；HandlePaymentPaid 由 worker 在
// mall_split.mode=full 时调用，替代进程内 mall.Service 的支付履约。
package grpcdelivery

import (
	"context"
	"strconv"
	"strings"
	"time"

	orderv1 "app/api/gen/go/order/v1"
	"app/internal/mall"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"model/entity"
)

// OrderServer 实现 order.v1.OrderServiceServer。
type OrderServer struct {
	orderv1.UnimplementedOrderServiceServer
	svc *mall.Service
	// repo 用于履约前的只读状态判断：GetOrder 会触发「超时惰性取消」，
	// 放在支付确认前会把「渠道已收款但订单刚过期」直接取消掉。
	repo mall.Repository
}

// NewOrderServer 创建。svc 为 nil 时所有 RPC 返回 Unavailable。
func NewOrderServer(svc *mall.Service, repo mall.Repository) *OrderServer {
	return &OrderServer{svc: svc, repo: repo}
}

func (s *OrderServer) ready() error {
	if s == nil || s.svc == nil {
		return status.Error(codes.Unavailable, "order service 未装配")
	}
	return nil
}

func (s *OrderServer) CreateOrder(ctx context.Context, req *orderv1.CreateOrderRequest) (*orderv1.OrderDetail, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	lines := make([]mall.CreateOrderLine, 0, len(req.GetItems()))
	for _, it := range req.GetItems() {
		lines = append(lines, mall.CreateOrderLine{SKUID: it.GetSkuId(), Qty: int(it.GetQty())})
	}
	// 说明：PaymentMode / PointsDeduct 由 mall 内部按 SKU 与用户积分策略决定，
	// 当前不复用 proto 入参，避免出现「协议允许、实现忽略」的假契约。
	detail, err := s.svc.CreateOrder(ctx, req.GetBuyerUserId(), mall.CreateOrderInput{
		IdempotencyKey:  req.GetIdempotencyKey(),
		StoreID:         int(req.GetStoreId()),
		Lines:           lines,
		ReceiverName:    req.GetReceiverName(),
		ReceiverPhone:   req.GetReceiverPhone(),
		ReceiverAddress: req.GetReceiverAddress(),
	})
	if err != nil {
		return nil, mapMallError(err)
	}
	return orderDetailToProto(detail), nil
}

func (s *OrderServer) GetOrder(ctx context.Context, req *orderv1.GetOrderRequest) (*orderv1.OrderDetail, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	detail, err := s.svc.GetOrder(ctx, req.GetBuyerUserId(), req.GetOrderId())
	if err != nil {
		return nil, mapMallError(err)
	}
	return orderDetailToProto(detail), nil
}

func (s *OrderServer) ListOrders(ctx context.Context, req *orderv1.ListOrdersRequest) (*orderv1.ListOrdersResponse, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	statuses := make([]int16, 0, len(req.GetStatuses()))
	for _, st := range req.GetStatuses() {
		statuses = append(statuses, int16(st))
	}
	items, total, err := s.svc.ListOrders(ctx, req.GetBuyerUserId(), statuses, int(req.GetPage()), int(req.GetSize()))
	if err != nil {
		return nil, mapMallError(err)
	}
	out := &orderv1.ListOrdersResponse{Total: total}
	for _, it := range items {
		out.Orders = append(out.Orders, &orderv1.Order{
			OrderId:       it.OrderID,
			OrderNo:       it.OrderNo,
			StoreId:       int32(it.StoreID),
			Status:        int32(it.Status),
			Amount:        it.Amount,
			CreatedAtUnix: it.CreatedAt.Unix(),
			PaidAtUnix:    unixOrZero(it.PayDeadlineAt),
		})
	}
	return out, nil
}

func (s *OrderServer) CancelOrder(ctx context.Context, req *orderv1.CancelOrderRequest) (*orderv1.Order, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	o, err := s.svc.CancelOrder(ctx, req.GetBuyerUserId(), req.GetOrderId())
	if err != nil {
		return nil, mapMallError(err)
	}
	return orderToProto(*o), nil
}

// HandlePaymentPaid 支付后履约（worker 在 full 模式下调用）。
//
// 幂等：重复调用只会在 SettleChannelPaid 的内层事务里命中「已支付」分支，
// 并通过 already_applied 告知调用方。
func (s *OrderServer) HandlePaymentPaid(ctx context.Context, req *orderv1.HandlePaymentPaidRequest) (*orderv1.HandlePaymentPaidResponse, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if s.repo == nil {
		return nil, status.Error(codes.Unavailable, "order repository 未装配")
	}
	orderID := req.GetOrderId()
	if orderID <= 0 {
		return nil, status.Error(codes.InvalidArgument, "order_id 必填")
	}
	userID := strings.TrimSpace(req.GetUserId())
	if userID == "" {
		return nil, status.Error(codes.InvalidArgument, "user_id 必填")
	}
	channelName := strings.TrimSpace(req.GetChannelName())
	if channelName == "" {
		return nil, status.Error(codes.InvalidArgument, "channel_name 必填")
	}
	order, err := s.repo.GetOrder(ctx, orderID)
	if err != nil {
		return nil, mapMallError(err)
	}
	if order.BuyerUserID != userID {
		return nil, status.Error(codes.PermissionDenied, "订单归属与支付用户不一致")
	}
	already := order.Status == entity.MallOrderPaid || order.Status == entity.MallOrderFulfilled

	rec := &entity.WysPaymentRecord{
		OutTradeNo: req.GetOutTradeNo(),
		UserID:     userID,
		Channel:    channelName,
		AmountFen:  req.GetAmountFen(),
		RefType:    entity.PaymentRefMallOrder,
		RefID:      strconv.FormatInt(orderID, 10),
	}
	if t := strings.TrimSpace(req.GetChannelTradeNo()); t != "" {
		rec.ChannelTradeNo = &t
	}
	if err := s.svc.SettleChannelPaid(ctx, rec.RefType, rec.RefID, rec); err != nil {
		return nil, mapMallError(err)
	}
	detail, err := s.svc.GetOrder(ctx, userID, orderID)
	if err != nil {
		return nil, mapMallError(err)
	}
	return &orderv1.HandlePaymentPaidResponse{AlreadyApplied: already, Order: orderToProto(detail.Order)}, nil
}

// ---- 映射 ----

func orderToProto(o entity.WysMallOrder) *orderv1.Order {
	out := &orderv1.Order{
		OrderId:         o.OrderID,
		OrderNo:         o.OrderNo,
		StoreId:         int32(o.StoreID),
		BuyerUserId:     o.BuyerUserID,
		Status:          int32(o.Status),
		Amount:          o.Amount,
		TotalPoints:     o.TotalPoints,
		PaymentMode:     int32(o.PaymentMode),
		CreatedAtUnix:   o.CreatedAt.Unix(),
		UpdatedAtUnix:   o.UpdatedAt.Unix(),
		ReceiverName:    derefString(o.ReceiverName),
		ReceiverPhone:   derefString(o.ReceiverPhone),
		ReceiverAddress: derefString(o.ReceiverAddress),
	}
	if o.PaymentChannel != nil {
		ch := int32(*o.PaymentChannel)
		out.PaymentChannel = &ch
	}
	if o.PaidAt != nil {
		out.PaidAtUnix = o.PaidAt.Unix()
	}
	return out
}

func orderDetailToProto(d *entity.MallOrderDetail) *orderv1.OrderDetail {
	if d == nil {
		return nil
	}
	out := &orderv1.OrderDetail{Order: orderToProto(d.Order)}
	for _, it := range d.Items {
		item := &orderv1.OrderItem{
			ItemId:       it.ItemID,
			SkuId:        it.SKUID,
			ProductId:    it.ProductID,
			Kind:         int32(it.Kind),
			ProductTitle: it.ProductTitle,
			SpecsJson:    string(it.Specs),
			UnitPrice:    it.Price,
			UnitPoints:   it.PricePoints,
			Qty:          int32(it.Qty),
			ReturnedQty:  int32(it.ReturnedQty),
			LineAmount:   it.LineAmount,
			LinePoints:   it.LinePoints,
		}
		if it.CoverURL != nil {
			item.CoverUrl = *it.CoverURL
		}
		out.Items = append(out.Items, item)
	}
	return out
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func unixOrZero(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.Unix()
}
