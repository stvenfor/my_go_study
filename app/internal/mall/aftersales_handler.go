// aftersales_handler.go 售后、发货、商家订单与后台商品 HTTP。
package mall

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"app/internal/delivery/http/authctx"
	"app/internal/delivery/http/dto/response"
	"github.com/gin-gonic/gin"
	"model/entity"
)

func (h *handler) buyer(c *gin.Context) (string, bool) {
	user, _, ok := authctx.SupabaseAuthContext(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, response.CodeUnauthorized, "未授权")
		return "", false
	}
	return user.ID, true
}

func parseID(c *gin.Context, name string) (int64, bool) {
	id, err := strconv.ParseInt(c.Param(name), 10, 64)
	if err != nil || id <= 0 {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, name+" 无效")
		return 0, false
	}
	return id, true
}

// ApplyReturn POST /api/v1/mall/orders/:order_id/returns
func (h *handler) ApplyReturn(c *gin.Context) {
	uid, ok := h.buyer(c)
	if !ok {
		return
	}
	orderID, ok := parseID(c, "order_id")
	if !ok {
		return
	}
	var body struct {
		Type       int16             `json:"type"`
		ReasonCode string            `json:"reason_code"`
		ReasonText string            `json:"reason_text"`
		Evidence   json.RawMessage   `json:"evidence"`
		Lines      []ReturnLineInput `json:"lines"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, "参数错误")
		return
	}
	detail, err := h.svc.ApplyReturn(c.Request.Context(), uid, ApplyReturnInput{
		OrderID: orderID, Type: body.Type, ReasonCode: body.ReasonCode,
		ReasonText: body.ReasonText, Evidence: body.Evidence, Lines: body.Lines,
	})
	if err != nil {
		writeError(c, err)
		return
	}
	response.SuccessCreated(c, detail)
}

// ListMyReturns GET /api/v1/mall/returns
func (h *handler) ListMyReturns(c *gin.Context) {
	uid, ok := h.buyer(c)
	if !ok {
		return
	}
	statuses, err := parseReturnStatusQuery(c.Query("status"))
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, err.Error())
		return
	}
	pq := response.ParsePageQuery(c, 10)
	list, total, err := h.svc.ListMyReturns(c.Request.Context(), uid, statuses, pq.Page, pq.Size)
	if err != nil {
		writeError(c, err)
		return
	}
	response.SuccessList(c, list, pq.Page, pq.Size, total)
}

// GetMyReturn GET /api/v1/mall/returns/:return_id
func (h *handler) GetMyReturn(c *gin.Context) {
	uid, ok := h.buyer(c)
	if !ok {
		return
	}
	returnID, ok := parseID(c, "return_id")
	if !ok {
		return
	}
	detail, err := h.svc.GetMyReturn(c.Request.Context(), uid, returnID)
	if err != nil {
		writeError(c, err)
		return
	}
	response.Success(c, detail)
}

// CancelReturn POST /api/v1/mall/returns/:return_id/cancel
func (h *handler) CancelReturn(c *gin.Context) {
	uid, ok := h.buyer(c)
	if !ok {
		return
	}
	returnID, ok := parseID(c, "return_id")
	if !ok {
		return
	}
	detail, err := h.svc.CancelReturn(c.Request.Context(), uid, returnID)
	if err != nil {
		writeError(c, err)
		return
	}
	response.Success(c, detail)
}

// SubmitReturnTracking POST /api/v1/mall/returns/:return_id/ship-back
func (h *handler) SubmitReturnTracking(c *gin.Context) {
	uid, ok := h.buyer(c)
	if !ok {
		return
	}
	returnID, ok := parseID(c, "return_id")
	if !ok {
		return
	}
	var body struct {
		Carrier    string `json:"carrier"`
		TrackingNo string `json:"tracking_no"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, "参数错误")
		return
	}
	detail, err := h.svc.SubmitReturnTracking(c.Request.Context(), uid, returnID, body.Carrier, body.TrackingNo)
	if err != nil {
		writeError(c, err)
		return
	}
	response.Success(c, detail)
}

// ListOrderShipments GET /api/v1/mall/orders/:order_id/shipments
func (h *handler) ListOrderShipments(c *gin.Context) {
	uid, ok := h.buyer(c)
	if !ok {
		return
	}
	orderID, ok := parseID(c, "order_id")
	if !ok {
		return
	}
	rows, err := h.svc.ListOrderShipments(c.Request.Context(), uid, orderID)
	if err != nil {
		writeError(c, err)
		return
	}
	response.Success(c, gin.H{"items": rows})
}

// ListStoreOrders GET /api/v1/mall/stores/:store_id/orders
func (h *handler) ListStoreOrders(c *gin.Context) {
	uid, ok := h.buyer(c)
	if !ok {
		return
	}
	storeID, err := parsePathStoreID(c.Param("store_id"))
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, err.Error())
		return
	}
	statuses, err := parseOrderStatusQuery(c.Query("status"))
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, err.Error())
		return
	}
	pq := response.ParsePageQuery(c, 10)
	list, total, err := h.svc.ListStoreOrders(c.Request.Context(), uid, storeID, statuses, pq.Page, pq.Size)
	if err != nil {
		writeError(c, err)
		return
	}
	response.SuccessList(c, list, pq.Page, pq.Size, total)
}

