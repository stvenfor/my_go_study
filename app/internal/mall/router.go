// router.go 门店商城路由。
//
// 按 mashenGOAI 的形态：每域一个 Router struct + Register(engine)，
// 取代原先 router.Options 里传 controller + registerXxxRoutes 的集中式装配。
package mall

import (
	"app/internal/shared"
	"github.com/gin-gonic/gin"
)

// Router 挂载 mall 域路由。
type Router struct {
	handler     *handler
	sessionAuth gin.HandlerFunc
	accountGate gin.HandlerFunc
}

// NewRouter 创建。sessionAuth 为 nil 表示业务认证未启用，Register 会直接跳过。
func NewRouter(svc *Service, sessionAuth, accountGate gin.HandlerFunc) *Router {
	return &Router{
		handler:     newHandler(svc),
		sessionAuth: sessionAuth,
		accountGate: accountGate,
	}
}

// BulkheadLimits 实现 shared.Bulkhead：商城下单/支付/退款都要开事务、跨服务调
// catalog/order，并发打满时表现为整体延迟抬升，单实例在途限在 64。
func (r *Router) BulkheadLimits() map[string]int {
	return map[string]int{"/api/v1/mall": 64}
}

// Register 挂载 /api/v1/mall。
//
// 切片前由 router.Setup 里的 `opts.Config.Auth.IsLocalProvider()` 门控（仅本地
// provider 注册），装配层保持同一门控（main.go 只在本地分支构造本域 Service）。
func (r *Router) Register(engine *gin.Engine) {
	if r == nil || r.handler == nil || r.sessionAuth == nil {
		return
	}
	v1 := engine.Group("/api/v1")
	chain := shared.SessionAuthChain(r.sessionAuth, r.accountGate)

	g := v1.Group("/mall")
	g.Use(chain...)
	{
		g.POST("/products", r.handler.CreateProduct)
		g.POST("/products/:product_id/skus", r.handler.CreateSKU)
		g.POST("/skus/:sku_id/codes", r.handler.AddVirtualCodes)

		g.GET("/stores/:store_id/products", r.handler.ListProducts)
		g.GET("/stores/:store_id/products/:product_id", r.handler.GetProduct)

		g.POST("/cart", r.handler.UpsertCart)
		g.GET("/cart", r.handler.ListCart)

		g.GET("/orders", r.handler.ListOrders)
		g.POST("/orders", r.handler.CreateOrder)
		g.GET("/orders/:order_id", r.handler.GetOrder)
		g.POST("/orders/:order_id/pay", r.handler.PayOrder)
		g.POST("/orders/:order_id/cancel", r.handler.CancelOrder)
		g.GET("/orders/:order_id/shipments", r.handler.ListOrderShipments)
		g.POST("/orders/:order_id/returns", r.handler.ApplyReturn)

		g.GET("/returns", r.handler.ListMyReturns)
		g.GET("/returns/:return_id", r.handler.GetMyReturn)
		g.POST("/returns/:return_id/cancel", r.handler.CancelReturn)
		g.POST("/returns/:return_id/ship-back", r.handler.SubmitReturnTracking)

		g.GET("/stores/:store_id/orders", r.handler.ListStoreOrders)
		g.GET("/stores/:store_id/orders/:order_id", r.handler.GetStoreOrder)
		g.POST("/stores/:store_id/orders/:order_id/shipments", r.handler.CreateShipment)
		g.POST("/stores/:store_id/shipments/:shipment_id/received", r.handler.MarkShipmentReceived)
		g.GET("/stores/:store_id/returns", r.handler.ListStoreReturns)
		g.GET("/stores/:store_id/returns/:return_id", r.handler.GetStoreReturn)
		g.POST("/stores/:store_id/returns/:return_id/review", r.handler.ReviewReturn)
		g.POST("/stores/:store_id/returns/:return_id/received", r.handler.ReceiveReturn)
		g.GET("/stores/:store_id/return-policies", r.handler.ListReturnPolicies)
		g.PUT("/stores/:store_id/return-policies", r.handler.UpsertReturnPolicy)
		g.GET("/stores/:store_id/manage/products", r.handler.ListManageProducts)
		g.PATCH("/stores/:store_id/manage/products/:product_id", r.handler.UpdateProduct)
		g.DELETE("/stores/:store_id/manage/products/:product_id", r.handler.DeleteProduct)
		g.PATCH("/stores/:store_id/manage/skus/:sku_id", r.handler.UpdateSKU)
		g.DELETE("/stores/:store_id/manage/skus/:sku_id", r.handler.DeleteSKU)
	}
}
