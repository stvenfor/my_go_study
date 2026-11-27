// aftersales_service.go 商城售后：退货政策、退货单、发货、原路退款与后台管理。
package mall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"app/internal/access"
	"github.com/google/uuid"
	"model/entity"
)

// 退货不可用原因码（稳定字符串，前端/日志可依赖）。
const (
	ReturnReasonOrderNotPaid     = "order_not_paid"
	ReturnReasonNoPolicy         = "no_policy"
	ReturnReasonNotReturnable    = "not_returnable"
	ReturnReasonNoSignedShipment = "no_signed_shipment"
	ReturnReasonWindowExpired    = "window_expired"
	ReturnReasonActiveExists     = "active_return_exists"
	ReturnReasonFullyReturned    = "fully_returned"
	ReturnReasonInvalid          = "invalid"
)

// ReturnEligibilityInput 纯函数入参：不查库，便于表驱动测试。
type ReturnEligibilityInput struct {
	Order           *entity.WysMallOrder
	Items           []entity.WysMallOrderItem
	Shipment        *entity.WysMallShipment
	Policy          *entity.WysMallReturnPolicy
	ExistingReturns []entity.WysMallReturn
	Now             time.Time
}

// ReturnDecision 可退性判定结果。
type ReturnDecision struct {
	Allowed        bool
	ReasonCode     string
	RequiresReview bool
	Deadline       *time.Time
}

// CheckReturnEligibility 订单/签收/政策/窗口/进行中售后五项全过才允许。
// 缺数据一律拒绝：没有政策不等于默认可退。
func CheckReturnEligibility(in ReturnEligibilityInput) ReturnDecision {
	now := in.Now
	if now.IsZero() {
		now = time.Now()
	}
	if in.Order == nil {
		return ReturnDecision{ReasonCode: ReturnReasonInvalid}
	}
	if in.Order.Status != entity.MallOrderPaid && in.Order.Status != entity.MallOrderFulfilled {
		return ReturnDecision{ReasonCode: ReturnReasonOrderNotPaid}
	}
	for _, r := range in.ExistingReturns {
		if !entity.MallReturnTerminal(r.Status) {
			return ReturnDecision{ReasonCode: ReturnReasonActiveExists}
		}
	}
	allReturned := len(in.Items) > 0
	for _, it := range in.Items {
		if it.ReturnedQty < it.Qty {
			allReturned = false
			break
		}
	}
	if allReturned {
		return ReturnDecision{ReasonCode: ReturnReasonFullyReturned}
	}
	if in.Policy == nil {
		return ReturnDecision{ReasonCode: ReturnReasonNoPolicy}
	}
	if in.Policy.Returnable != 1 {
		return ReturnDecision{ReasonCode: ReturnReasonNotReturnable}
	}
	hasPhysical := false
	for _, it := range in.Items {
		if it.Kind == entity.MallKindPhysical {
			hasPhysical = true
			break
		}
	}
	base := in.Order.PaidAt
	if base == nil {
		t := in.Order.CreatedAt
		base = &t
	}
	if hasPhysical {
		if in.Shipment == nil || in.Shipment.Status != entity.MallShipmentReceived || in.Shipment.ReceivedAt == nil {
			return ReturnDecision{ReasonCode: ReturnReasonNoSignedShipment}
		}
		base = in.Shipment.ReceivedAt
	}
	deadline := base.Add(time.Duration(in.Policy.WindowDays) * 24 * time.Hour)
	if now.After(deadline) {
		return ReturnDecision{ReasonCode: ReturnReasonWindowExpired, Deadline: &deadline}
	}
	return ReturnDecision{Allowed: true, RequiresReview: true, Deadline: &deadline}
}

// ReturnLineInput 申请售后的一行。
type ReturnLineInput struct {
	OrderItemID int64 `json:"order_item_id"`
	Qty         int   `json:"qty"`
}

// ApplyReturnInput 买家申请售后。
type ApplyReturnInput struct {
	OrderID    int64             `json:"order_id"`
	Type       int16             `json:"type"`
	ReasonCode string            `json:"reason_code"`
	ReasonText string            `json:"reason_text"`
	Evidence   json.RawMessage   `json:"evidence"`
	Lines      []ReturnLineInput `json:"lines"`
}

// ReturnDetail 退货单详情。
type ReturnDetail struct {
	Return  entity.WysMallReturn       `json:"return"`
	Items   []entity.WysMallReturnItem `json:"items"`
	Refunds []entity.WysMallRefund     `json:"refunds,omitempty"`
	Order   *entity.WysMallOrder       `json:"order,omitempty"`
}

