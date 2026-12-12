// auth_wiring.go 认证子系统装配工厂。
//
// 从 main.go 抽出的目的：认证依赖（仓储、限流、审计、邮件、两道 gate）只在这里
// 组装，main 只拿结果；替换 provider 或新增认证能力不需要再改启动主流程。
package main

import (
	"app/internal/delivery/http/middleware"
	"app/internal/repository/postgres"
	redisrepo "app/internal/repository/redis"
	"app/internal/usecase"
	"common/config"
	jwtmanager "common/jwt"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// localAuthStack 本地认证装配结果。
type localAuthStack struct {
	Auth         *usecase.LocalAuthUsecase
	AccountGate  gin.HandlerFunc
	VerifiedGate gin.HandlerFunc
}

// buildLocalAuthStack 组装本机 Postgres Auth（含限流、审计与邮箱能力）。
func buildLocalAuthStack(
	db *gorm.DB,
	redisClient *redis.Client,
	jwtMgr *jwtmanager.Manager,
	cfg *config.Config,
) localAuthStack {
	authRepo := postgres.NewAuthRepository(db)

	var limiter usecase.AuthRateLimiter = usecase.NewMemoryAuthRateLimiter()
	if redisClient != nil {
		limiter = redisrepo.NewAuthRateLimiter(redisClient)
	}

	localAuth := usecase.NewLocalAuthUsecase(
		authRepo, // UserRepository
		authRepo, // AuthTokenRepository
		jwtMgr,
		cfg.Auth,
		cfg.AppEnv,
		usecase.WithRateLimiter(limiter),
		usecase.WithAuditRepository(authRepo),
		usecase.WithEmailSender(usecase.LogEmailSender{}),
	)

	return localAuthStack{
		Auth:         localAuth,
		AccountGate:  middleware.RequireActiveAccount(localAuth),
		VerifiedGate: middleware.RequireVerifiedEmail(localAuth),
	}
}
