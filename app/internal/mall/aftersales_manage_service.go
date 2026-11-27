// aftersales_manage_service.go 发货、商家订单与后台商品/SKU 管理。
package mall

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"model/entity"
)

// CreateShipmentLineInput 发货行。
type CreateShipmentLineInput struct {
	OrderItemID int64 `json:"order_item_id"`
	Qty         int   `json:"qty"`
}

// CreateShipmentInput 手录发货。
type CreateShipmentInput struct {
	OrderID    int64                     `json:"order_id"`
	Carrier    string                    `json:"carrier"`
	TrackingNo string                    `json:"tracking_no"`
	Remark     string                    `json:"remark"`
	Lines      []CreateShipmentLineInput `json:"lines"`
}

// CreateShipment 店员手录发货；不传 lines 表示发完所有未发实体行。
func (u *Service) CreateShipment(ctx context.Context, actorID string, storeID int, in CreateShipmentInput) (*entity.WysMallShipment, error) {
	if u.after == nil {
		return nil, ErrAftersalesUnavailable
	}
	if err := u.requireAftersalesWrite(ctx, actorID, storeID); err != nil {
		return nil, err
	}
	carrier := strings.TrimSpace(in.Carrier)
	trackingNo := strings.TrimSpace(in.TrackingNo)
	if (carrier == "") != (trackingNo == "") {
		return nil, ErrTrackingIncomplete
	}
	order, err := u.repo.GetOrder(ctx, in.OrderID)
	if err != nil {
		return nil, err
	}
	if order.StoreID != storeID {
		return nil, ErrNotFound
	}
	if order.Status != entity.MallOrderPaid && order.Status != entity.MallOrderFulfilled {
		return nil, ErrOrderNotPayable
	}
	items, err := u.repo.ListOrderItems(ctx, order.OrderID)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]entity.WysMallOrderItem, len(items))
	for _, it := range items {
		byID[it.ItemID] = it
	}
	shipped, err := u.shippedQtyByItem(ctx, order.OrderID)
	if err != nil {
		return nil, err
	}
	lines := in.Lines
	if len(lines) == 0 {
		for _, it := range items {
			if it.Kind != entity.MallKindPhysical {
				continue
			}
			if remaining := it.Qty - shipped[it.ItemID]; remaining > 0 {
				lines = append(lines, CreateShipmentLineInput{OrderItemID: it.ItemID, Qty: remaining})
			}
		}
	}
	if len(lines) == 0 {
		return nil, ErrShipmentNoLines
	}
	snapshot := make([]entity.ShipmentLine, 0, len(lines))
	for _, l := range lines {
		it, ok := byID[l.OrderItemID]
		if !ok {
			return nil, ErrNotFound
		}
		if it.Kind != entity.MallKindPhysical {
			return nil, ErrShipmentNoLines
		}
		remaining := it.Qty - shipped[it.ItemID]
		if l.Qty <= 0 || l.Qty > remaining {
			return nil, ErrShipmentQtyExceeded
		}
		snapshot = append(snapshot, entity.ShipmentLine{
			OrderItemID: it.ItemID, SKUID: it.SKUID, ProductTitle: it.ProductTitle, Qty: l.Qty,
		})
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	sh := &entity.WysMallShipment{
		OrderID: order.OrderID, StoreID: storeID, Carrier: carrier, TrackingNo: trackingNo,
		Items: raw, OperatorUserID: actorID, Remark: strings.TrimSpace(in.Remark),
		Status: entity.MallShipmentPending,
	}
	if carrier != "" {
		now := time.Now()
		sh.Status = entity.MallShipmentShipped
		sh.ShippedAt = &now
	}
	if err := u.after.CreateShipment(ctx, sh); err != nil {
		return nil, err
	}
	return sh, nil
}

