// user_routes.go 自建用户体系路由。
package router

import (
	"app/internal/delivery/http/controller"
	"app/internal/delivery/http/handler"
	"app/internal/delivery/http/middleware"
	"common/config"
	jwtmanager "common/jwt"
	"github.com/gin-gonic/gin"
)

// registerUserRoutes 注册 /api/v1/user 路由（自建 JWT 用户体系 + Supabase 认证）。
func registerUserRoutes(
	v1 *gin.RouterGroup,
	jwtManager *jwtmanager.Manager,
	userHandler *handler.UserHandler,
	sbAuth gin.HandlerFunc,
	accountGate gin.HandlerFunc,
	verifiedGate gin.HandlerFunc,
	addressCtrl *controller.AddressController,
	cfg config.Config,
) {
	userGroup := v1.Group("/user")
	if cfg.Auth.RequireHTTPSFor(cfg.AppEnv) {
		userGroup.Use(middleware.RequireHTTPS())
	}
	{
		userGroup.POST("/register", userHandler.Register)
		userGroup.POST("/login", userHandler.Login)
		userGroup.POST("/refresh", userHandler.Refresh)
		userGroup.POST("/phone/otp/send", userHandler.SendPhoneOTP)
		userGroup.POST("/phone/otp/verify", userHandler.VerifyPhoneOTP)
		userGroup.POST("/wechat/login", userHandler.LoginWithWechat)
		userGroup.POST("/huawei/login", userHandler.LoginWithHuawei)
		userGroup.POST("/email/verify", userHandler.VerifyEmail)
		userGroup.POST("/password/forgot", userHandler.ForgotPassword)
		userGroup.POST("/password/reset", userHandler.ResetPassword)
		if sbAuth != nil {
			// 身份只认 Session Auth 写入的 user_id，不要求客户端再传。
			chain := sessionAuthChain(sbAuth, accountGate)
			userGroup.POST("/logout", append(chain, userHandler.Logout)...)
			userGroup.POST("/email/verify/resend", append(chain, userHandler.ResendEmailVerification)...)
			// 注销账号属敏感操作：额外要求邮箱已验证（第三方/测试占位邮箱豁免）。
			deactivateChain := append([]gin.HandlerFunc{}, chain...)
			if verifiedGate != nil {
				deactivateChain = append(deactivateChain, verifiedGate)
			}
			userGroup.POST("/deactivate", append(deactivateChain, userHandler.Deactivate)...)
			if addressCtrl != nil {
				addrs := userGroup.Group("/addresses", chain...)
				addrs.GET("", addressCtrl.List)
				addrs.POST("", addressCtrl.Create)
				addrs.GET("/:address_id", addressCtrl.Get)
				addrs.PATCH("/:address_id", addressCtrl.Update)
				addrs.POST("/:address_id/default", addressCtrl.SetDefault)
				addrs.DELETE("/:address_id", addressCtrl.Delete)
			}
		}
	}
}