// ReturnListItem 列表行（带行项目，够画卡片）。
type ReturnListItem struct {
	Return entity.WysMallReturn       `json:"return"`
	Items  []entity.WysMallReturnItem `json:"items"`
}

// ApplyReturn 买家申请售后：校验数量/政策/签收窗口，锁定应退金额后落单。
func (u *Service) ApplyReturn(ctx context.Context, buyerUserID string, in ApplyReturnInput) (*ReturnDetail, error) {
	if u.after == nil {
		return nil, ErrAftersalesUnavailable
	}
	if in.Type != entity.MallReturnTypeRefundOnly && in.Type != entity.MallReturnTypeReturn {
		return nil, ErrReturnTypeInvalid
	}
	if len(in.Lines) == 0 {
		return nil, ErrInvalidQty
	}
	order, err := u.repo.GetOrder(ctx, in.OrderID)
	if err != nil {
		return nil, err
	}
	if order.BuyerUserID != buyerUserID {
		return nil, ErrNotFound
	}
	items, err := u.repo.ListOrderItems(ctx, order.OrderID)
	if err != nil {
		return nil, err
	}
	active, err := u.after.ListActiveReturnsByOrder(ctx, order.OrderID)
	if err != nil {
		return nil, err
	}
	activeQty := map[int64]int{}
	for _, ar := range active {
		ris, err := u.after.ListReturnItems(ctx, ar.ReturnID)
		if err != nil {
			return nil, err
		}
		for _, ri := range ris {
			activeQty[ri.OrderItemID] += ri.Qty
		}
	}
	byItem := make(map[int64]entity.WysMallOrderItem, len(items))
	hasPhysical := false
	for _, it := range items {
		byItem[it.ItemID] = it
		if it.Kind == entity.MallKindPhysical {
			hasPhysical = true
		}
	}
	var shipment *entity.WysMallShipment
	if hasPhysical {
		shipment, err = u.latestSignedShipment(ctx, order.OrderID)
		if err != nil {
			return nil, err
		}
	}
	var policy *entity.WysMallReturnPolicy
	if len(items) > 0 {
		policy, err = u.policyForItem(ctx, order.StoreID, items[0])
		if err != nil {
			return nil, err
		}
	}
	decision := CheckReturnEligibility(ReturnEligibilityInput{
		Order: order, Items: items, Shipment: shipment, Policy: policy,
		ExistingReturns: active, Now: time.Now(),
	})
	if !decision.Allowed {
		return nil, fmt.Errorf("%w: %s", ErrReturnNotAllowed, decision.ReasonCode)
	}

	var retItems []entity.WysMallReturnItem
	var totalFen int64
	var totalPoints int64
	for _, line := range in.Lines {
		it, ok := byItem[line.OrderItemID]
		if !ok {
			return nil, ErrNotFound
		}
		if in.Type == entity.MallReturnTypeReturn && it.Kind != entity.MallKindPhysical {
			return nil, ErrReturnTypeInvalid
		}
		remaining := it.Qty - it.ReturnedQty - activeQty[it.ItemID]
		if line.Qty <= 0 || line.Qty > remaining {
			return nil, ErrReturnQtyExceeded
		}
		ip, err := u.policyForItem(ctx, order.StoreID, it)
		if err != nil {
			return nil, err
		}
		if ip == nil || ip.Returnable != 1 {
			return nil, fmt.Errorf("%w: %s", ErrReturnNotAllowed, ReturnReasonNotReturnable)
		}
		fen := prorateFen(it.LineAmount, it.Qty, line.Qty)
		pts := proratePoints(it.LinePoints, it.Qty, line.Qty)
		totalFen += fen
		totalPoints += pts
		retItems = append(retItems, entity.WysMallReturnItem{
			OrderItemID: it.ItemID, SKUID: it.SKUID, ProductID: it.ProductID, Kind: it.Kind,
			Qty: line.Qty, RefundAmount: entity.FormatFenToYuan(fen), RefundPoints: pts,
		})
	}
	evidence := in.Evidence
	if len(evidence) == 0 {
		evidence = json.RawMessage(`[]`)
	}
	ret := &entity.WysMallReturn{
		ReturnNo:     "R" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20],
		OrderID:      order.OrderID,
		StoreID:      order.StoreID,
		BuyerUserID:  buyerUserID,
		Type:         in.Type,
		Status:       entity.MallReturnPending,
		ReasonCode:   strings.TrimSpace(in.ReasonCode),
		ReasonText:   strings.TrimSpace(in.ReasonText),
		Evidence:     evidence,
		RefundAmount: entity.FormatFenToYuan(totalFen),
		RefundPoints: totalPoints,
	}
	if err := u.after.CreateReturn(ctx, ret, retItems); err != nil {
		return nil, err
	}
	return u.GetMyReturn(ctx, buyerUserID, ret.ReturnID)
}