func (u *Service) shippedQtyByItem(ctx context.Context, orderID int64) (map[int64]int, error) {
	out := map[int64]int{}
	rows, err := u.after.ListShipmentsByOrder(ctx, orderID)
	if err != nil {
		return nil, err
	}
	for _, sh := range rows {
		if sh.Status == entity.MallShipmentCancelled {
			continue
		}
		var lines []entity.ShipmentLine
		if len(sh.Items) > 0 {
			if err := json.Unmarshal(sh.Items, &lines); err != nil {
				return nil, err
			}
		}
		for _, l := range lines {
			out[l.OrderItemID] += l.Qty
		}
	}
	return out, nil
}

// ListOrderShipments 买家查自己的发货单。
func (u *Service) ListOrderShipments(ctx context.Context, buyerUserID string, orderID int64) ([]entity.WysMallShipment, error) {
	if u.after == nil {
		return nil, ErrAftersalesUnavailable
	}
	order, err := u.repo.GetOrder(ctx, orderID)
	if err != nil {
		return nil, err
	}
	if order.BuyerUserID != buyerUserID {
		return nil, ErrNotFound
	}
	return u.after.ListShipmentsByOrder(ctx, orderID)
}

// MarkShipmentReceived 店员确认签收。
func (u *Service) MarkShipmentReceived(ctx context.Context, actorID string, storeID int, shipmentID int64) (*entity.WysMallShipment, error) {
	if u.after == nil {
		return nil, ErrAftersalesUnavailable
	}
	if err := u.requireAftersalesWrite(ctx, actorID, storeID); err != nil {
		return nil, err
	}
	return u.after.MarkShipmentReceived(ctx, shipmentID, storeID)
}

// ListStoreOrders 商家订单列表。
func (u *Service) ListStoreOrders(ctx context.Context, actorID string, storeID int, statuses []int16, page, size int) ([]entity.MallOrderListItem, int64, error) {
	if u.after == nil {
		return nil, 0, ErrAftersalesUnavailable
	}
	if err := u.requireAftersalesWrite(ctx, actorID, storeID); err != nil {
		return nil, 0, err
	}
	for _, s := range statuses {
		if s < entity.MallOrderUnpaid || s > entity.MallOrderClosed {
			return nil, 0, ErrInvalidStatus
		}
	}
	page, size, offset := normalizePage(page, size)
	orders, total, err := u.after.ListOrdersByStore(ctx, storeID, statuses, offset, size)
	if err != nil {
		return nil, 0, err
	}
	if len(orders) == 0 {
		return []entity.MallOrderListItem{}, total, nil
	}
	ids := make([]int64, len(orders))
	for i := range orders {
		ids[i] = orders[i].OrderID
	}
	allItems, err := u.repo.ListOrderItemsByOrderIDs(ctx, ids)
	if err != nil {
		return nil, 0, err
	}
	byOrder := map[int64][]entity.WysMallOrderItem{}
	for _, it := range allItems {
		byOrder[it.OrderID] = append(byOrder[it.OrderID], it)
	}
	out := make([]entity.MallOrderListItem, 0, len(orders))
	for _, o := range orders {
		items := byOrder[o.OrderID]
		if items == nil {
			items = []entity.WysMallOrderItem{}
		}
		out = append(out, entity.MallOrderListItem{
			OrderID: o.OrderID, OrderNo: o.OrderNo, StoreID: o.StoreID, Status: o.Status,
			Amount: o.Amount, CreatedAt: o.CreatedAt,
			PayDeadlineAt: entity.MallOrderPayDeadline(o.Status, o.CreatedAt), Items: items,
		})
	}
	return out, total, nil
}