// GetStoreOrder GET /api/v1/mall/stores/:store_id/orders/:order_id
func (h *handler) GetStoreOrder(c *gin.Context) {
	uid, ok := h.buyer(c)
	if !ok {
		return
	}
	storeID, err := parsePathStoreID(c.Param("store_id"))
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, err.Error())
		return
	}
	orderID, ok := parseID(c, "order_id")
	if !ok {
		return
	}
	detail, err := h.svc.GetStoreOrder(c.Request.Context(), uid, storeID, orderID)
	if err != nil {
		writeError(c, err)
		return
	}
	response.Success(c, detail)
}

// CreateShipment POST /api/v1/mall/stores/:store_id/orders/:order_id/shipments
func (h *handler) CreateShipment(c *gin.Context) {
	uid, ok := h.buyer(c)
	if !ok {
		return
	}
	storeID, err := parsePathStoreID(c.Param("store_id"))
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, err.Error())
		return
	}
	orderID, ok := parseID(c, "order_id")
	if !ok {
		return
	}
	var body struct {
		Carrier    string                    `json:"carrier"`
		TrackingNo string                    `json:"tracking_no"`
		Remark     string                    `json:"remark"`
		Lines      []CreateShipmentLineInput `json:"lines"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, "参数错误")
		return
	}
	sh, err := h.svc.CreateShipment(c.Request.Context(), uid, storeID, CreateShipmentInput{
		OrderID: orderID, Carrier: body.Carrier, TrackingNo: body.TrackingNo,
		Remark: body.Remark, Lines: body.Lines,
	})
	if err != nil {
		writeError(c, err)
		return
	}
	response.SuccessCreated(c, sh)
}

// MarkShipmentReceived POST /api/v1/mall/stores/:store_id/shipments/:shipment_id/received
func (h *handler) MarkShipmentReceived(c *gin.Context) {
	uid, ok := h.buyer(c)
	if !ok {
		return
	}
	storeID, err := parsePathStoreID(c.Param("store_id"))
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, err.Error())
		return
	}
	shipmentID, ok := parseID(c, "shipment_id")
	if !ok {
		return
	}
	sh, err := h.svc.MarkShipmentReceived(c.Request.Context(), uid, storeID, shipmentID)
	if err != nil {
		writeError(c, err)
		return
	}
	response.Success(c, sh)
}

// ListStoreReturns GET /api/v1/mall/stores/:store_id/returns
func (h *handler) ListStoreReturns(c *gin.Context) {
	uid, ok := h.buyer(c)
	if !ok {
		return
	}
	storeID, err := parsePathStoreID(c.Param("store_id"))
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, err.Error())
		return
	}
	statuses, err := parseReturnStatusQuery(c.Query("status"))
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, err.Error())
		return
	}
	pq := response.ParsePageQuery(c, 10)
	list, total, err := h.svc.ListStoreReturns(c.Request.Context(), uid, storeID, statuses, pq.Page, pq.Size)
	if err != nil {
		writeError(c, err)
		return
	}
	response.SuccessList(c, list, pq.Page, pq.Size, total)
}

// GetStoreReturn GET /api/v1/mall/stores/:store_id/returns/:return_id
func (h *handler) GetStoreReturn(c *gin.Context) {
	uid, ok := h.buyer(c)
	if !ok {
		return
	}
	storeID, err := parsePathStoreID(c.Param("store_id"))
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, err.Error())
		return
	}
	returnID, ok := parseID(c, "return_id")
	if !ok {
		return
	}
	detail, err := h.svc.GetStoreReturn(c.Request.Context(), uid, storeID, returnID)
	if err != nil {
		writeError(c, err)
		return
	}
	response.Success(c, detail)
}

// ReviewReturn POST /api/v1/mall/stores/:store_id/returns/:return_id/review
func (h *handler) ReviewReturn(c *gin.Context) {
	uid, ok := h.buyer(c)
	if !ok {
		return
	}
	storeID, err := parsePathStoreID(c.Param("store_id"))
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, err.Error())
		return
	}
	returnID, ok := parseID(c, "return_id")
	if !ok {
		return
	}
	var body struct {
		Approve bool   `json:"approve"`
		Reason  string `json:"reason"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, "参数错误")
		return
	}
	detail, err := h.svc.ReviewReturn(c.Request.Context(), uid, storeID, returnID, body.Approve, body.Reason)
	if err != nil {
		writeError(c, err)
		return
	}
	response.Success(c, detail)
}

// ReceiveReturn POST /api/v1/mall/stores/:store_id/returns/:return_id/received
func (h *handler) ReceiveReturn(c *gin.Context) {
	uid, ok := h.buyer(c)
	if !ok {
		return
	}
	storeID, err := parsePathStoreID(c.Param("store_id"))
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, err.Error())
		return
	}
	returnID, ok := parseID(c, "return_id")
	if !ok {
		return
	}
	detail, err := h.svc.ReceiveReturn(c.Request.Context(), uid, storeID, returnID)
	if err != nil {
		writeError(c, err)
		return
	}
	response.Success(c, detail)
}

