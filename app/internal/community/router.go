// router.go 社区（话题 / 动态 / 点赞 / 评论 / 关注 / 搜索）路由。
//
// 按 mashenGOAI 的形态：每域一个 Router struct + Register(engine)，
// 取代原先 router.Options 里传 controller + registerXxxRoutes 的集中式装配。
package community

import (
	"app/internal/delivery/http/middleware"
	"app/internal/shared"
	"github.com/gin-gonic/gin"
)

// Router 挂载 community 域路由。
type Router struct {
	handler     *handler
	sessionAuth gin.HandlerFunc
	accountGate gin.HandlerFunc
	// 联调环境允许匿名读社区公开数据：Android debug 用本地 mock 会话（无真实 JWT），
	// 其 token 过不了 LocalSessionAuth，导致首屏动态一直 401。正式环境恒为 false。
	allowAnonRead bool
}

// NewRouter 创建。sessionAuth 为 nil 表示业务认证未启用，Register 会直接跳过
// （与原先 router.Setup 里 `businessAuth && ctrl != nil && sessionAuth != nil` 等价）。
func NewRouter(svc *Service, sessionAuth, accountGate gin.HandlerFunc, allowAnonRead bool) *Router {
	return &Router{
		handler:       newHandler(svc),
		sessionAuth:   sessionAuth,
		accountGate:   accountGate,
		allowAnonRead: allowAnonRead,
	}
}

// Register 挂载 /api/v1/community。12 条路由，对照切片前 community_routes.go 基线。
func (r *Router) Register(engine *gin.Engine) {
	if r == nil || r.handler == nil || r.sessionAuth == nil {
		return
	}
	v1 := engine.Group("/api/v1")
	chain := shared.SessionAuthChain(r.sessionAuth, r.accountGate)

	// 读接口在联调环境允许匿名，但带凭据时必须走严格链：合法身份保留（关注/本人标记），
	// 半套凭据/坏 token/被禁用账号照常 401/403，不能静默降级成匿名。
	// 写接口始终严格鉴权。两组路径互不重叠。
	reads := v1.Group("/community")
	if r.allowAnonRead {
		reads.Use(middleware.OptionalSessionAuthChain(r.sessionAuth, r.accountGate)...)
	} else {
		reads.Use(chain...)
	}
	{
		reads.GET("/topics", r.handler.ListTopics)
		reads.GET("/topics/search", r.handler.SearchTopics)
		reads.GET("/search", r.handler.Search)
		reads.GET("/posts", r.handler.ListPosts)
		reads.GET("/posts/:id/comments", r.handler.ListComments)
	}

	writes := v1.Group("/community")
	writes.Use(chain...)
	{
		writes.POST("/posts", r.handler.CreatePost)
		writes.DELETE("/posts/:id", r.handler.DeletePost)
		writes.POST("/posts/:id/like", r.handler.LikePost)
		writes.DELETE("/posts/:id/like", r.handler.UnlikePost)
		writes.POST("/posts/:id/comments", r.handler.AddComment)
		writes.POST("/users/:id/follow", r.handler.FollowUser)
		writes.DELETE("/users/:id/follow", r.handler.UnfollowUser)
	}

	// 统一评论（/api/v1/comments）：读始终可选鉴权（匿名可读，带凭据则保留真实身份），
	// 写始终严格链。仅在 service 已接线 canonical store 时注册，避免暴露空壳端点。
	if r.handler.svc != nil && r.handler.svc.unified != nil {
		unifiedReads := v1.Group("/comments")
		unifiedReads.Use(middleware.OptionalSessionAuthChain(r.sessionAuth, r.accountGate)...)
		{
			unifiedReads.GET("", r.handler.ListUnifiedComments)
			unifiedReads.GET("/:id/replies", r.handler.ListUnifiedReplies)
		}
		unifiedWrites := v1.Group("/comments")
		unifiedWrites.Use(chain...)
		{
			unifiedWrites.POST("", r.handler.CreateUnifiedComment)
			unifiedWrites.POST("/:id/like", r.handler.LikeUnifiedComment)
			unifiedWrites.DELETE("/:id/like", r.handler.UnlikeUnifiedComment)
			unifiedWrites.DELETE("/:id", r.handler.DeleteUnifiedComment)
			unifiedWrites.POST("/:id/pin", r.handler.PinUnifiedComment)
			unifiedWrites.DELETE("/:id/pin", r.handler.UnpinUnifiedComment)
			unifiedWrites.PATCH("/:id/moderation", r.handler.ModerateUnifiedComment)
		}
	}
}
