// router.go 蓝牙设备域路由。
//
// 跟 points / region 一样：本域自带 Router 结构体，由 main.go 追加到
// router.Options.DomainRouters；sessionAuth 为 nil（业务认证未启用）时
// 整组不注册，避免留下没有鉴权的空路由。
package device

import (
	"app/internal/shared"
	"github.com/gin-gonic/gin"
)

// Router 挂载 device 域路由。
type Router struct {
	handler     *handler
	sessionAuth gin.HandlerFunc
	accountGate gin.HandlerFunc
}

// NewRouter 创建。
func NewRouter(svc *Service, sessionAuth, accountGate gin.HandlerFunc) *Router {
	return &Router{handler: newHandler(svc), sessionAuth: sessionAuth, accountGate: accountGate}
}

// Register 挂载 /api/v1/devices。
func (r *Router) Register(engine *gin.Engine) {
	if r == nil || r.handler == nil || r.sessionAuth == nil {
		return
	}
	g := engine.Group("/api/v1/devices")
	g.Use(shared.SessionAuthChain(r.sessionAuth, r.accountGate)...)
	{
		g.POST("", r.handler.Bind)
		g.GET("", r.handler.List)
		g.POST("/:sn/telemetry", r.handler.ReportTelemetry)
		g.GET("/:sn/firmware", r.handler.Firmware)
	}
}
