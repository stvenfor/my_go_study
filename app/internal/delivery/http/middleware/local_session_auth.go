// local_session_auth.go 校验本地 UUID JWT + 单设备 session。
package middleware

import (
	"strings"

	"app/internal/delivery/http/dto/response"
	"app/internal/usecase"
	pkgauth "common/auth"
	jwtmanager "common/jwt"
	"github.com/gin-gonic/gin"
)

// LocalSessionAuth 校验本地 access JWT 与 Redis device session；上下文键与 Supabase 路径一致。
func LocalSessionAuth(jwtMgr *jwtmanager.Manager, sessionUC *usecase.DeviceSessionUsecase) gin.HandlerFunc {
	return func(c *gin.Context) {
		token := bearerToken(c.GetHeader("Authorization"))
		if token == "" {
			response.BackendErrorWithCode(c, 401, response.CodeTokenInvalid, "未提供 Authorization 头")
			c.Abort()
			return
		}

		claims, err := jwtMgr.ParseUUID(token)
		if err != nil {
			response.BackendErrorWithCode(c, 401, response.CodeTokenInvalid, "token 无效")
			c.Abort()
			return
		}

		user := pkgauth.SupabaseUser{
			ID:           claims.Subject,
			Email:        claims.Email,
			TokenVersion: claims.TokenVersion,
		}

		sessionID := strings.TrimSpace(c.GetHeader(HeaderSessionID))
		deviceID := strings.TrimSpace(c.GetHeader(HeaderDeviceID))
		if sessionUC != nil {
			if err := sessionUC.Validate(c.Request.Context(), user.ID, user.Email, sessionID, deviceID); err != nil {
				abortDeviceSessionError(c, err)
				return
			}
		}

		c.Set(ContextSupabaseUserKey, user)
		c.Set(ContextAccessTokenKey, token)
		c.Next()
	}
}
