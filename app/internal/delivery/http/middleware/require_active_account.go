// require_active_account.go 已登录请求在账号注销或停用时拒绝。
package middleware

import (
	"context"
	"errors"

	"app/internal/delivery/http/dto/response"
	"app/internal/usecase"
	"github.com/gin-gonic/gin"
)

// AccountChecker 判断会话账号是否还能调用业务接口。
type AccountChecker interface {
	AllowsRequest(ctx context.Context, userID string) error
}

// VersionedAccountChecker 可选的 token 版本校验；实现后 Gate 会带上 JWT 里的 tv。
type VersionedAccountChecker interface {
	AllowsRequestVersion(ctx context.Context, userID string, tokenVersion int32) error
}

// EmailVerificationChecker 敏感接口要求邮箱已验证。
type EmailVerificationChecker interface {
	AllowsVerifiedRequest(ctx context.Context, userID string) error
}

// RequireActiveAccount 拒绝已注销或停用的账号。锁定中的已有会话仍放行。
func RequireActiveAccount(check AccountChecker) gin.HandlerFunc {
	return func(c *gin.Context) {
		if check == nil {
			c.Next()
			return
		}
		user, ok := GetSupabaseUser(c)
		if !ok || user.ID == "" {
			response.BackendError(c, 401, "未登录")
			c.Abort()
			return
		}
		var err error
		if versioned, ok := check.(VersionedAccountChecker); ok {
			err = versioned.AllowsRequestVersion(c.Request.Context(), user.ID, user.TokenVersion)
		} else {
			err = check.AllowsRequest(c.Request.Context(), user.ID)
		}
		if err != nil {
			if errors.Is(err, usecase.ErrTokenRevoked) {
				response.BackendErrorWithCode(c, 401, response.CodeTokenRevoked, "登录状态已失效，请重新登录")
			} else {
				response.BackendError(c, 403, "账号不可用")
			}
			c.Abort()
			return
		}
		c.Next()
	}
}

// RequireVerifiedEmail 敏感接口（注销账号等）要求邮箱已验证；未实现 checker 时放行。
func RequireVerifiedEmail(check EmailVerificationChecker) gin.HandlerFunc {
	return func(c *gin.Context) {
		if check == nil {
			c.Next()
			return
		}
		user, ok := GetSupabaseUser(c)
		if !ok || user.ID == "" {
			response.BackendError(c, 401, "未登录")
			c.Abort()
			return
		}
		if err := check.AllowsVerifiedRequest(c.Request.Context(), user.ID); err != nil {
			if de, ok := usecase.AsDomainError(err); ok {
				response.BackendError(c, de.HTTPStatus, de.Message)
			} else {
				response.BackendError(c, 403, "请先完成邮箱验证")
			}
			c.Abort()
			return
		}
		c.Next()
	}
}
