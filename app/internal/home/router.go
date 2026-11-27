// router.go 首页待办 / 入店申请路由。
package home

import (
	"app/internal/shared"
	"github.com/gin-gonic/gin"
)

// Router 挂载 home 域路由。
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

// Register 挂载 /api/v1/home 与 /api/v1/stores/:store_id/join-applications。
func (r *Router) Register(engine *gin.Engine) {
	if r == nil || r.handler == nil || r.sessionAuth == nil {
		return
	}
	v1 := engine.Group("/api/v1")
	chain := shared.SessionAuthChain(r.sessionAuth, r.accountGate)

	home := v1.Group("/home")
	home.Use(chain...)
	{
		home.GET("/dashboard", r.handler.Dashboard)
		// 首页「公司数据 → 查看更多 → 数据台账」：收支记录（按会话 user_id）。
		home.GET("/ledger", r.handler.Ledger)
		// 首页本地静态内容：全部服务 / 收藏 / 搜索页 / 热榜 / 学习报告 / 投资策略。
		home.GET("/catalog", r.handler.Catalog)
		home.POST("/favorites", r.handler.AddFavorite)
		home.DELETE("/favorites/:serviceId", r.handler.RemoveFavorite)
		home.GET("/search/meta", r.handler.SearchMeta)
		home.GET("/hot-rank", r.handler.HotRank)
		home.GET("/learning-report", r.handler.LearningReport)
		home.GET("/strategy", r.handler.Strategy)
		home.GET("/todo-cards", r.handler.ListTodoCards)
		home.GET("/join-applications", r.handler.ListPendingJoinApplications)
		home.POST("/join-applications/:application_id/approve", r.handler.ApproveJoinApplication)
		home.POST("/join-applications/:application_id/reject", r.handler.RejectJoinApplication)
		home.GET("/follow-up-customers", r.handler.ListOverdueCustomers)
		home.GET("/after-sales-appointments", r.handler.ListPendingAppointments)
		home.GET("/store-review-orders", r.handler.ListPendingReviewOrders)
	}

	stores := v1.Group("/stores")
	stores.Use(chain...)
	{
		stores.POST("/:store_id/join-applications", r.handler.ApplyToStore)
	}
}
