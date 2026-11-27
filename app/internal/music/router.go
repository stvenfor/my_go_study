// router.go 音乐域路由。
package music

import (
	"app/internal/shared"
	"github.com/gin-gonic/gin"
)

// Router 挂载 music 域路由。
type Router struct {
	handler     *handler
	sessionAuth gin.HandlerFunc
	accountGate gin.HandlerFunc
}

// NewRouter 创建。sessionAuth 为 nil 时 Register 直接跳过。
func NewRouter(svc *Service, sessionAuth, accountGate gin.HandlerFunc) *Router {
	return &Router{handler: newHandler(svc), sessionAuth: sessionAuth, accountGate: accountGate}
}

// Register 挂载 /api/v1/music。
func (r *Router) Register(engine *gin.Engine) {
	if r == nil || r.handler == nil || r.sessionAuth == nil {
		return
	}
	g := engine.Group("/api/v1/music")
	g.Use(shared.SessionAuthChain(r.sessionAuth, r.accountGate)...)
	{
		g.GET("/tracks", r.handler.List)
		g.GET("/now-playing", r.handler.NowPlaying)
	}
}
