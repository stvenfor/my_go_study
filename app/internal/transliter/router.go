// router.go 跟读 Feed 路由。
package transliter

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
	g := engine.Group("/api/v1/home")
	g.Use(shared.SessionAuthChain(r.sessionAuth, r.accountGate)...)
	g.GET("/transliter-feed", r.handler.Feed)
}