func (u *Service) latestSignedShipment(ctx context.Context, orderID int64) (*entity.WysMallShipment, error) {
	rows, err := u.after.ListShipmentsByOrder(ctx, orderID)
	if err != nil {
		return nil, err
	}
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].Status == entity.MallShipmentReceived && rows[i].ReceivedAt != nil {
			return &rows[i], nil
		}
	}
	return nil, nil
}

func (u *Service) policyForItem(ctx context.Context, storeID int, it entity.WysMallOrderItem) (*entity.WysMallReturnPolicy, error) {
	categoryID, err := u.after.GetProductCategory(ctx, it.ProductID)
	if err != nil {
		return nil, err
	}
	return u.after.ResolveReturnPolicy(ctx, storeID, categoryID)
}

// ListMyReturns 买家售后列表。
func (u *Service) ListMyReturns(ctx context.Context, buyerUserID string, statuses []int16, page, size int) ([]ReturnListItem, int64, error) {
	if u.after == nil {
		return nil, 0, ErrAftersalesUnavailable
	}
	if err := validateReturnStatuses(statuses); err != nil {
		return nil, 0, err
	}
	page, size, offset := normalizePage(page, size)
	rows, total, err := u.after.ListReturnsByBuyer(ctx, buyerUserID, statuses, offset, size)
	if err != nil {
		return nil, 0, err
	}
	out := make([]ReturnListItem, 0, len(rows))
	for _, r := range rows {
		items, err := u.after.ListReturnItems(ctx, r.ReturnID)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, ReturnListItem{Return: r, Items: items})
	}
	return out, total, nil
}

// GetMyReturn 买家售后详情。
func (u *Service) GetMyReturn(ctx context.Context, buyerUserID string, returnID int64) (*ReturnDetail, error) {
	if u.after == nil {
		return nil, ErrAftersalesUnavailable
	}
	ret, err := u.after.GetReturn(ctx, returnID)
	if err != nil {
		return nil, err
	}
	if ret.BuyerUserID != buyerUserID {
		return nil, ErrNotFound
	}
	return u.returnDetail(ctx, ret, true)
}

// CancelReturn 买家撤销：待审核或已同意（未寄回）可撤销。
func (u *Service) CancelReturn(ctx context.Context, buyerUserID string, returnID int64) (*ReturnDetail, error) {
	if u.after == nil {
		return nil, ErrAftersalesUnavailable
	}
	err := u.repo.WithTx(ctx, func(ctx context.Context) error {
		ret, err := u.after.LockReturn(ctx, returnID)
		if err != nil {
			return err
		}
		if ret.BuyerUserID != buyerUserID {
			return ErrNotFound
		}
		if ret.Status != entity.MallReturnPending && ret.Status != entity.MallReturnApproved {
			return ErrReturnStateInvalid
		}
		return u.after.SetReturnStatus(ctx, returnID, ret.Status, entity.MallReturnCancelled,
			buyerUserID, "buyer_cancel", map[string]interface{}{})
	})
	if err != nil {
		return nil, err
	}
	return u.GetMyReturn(ctx, buyerUserID, returnID)
}

// SubmitReturnTracking 买家寄回：已同意 → 买家已寄回。
func (u *Service) SubmitReturnTracking(ctx context.Context, buyerUserID string, returnID int64, carrier, trackingNo string) (*ReturnDetail, error) {
	if u.after == nil {
		return nil, ErrAftersalesUnavailable
	}
	carrier = strings.TrimSpace(carrier)
	trackingNo = strings.TrimSpace(trackingNo)
	if carrier == "" || trackingNo == "" {
		return nil, ErrInvalidQty
	}
	err := u.repo.WithTx(ctx, func(ctx context.Context) error {
		ret, err := u.after.LockReturn(ctx, returnID)
		if err != nil {
			return err
		}
		if ret.BuyerUserID != buyerUserID {
			return ErrNotFound
		}
		if ret.Status != entity.MallReturnApproved || ret.Type != entity.MallReturnTypeReturn {
			return ErrReturnStateInvalid
		}
		now := time.Now()
		return u.after.SetReturnStatus(ctx, returnID, entity.MallReturnApproved, entity.MallReturnShippedBack,
			buyerUserID, "buyer_shipped_back", map[string]interface{}{
				"return_carrier": carrier, "return_tracking_no": trackingNo, "returned_at": now,
			})
	})
	if err != nil {
		return nil, err
	}
	return u.GetMyReturn(ctx, buyerUserID, returnID)
}

