// router.go 我的服务域路由。
package mine_service

import (
	"app/internal/shared"
	"github.com/gin-gonic/gin"
)

// Router 挂载 /api/v1/mine 下的内容与提交路由。
type Router struct {
	handler     *handler
	sessionAuth gin.HandlerFunc
	accountGate gin.HandlerFunc
}

func NewRouter(svc *Service, sessionAuth, accountGate gin.HandlerFunc) *Router {
	return &Router{handler: newHandler(svc), sessionAuth: sessionAuth, accountGate: accountGate}
}

func (r *Router) Register(engine *gin.Engine) {
	if r == nil || r.handler == nil || r.sessionAuth == nil {
		return
	}
	g := engine.Group("/api/v1/mine")
	g.Use(shared.SessionAuthChain(r.sessionAuth, r.accountGate)...)
	{
		g.GET("/sms-templates", r.handler.SmsTemplates)
		g.GET("/reminders", r.handler.Reminders)
		g.GET("/buy-qa", r.handler.BuyQA)
		g.GET("/posters", r.handler.Posters)
		g.GET("/payment-code", r.handler.PaymentCode)
		g.GET("/invite", r.handler.Invite)
		g.POST("/cooperation-applications", r.handler.CreateCooperation)
		g.POST("/feedback", r.handler.CreateFeedback)
	}
}