// GetStoreOrder 商家订单详情（含发货单与售后单）。
func (u *Service) GetStoreOrder(ctx context.Context, actorID string, storeID int, orderID int64) (*entity.MallOrderDetail, error) {
	if u.after == nil {
		return nil, ErrAftersalesUnavailable
	}
	if err := u.requireAftersalesWrite(ctx, actorID, storeID); err != nil {
		return nil, err
	}
	order, err := u.repo.GetOrder(ctx, orderID)
	if err != nil {
		return nil, err
	}
	if order.StoreID != storeID {
		return nil, ErrNotFound
	}
	items, err := u.repo.ListOrderItems(ctx, orderID)
	if err != nil {
		return nil, err
	}
	pays, err := u.repo.ListPayments(ctx, orderID)
	if err != nil {
		return nil, err
	}
	shipments, err := u.after.ListShipmentsByOrder(ctx, orderID)
	if err != nil {
		return nil, err
	}
	returns, err := u.after.ListReturnsByOrder(ctx, orderID)
	if err != nil {
		return nil, err
	}
	return &entity.MallOrderDetail{Order: *order, Items: items, Payments: pays, Shipments: shipments, Returns: returns}, nil
}

// ManageProduct 后台商品视图。
type ManageProduct struct {
	Product entity.WysMallProduct `json:"product"`
	SKUs    []entity.WysMallSKU   `json:"skus"`
}

// ListManageProducts 后台商品列表（含下架/草稿，不含已删）。
func (u *Service) ListManageProducts(ctx context.Context, actorID string, storeID, page, size int) ([]ManageProduct, int64, error) {
	if u.after == nil {
		return nil, 0, ErrAftersalesUnavailable
	}
	if err := u.requireCatalogWrite(ctx, actorID, storeID); err != nil {
		return nil, 0, err
	}
	page, size, offset := normalizePage(page, size)
	products, total, err := u.after.ListProductsByStore(ctx, storeID, offset, size)
	if err != nil {
		return nil, 0, err
	}
	out := make([]ManageProduct, 0, len(products))
	for _, p := range products {
		skus, err := u.after.ListAllSKUsByProduct(ctx, p.ProductID)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, ManageProduct{Product: p, SKUs: skus})
	}
	return out, total, nil
}

// UpdateProductInput 后台改商品；指针字段区分「未传」与「清空」。
type UpdateProductInput struct {
	Title         *string `json:"title"`
	CoverURL      *string `json:"cover_url"`
	CategoryID    *int64  `json:"category_id"`
	ClearCategory bool    `json:"clear_category"`
	Status        *int16  `json:"status"`
}

// UpdateProduct 后台改商品。
func (u *Service) UpdateProduct(ctx context.Context, actorID string, storeID int, productID int64, in UpdateProductInput) (*ManageProduct, error) {
	if u.after == nil {
		return nil, ErrAftersalesUnavailable
	}
	if err := u.requireCatalogWrite(ctx, actorID, storeID); err != nil {
		return nil, err
	}
	p, err := u.repo.GetProduct(ctx, productID)
	if err != nil {
		return nil, err
	}
	if p.StoreID != storeID {
		return nil, ErrNotFound
	}
	patch := map[string]interface{}{}
	if in.Title != nil {
		title := strings.TrimSpace(*in.Title)
		if title == "" {
			return nil, ErrInvalidTitle
		}
		patch["title"] = title
	}
	if in.CoverURL != nil {
		patch["cover_url"] = strings.TrimSpace(*in.CoverURL)
	}
	if in.ClearCategory {
		patch["category_id"] = nil
	} else if in.CategoryID != nil {
		if *in.CategoryID > 0 {
			cat, err := u.after.GetCategory(ctx, *in.CategoryID)
			if err != nil {
				return nil, err
			}
			if cat.StoreID != storeID {
				return nil, ErrForbidden
			}
		}
		patch["category_id"] = *in.CategoryID
	}
	if in.Status != nil {
		if *in.Status != entity.MallProductDraft && *in.Status != entity.MallProductOnShelf && *in.Status != entity.MallProductOffShelf {
			return nil, ErrInvalidStatus
		}
		patch["status"] = *in.Status
	}
	if err := u.after.UpdateProduct(ctx, productID, patch); err != nil {
		return nil, err
	}
	return u.manageProduct(ctx, storeID, productID)
}