// ListStoreReturns 商家售后列表。
func (u *Service) ListStoreReturns(ctx context.Context, actorID string, storeID int, statuses []int16, page, size int) ([]ReturnListItem, int64, error) {
	if u.after == nil {
		return nil, 0, ErrAftersalesUnavailable
	}
	if err := u.requireAftersalesWrite(ctx, actorID, storeID); err != nil {
		return nil, 0, err
	}
	if err := validateReturnStatuses(statuses); err != nil {
		return nil, 0, err
	}
	page, size, offset := normalizePage(page, size)
	rows, total, err := u.after.ListReturnsByStore(ctx, storeID, statuses, offset, size)
	if err != nil {
		return nil, 0, err
	}
	out := make([]ReturnListItem, 0, len(rows))
	for _, r := range rows {
		items, err := u.after.ListReturnItems(ctx, r.ReturnID)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, ReturnListItem{Return: r, Items: items})
	}
	return out, total, nil
}

// GetStoreReturn 商家售后详情。
func (u *Service) GetStoreReturn(ctx context.Context, actorID string, storeID int, returnID int64) (*ReturnDetail, error) {
	if u.after == nil {
		return nil, ErrAftersalesUnavailable
	}
	if err := u.requireAftersalesWrite(ctx, actorID, storeID); err != nil {
		return nil, err
	}
	ret, err := u.after.GetReturn(ctx, returnID)
	if err != nil {
		return nil, err
	}
	if ret.StoreID != storeID {
		return nil, ErrNotFound
	}
	return u.returnDetail(ctx, ret, true)
}

