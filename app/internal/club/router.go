// router.go 车友会路由。
package club

import (
	"app/internal/shared"
	"github.com/gin-gonic/gin"
)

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
	g := engine.Group("/api/v1/home/club")
	g.Use(shared.SessionAuthChain(r.sessionAuth, r.accountGate)...)
	{
		g.GET("", r.handler.Overview)
		g.GET("/posts", r.handler.Posts)
		g.POST("/join", r.handler.Join)
	}
}