// ListManageProducts GET /api/v1/mall/stores/:store_id/manage/products
func (h *handler) ListManageProducts(c *gin.Context) {
	uid, ok := h.buyer(c)
	if !ok {
		return
	}
	storeID, err := parsePathStoreID(c.Param("store_id"))
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, err.Error())
		return
	}
	pq := response.ParsePageQuery(c, 20)
	list, total, err := h.svc.ListManageProducts(c.Request.Context(), uid, storeID, pq.Page, pq.Size)
	if err != nil {
		writeError(c, err)
		return
	}
	response.SuccessList(c, list, pq.Page, pq.Size, total)
}

// UpdateProduct PATCH /api/v1/mall/stores/:store_id/manage/products/:product_id
func (h *handler) UpdateProduct(c *gin.Context) {
	uid, ok := h.buyer(c)
	if !ok {
		return
	}
	storeID, err := parsePathStoreID(c.Param("store_id"))
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, err.Error())
		return
	}
	productID, ok := parseID(c, "product_id")
	if !ok {
		return
	}
	var body UpdateProductInput
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, "参数错误")
		return
	}
	out, err := h.svc.UpdateProduct(c.Request.Context(), uid, storeID, productID, body)
	if err != nil {
		writeError(c, err)
		return
	}
	response.Success(c, out)
}

// DeleteProduct DELETE /api/v1/mall/stores/:store_id/manage/products/:product_id
func (h *handler) DeleteProduct(c *gin.Context) {
	uid, ok := h.buyer(c)
	if !ok {
		return
	}
	storeID, err := parsePathStoreID(c.Param("store_id"))
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, err.Error())
		return
	}
	productID, ok := parseID(c, "product_id")
	if !ok {
		return
	}
	if err := h.svc.DeleteProduct(c.Request.Context(), uid, storeID, productID); err != nil {
		writeError(c, err)
		return
	}
	response.Success(c, gin.H{"ok": true})
}

// UpdateSKU PATCH /api/v1/mall/stores/:store_id/manage/skus/:sku_id
func (h *handler) UpdateSKU(c *gin.Context) {
	uid, ok := h.buyer(c)
	if !ok {
		return
	}
	storeID, err := parsePathStoreID(c.Param("store_id"))
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, err.Error())
		return
	}
	skuID, ok := parseID(c, "sku_id")
	if !ok {
		return
	}
	var body UpdateSKUInput
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, "参数错误")
		return
	}
	out, err := h.svc.UpdateSKU(c.Request.Context(), uid, storeID, skuID, body)
	if err != nil {
		writeError(c, err)
		return
	}
	response.Success(c, out)
}

// DeleteSKU DELETE /api/v1/mall/stores/:store_id/manage/skus/:sku_id
func (h *handler) DeleteSKU(c *gin.Context) {
	uid, ok := h.buyer(c)
	if !ok {
		return
	}
	storeID, err := parsePathStoreID(c.Param("store_id"))
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, err.Error())
		return
	}
	skuID, ok := parseID(c, "sku_id")
	if !ok {
		return
	}
	if err := h.svc.DeleteSKU(c.Request.Context(), uid, storeID, skuID); err != nil {
		writeError(c, err)
		return
	}
	response.Success(c, gin.H{"ok": true})
}

// ListReturnPolicies GET /api/v1/mall/stores/:store_id/return-policies
func (h *handler) ListReturnPolicies(c *gin.Context) {
	uid, ok := h.buyer(c)
	if !ok {
		return
	}
	storeID, err := parsePathStoreID(c.Param("store_id"))
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, err.Error())
		return
	}
	rows, err := h.svc.ListReturnPolicies(c.Request.Context(), uid, storeID)
	if err != nil {
		writeError(c, err)
		return
	}
	response.Success(c, gin.H{"items": rows})
}

// UpsertReturnPolicy PUT /api/v1/mall/stores/:store_id/return-policies
func (h *handler) UpsertReturnPolicy(c *gin.Context) {
	uid, ok := h.buyer(c)
	if !ok {
		return
	}
	storeID, err := parsePathStoreID(c.Param("store_id"))
	if err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, err.Error())
		return
	}
	var body struct {
		CategoryID      int64 `json:"category_id"`
		Returnable      int16 `json:"returnable"`
		WindowDays      int   `json:"window_days"`
		RestockOnRefund bool  `json:"restock_on_refund"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		response.Error(c, http.StatusBadRequest, response.CodeInvalidParams, "参数错误")
		return
	}
	p, err := h.svc.UpsertReturnPolicy(c.Request.Context(), uid, storeID, body.CategoryID, body.Returnable, body.WindowDays, body.RestockOnRefund)
	if err != nil {
		writeError(c, err)
		return
	}
	response.Success(c, p)
}

func parseReturnStatusQuery(raw string) ([]int16, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	out := make([]int16, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil || n < int(entity.MallReturnPending) || n > int(entity.MallReturnCancelled) {
			return nil, ErrInvalidStatus
		}
		out = append(out, int16(n))
	}
	return out, nil
}
