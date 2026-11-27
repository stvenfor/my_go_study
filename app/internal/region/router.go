// router.go 行政区划路由。
package region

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
	g := engine.Group("/api/v1/regions")
	g.Use(shared.SessionAuthChain(r.sessionAuth, r.accountGate)...)
	{
		g.GET("", r.handler.List)
		g.GET("/tree", r.handler.Tree)
	}
}