// DeleteProduct 软删商品及其 SKU。
func (u *Service) DeleteProduct(ctx context.Context, actorID string, storeID int, productID int64) error {
	if u.after == nil {
		return ErrAftersalesUnavailable
	}
	if err := u.requireCatalogWrite(ctx, actorID, storeID); err != nil {
		return err
	}
	p, err := u.repo.GetProduct(ctx, productID)
	if err != nil {
		return err
	}
	if p.StoreID != storeID {
		return ErrNotFound
	}
	return u.after.SoftDeleteProduct(ctx, productID)
}

// UpdateSKUInput 后台改 SKU。
type UpdateSKUInput struct {
	Title           *string         `json:"title"`
	Specs           json.RawMessage `json:"specs"`
	Price           *string         `json:"price"`
	PricePoints     *int64          `json:"price_points"`
	StockQty        *int            `json:"stock_qty"`
	Status          *int16          `json:"status"`
	DeliverType     *int16          `json:"deliver_type"`
	ContentURL      *string         `json:"content_url"`
	ClearContentURL bool            `json:"clear_content_url"`
}

// UpdateSKU 后台改 SKU；实体库存变动写调整流水。
func (u *Service) UpdateSKU(ctx context.Context, actorID string, storeID int, skuID int64, in UpdateSKUInput) (*ManageProduct, error) {
	if u.after == nil {
		return nil, ErrAftersalesUnavailable
	}
	sku, err := u.repo.GetSKU(ctx, skuID)
	if err != nil {
		return nil, err
	}
	p, err := u.repo.GetProduct(ctx, sku.ProductID)
	if err != nil {
		return nil, err
	}
	if p.StoreID != storeID {
		return nil, ErrNotFound
	}
	if err := u.requireCatalogWrite(ctx, actorID, storeID); err != nil {
		return nil, err
	}
	patch := map[string]interface{}{}
	if in.Title != nil {
		patch["title"] = strings.TrimSpace(*in.Title)
	}
	if len(in.Specs) > 0 {
		patch["specs"] = in.Specs
	}
	if in.Price != nil {
		price, err := normalizeMoney(*in.Price)
		if err != nil {
			return nil, ErrInvalidPrice
		}
		patch["price"] = price
	}
	if in.PricePoints != nil {
		if *in.PricePoints < 0 {
			return nil, ErrInvalidPrice
		}
		patch["price_points"] = *in.PricePoints
	}
	if in.Status != nil {
		if *in.Status != entity.MallSKUOn && *in.Status != entity.MallSKUOff {
			return nil, ErrInvalidStatus
		}
		patch["status"] = *in.Status
	}
	stockBefore := sku.StockQty
	switch p.Kind {
	case entity.MallKindPhysical:
		if in.StockQty != nil {
			if *in.StockQty < 0 || *in.StockQty < sku.LockedQty {
				return nil, ErrStockInsufficient
			}
			patch["stock_qty"] = *in.StockQty
		}
	case entity.MallKindVirtual:
		if in.StockQty != nil && *in.StockQty != 0 {
			return nil, ErrInvalidQty
		}
		dt := sku.DeliverType
		if in.DeliverType != nil {
			if *in.DeliverType != entity.MallDeliverRedeemCode && *in.DeliverType != entity.MallDeliverContentURL {
				return nil, ErrInvalidKind
			}
			dt = in.DeliverType
			patch["deliver_type"] = *in.DeliverType
		}
		if in.ClearContentURL {
			patch["content_url"] = nil
		} else if in.ContentURL != nil {
			patch["content_url"] = strings.TrimSpace(*in.ContentURL)
		}
		if dt != nil && *dt == entity.MallDeliverContentURL {
			url := ""
			if sku.ContentURL != nil {
				url = strings.TrimSpace(*sku.ContentURL)
			}
			if in.ContentURL != nil {
				url = strings.TrimSpace(*in.ContentURL)
			}
			if !in.ClearContentURL && url == "" {
				return nil, ErrInvalidKind
			}
		}
	default:
		return nil, ErrInvalidKind
	}
	err = u.repo.WithTx(ctx, func(ctx context.Context) error {
		if err := u.after.UpdateSKU(ctx, skuID, patch); err != nil {
			return err
		}
		if p.Kind == entity.MallKindPhysical && in.StockQty != nil && *in.StockQty != stockBefore {
			return u.after.AddStockLog(ctx, &entity.WysMallStockLog{
				SKUID: skuID, ProductID: p.ProductID, StoreID: storeID,
				BizType: entity.MallStockAdjustAdmin, RefType: "admin", RefID: fmt.Sprintf("%d", skuID),
				Delta: *in.StockQty - stockBefore, BeforeQty: stockBefore, AfterQty: *in.StockQty,
				OperatorUserID: actorID,
			})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return u.manageProduct(ctx, storeID, p.ProductID)
}

// DeleteSKU 软删 SKU。
func (u *Service) DeleteSKU(ctx context.Context, actorID string, storeID int, skuID int64) error {
	if u.after == nil {
		return ErrAftersalesUnavailable
	}
	sku, err := u.repo.GetSKU(ctx, skuID)
	if err != nil {
		return err
	}
	p, err := u.repo.GetProduct(ctx, sku.ProductID)
	if err != nil {
		return err
	}
	if p.StoreID != storeID {
		return ErrNotFound
	}
	if err := u.requireCatalogWrite(ctx, actorID, storeID); err != nil {
		return err
	}
	return u.after.SoftDeleteSKU(ctx, skuID)
}

func (u *Service) manageProduct(ctx context.Context, storeID int, productID int64) (*ManageProduct, error) {
	p, err := u.repo.GetProduct(ctx, productID)
	if err != nil {
		return nil, err
	}
	if p.StoreID != storeID {
		return nil, ErrNotFound
	}
	skus, err := u.after.ListAllSKUsByProduct(ctx, productID)
	if err != nil {
		return nil, err
	}
	return &ManageProduct{Product: *p, SKUs: skus}, nil
}

// ListReturnPolicies 后台读政策。
func (u *Service) ListReturnPolicies(ctx context.Context, actorID string, storeID int) ([]entity.WysMallReturnPolicy, error) {
	if u.after == nil {
		return nil, ErrAftersalesUnavailable
	}
	if err := u.requireAftersalesWrite(ctx, actorID, storeID); err != nil {
		return nil, err
	}
	return u.after.ListReturnPolicies(ctx, storeID)
}

// UpsertReturnPolicy 后台写政策。category_id=0 为门店兜底。
func (u *Service) UpsertReturnPolicy(ctx context.Context, actorID string, storeID int, categoryID int64, returnable int16, windowDays int, restock bool) (*entity.WysMallReturnPolicy, error) {
	if u.after == nil {
		return nil, ErrAftersalesUnavailable
	}
	if err := u.requireAftersalesWrite(ctx, actorID, storeID); err != nil {
		return nil, err
	}
	if returnable != 0 && returnable != 1 {
		return nil, ErrInvalidStatus
	}
	if windowDays < 0 || windowDays > 3650 {
		return nil, ErrInvalidQty
	}
	if categoryID > 0 {
		cat, err := u.after.GetCategory(ctx, categoryID)
		if err != nil {
			return nil, err
		}
		if cat.StoreID != storeID {
			return nil, ErrForbidden
		}
	}
	p := &entity.WysMallReturnPolicy{
		StoreID: storeID, CategoryID: categoryID, Returnable: returnable,
		WindowDays: windowDays, RestockOnRefund: 0,
	}
	if restock {
		p.RestockOnRefund = 1
	}
	if err := u.after.UpsertReturnPolicy(ctx, p); err != nil {
		return nil, err
	}
	rows, err := u.after.ListReturnPolicies(ctx, storeID)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if rows[i].CategoryID == categoryID {
			return &rows[i], nil
		}
	}
	return p, nil
}