// ReviewReturn 商家审核：驳回即终态；仅退款通过则同事务完成退款。
func (u *Service) ReviewReturn(ctx context.Context, actorID string, storeID int, returnID int64, approve bool, reason string) (*ReturnDetail, error) {
	if u.after == nil {
		return nil, ErrAftersalesUnavailable
	}
	if err := u.requireAftersalesWrite(ctx, actorID, storeID); err != nil {
		return nil, err
	}
	err := u.repo.WithTx(ctx, func(ctx context.Context) error {
		ret, err := u.after.LockReturn(ctx, returnID)
		if err != nil {
			return err
		}
		if ret.StoreID != storeID {
			return ErrNotFound
		}
		if ret.Status != entity.MallReturnPending {
			return ErrReturnStateInvalid
		}
		now := time.Now()
		if !approve {
			reason = strings.TrimSpace(reason)
			if reason == "" {
				return ErrInvalidTitle
			}
			return u.after.SetReturnStatus(ctx, returnID, entity.MallReturnPending, entity.MallReturnRejected,
				actorID, "store_reject", map[string]interface{}{
					"reviewer_user_id": actorID, "reviewed_at": now, "reject_reason": reason,
				})
		}
		if err := u.after.SetReturnStatus(ctx, returnID, entity.MallReturnPending, entity.MallReturnApproved,
			actorID, "store_approve", map[string]interface{}{
				"reviewer_user_id": actorID, "reviewed_at": now,
			}); err != nil {
			return err
		}
		if ret.Type == entity.MallReturnTypeRefundOnly {
			ret.Status = entity.MallReturnApproved
			return u.completeReturnLocked(ctx, ret, actorID, "refund_only_approved", entity.MallReturnApproved)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return u.GetStoreReturn(ctx, actorID, storeID, returnID)
}

// ReceiveReturn 商家确认收货：回补库存 + 原路退款 + 完成。
func (u *Service) ReceiveReturn(ctx context.Context, actorID string, storeID int, returnID int64) (*ReturnDetail, error) {
	if u.after == nil {
		return nil, ErrAftersalesUnavailable
	}
	if err := u.requireAftersalesWrite(ctx, actorID, storeID); err != nil {
		return nil, err
	}
	err := u.repo.WithTx(ctx, func(ctx context.Context) error {
		ret, err := u.after.LockReturn(ctx, returnID)
		if err != nil {
			return err
		}
		if ret.StoreID != storeID {
			return ErrNotFound
		}
		if ret.Status != entity.MallReturnShippedBack {
			return ErrReturnStateInvalid
		}
		now := time.Now()
		if err := u.after.SetReturnStatus(ctx, returnID, entity.MallReturnShippedBack, entity.MallReturnReceived,
			actorID, "store_received", map[string]interface{}{"received_at": now}); err != nil {
			return err
		}
		ret.Status = entity.MallReturnReceived
		return u.completeReturnLocked(ctx, ret, actorID, "return_received", entity.MallReturnReceived)
	})
	if err != nil {
		return nil, err
	}
	return u.GetStoreReturn(ctx, actorID, storeID, returnID)
}

// completeReturnLocked 必须在事务内：回补库存、累加已退量、退款、置完成、必要时关单。
func (u *Service) completeReturnLocked(ctx context.Context, ret *entity.WysMallReturn, actor, note string, from int16) error {
	order, err := u.repo.LockOrderForSettle(ctx, ret.OrderID, ret.BuyerUserID)
	if err != nil {
		return err
	}
	items, err := u.after.ListReturnItems(ctx, ret.ReturnID)
	if err != nil {
		return err
	}
	orderItems, err := u.repo.ListOrderItems(ctx, ret.OrderID)
	if err != nil {
		return err
	}
	byID := make(map[int64]entity.WysMallOrderItem, len(orderItems))
	for _, it := range orderItems {
		byID[it.ItemID] = it
	}
	for _, ri := range items {
		it, ok := byID[ri.OrderItemID]
		if !ok {
			return ErrNotFound
		}
		if err := u.after.AddOrderItemReturnedQty(ctx, ri.OrderItemID, ri.Qty); err != nil {
			return err
		}
		if ri.Kind != entity.MallKindPhysical {
			continue
		}
		policy, err := u.policyForItem(ctx, ret.StoreID, it)
		if err != nil {
			return err
		}
		if policy == nil || policy.RestockOnRefund != 1 {
			continue
		}
		before, after, err := u.after.RestockSKU(ctx, ri.SKUID, ri.Qty)
		if err != nil {
			return err
		}
		if err := u.after.AddStockLog(ctx, &entity.WysMallStockLog{
			SKUID: ri.SKUID, ProductID: ri.ProductID, StoreID: ret.StoreID,
			BizType: entity.MallStockInReturn, RefType: "return", RefID: ret.ReturnNo,
			Delta: ri.Qty, BeforeQty: before, AfterQty: after,
			OperatorUserID: actor,
		}); err != nil {
			return err
		}
	}
	fen, err := entity.ParseYuanToFen(ret.RefundAmount)
	if err != nil {
		return fmt.Errorf("%w: 退款金额无法解析: %v", ErrRefundUnavailable, err)
	}
	if err := u.issueRefund(ctx, order, ret.ReturnID, fen, ret.RefundPoints, ret.ReturnNo, actor, "return_refund"); err != nil {
		return err
	}
	now := time.Now()
	if err := u.after.SetReturnStatus(ctx, ret.ReturnID, from, entity.MallReturnCompleted,
		actor, note, map[string]interface{}{"completed_at": now}); err != nil {
		return err
	}
	if _, err := u.after.CloseOrderIfFullyReturned(ctx, ret.OrderID, actor); err != nil {
		return err
	}
	return nil
}

func (u *Service) returnDetail(ctx context.Context, ret *entity.WysMallReturn, withOrder bool) (*ReturnDetail, error) {
	items, err := u.after.ListReturnItems(ctx, ret.ReturnID)
	if err != nil {
		return nil, err
	}
	refunds, err := u.after.ListRefundsByReturn(ctx, ret.ReturnID)
	if err != nil {
		return nil, err
	}
	d := &ReturnDetail{Return: *ret, Items: items, Refunds: refunds}
	if withOrder {
		if o, err := u.repo.GetOrder(ctx, ret.OrderID); err == nil {
			d.Order = o
		}
	}
	return d, nil
}

// issueRefund 按原支付渠道落退款单并记账。幂等：同一 (channel,out_refund_no) 只入账一次。
func (u *Service) issueRefund(ctx context.Context, order *entity.WysMallOrder, returnID, amountFen, points int64, refTag, actor, reason string) error {
	if u.after == nil {
		return ErrAftersalesUnavailable
	}
	if amountFen <= 0 && points <= 0 {
		return nil
	}
	pays, err := u.repo.ListPayments(ctx, order.OrderID)
	if err != nil {
		return err
	}
	if amountFen > 0 {
		channel := int16(0)
		if order.PaymentChannel != nil {
			channel = *order.PaymentChannel
		}
		var paymentID int64
		for _, p := range pays {
			if p.Status != entity.MallPaymentSuccess {
				continue
			}
			if channel == 0 || p.PaymentChannel == channel {
				channel = p.PaymentChannel
				paymentID = p.PaymentID
				break
			}
		}
		if channel == 0 {
			return ErrRefundUnavailable
		}
		if channel == entity.MallPayAppleIAP || channel == entity.MallPayHuaweiIAP {
			return ErrIAPRefundUnsupported
		}
		rf := &entity.WysMallRefund{
			RefundNo:       "RF" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20],
			PaymentID:      paymentID,
			OrderID:        order.OrderID,
			ReturnID:       returnID,
			UserID:         order.BuyerUserID,
			PaymentChannel: channel,
			Amount:         entity.FormatFenToYuan(amountFen),
			Status:         entity.MallRefundSuccess,
			OutRefundNo:    "RF-" + refTag + "-cash",
			Reason:         reason,
			OperatorUserID: actor,
		}
		now := time.Now()
		rf.SucceededAt = &now
		if channel != entity.MallRefundChannelBalance {
			rf.ChannelRefundNo = "mock-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
			rf.ChannelPayload = json.RawMessage(fmt.Sprintf(`{"mock":true,"channel":%d}`, channel))
		}
		created, err := u.after.CreateRefundIfAbsent(ctx, rf)
		if err != nil {
			return err
		}
		if created {
			if channel == entity.MallRefundChannelBalance {
				if u.walletSvc == nil {
					return ErrRefundUnavailable
				}
				if _, err := u.walletSvc.Credit(ctx, order.BuyerUserID, amountFen, entity.CashReasonMallRefund, refTag); err != nil {
					return err
				}
			}
			if paymentID > 0 {
				if err := u.after.AddPaymentRefunded(ctx, paymentID, amountFen); err != nil {
					return err
				}
			}
		}
	}
	if points > 0 {
		rf := &entity.WysMallRefund{
			RefundNo:       "RF" + strings.ReplaceAll(uuid.NewString(), "-", "")[:20],
			OrderID:        order.OrderID,
			ReturnID:       returnID,
			UserID:         order.BuyerUserID,
			PaymentChannel: entity.MallRefundChannelPoints,
			Amount:         "0.00",
			Points:         points,
			Status:         entity.MallRefundSuccess,
			OutRefundNo:    "RF-" + refTag + "-points",
			Reason:         reason,
			OperatorUserID: actor,
		}
		now := time.Now()
		rf.SucceededAt = &now
		created, err := u.after.CreateRefundIfAbsent(ctx, rf)
		if err != nil {
			return err
		}
		if !created {
			return nil
		}
		if u.pointsSvc == nil {
			return ErrRefundUnavailable
		}
		if _, err := u.pointsSvc.Credit(ctx, order.BuyerUserID, points, entity.PointsReasonMallRefund, refTag); err != nil {
			return err
		}
	}
	return nil
}

func validateReturnStatuses(statuses []int16) error {
	for _, s := range statuses {
		if s < entity.MallReturnPending || s > entity.MallReturnCancelled {
			return ErrInvalidStatus
		}
	}
	return nil
}

func normalizePage(page, size int) (int, int, int) {
	if page < 1 {
		page = 1
	}
	if size <= 0 {
		size = 10
	}
	if size > 100 {
		size = 100
	}
	return page, size, (page - 1) * size
}

func prorateFen(lineAmount string, lineQty, qty int) int64 {
	fen, err := entity.ParseYuanToFen(lineAmount)
	if err != nil || lineQty <= 0 || qty <= 0 {
		return 0
	}
	return fen * int64(qty) / int64(lineQty)
}

func proratePoints(linePoints int64, lineQty, qty int) int64 {
	if lineQty <= 0 || qty <= 0 || linePoints <= 0 {
		return 0
	}
	return linePoints * int64(qty) / int64(lineQty)
}

func (u *Service) requireAftersalesWrite(ctx context.Context, actorID string, storeID int) error {
	if u.accessSvc == nil {
		return ErrForbidden
	}
	sid := storeID
	if err := u.accessSvc.RequirePermission(ctx, actorID, entity.PermMallAftersalesWrite, &sid); err != nil {
		if errors.Is(err, access.ErrForbidden) {
			return ErrForbidden
		}
		return err
	}
	return nil
}
