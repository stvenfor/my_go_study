// router.go 文章域路由：GET /api/v1/articles/:id（公开读，带凭据时保留真实身份）。
package article

import (
	"app/internal/delivery/http/middleware"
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
	if r == nil || r.handler == nil {
		return
	}
	g := engine.Group("/api/v1/articles")
	if r.sessionAuth != nil {
		g.Use(middleware.OptionalSessionAuthChain(r.sessionAuth, r.accountGate)...)
	}
	g.GET("/:id", r.handler.Get)
}
