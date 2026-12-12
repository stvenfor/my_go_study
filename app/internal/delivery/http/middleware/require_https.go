// require_https.go 正式环境认证接口强制 HTTPS（可识别反向代理的 X-Forwarded-Proto）。
package middleware

import (
	"net"
	"net/http"
	"strings"

	"app/internal/delivery/http/dto/response"
	"github.com/gin-gonic/gin"
)

// RequireHTTPS 在生产环境拒绝明文 HTTP 的认证请求。
// 本机回环（健康检查/容器内探针）豁免；反向代理需设置 X-Forwarded-Proto: https。
func RequireHTTPS() gin.HandlerFunc {
	return func(c *gin.Context) {
		if requestIsSecure(c) || isLoopback(c.ClientIP()) {
			c.Next()
			return
		}
		response.Error(c, http.StatusUpgradeRequired, response.CodeForbidden, "请使用 HTTPS 访问认证接口")
		c.Abort()
	}
}

func requestIsSecure(c *gin.Context) bool {
	if c.Request.TLS != nil {
		return true
	}
	proto := strings.ToLower(strings.TrimSpace(c.GetHeader("X-Forwarded-Proto")))
	return proto == "https"
}

func isLoopback(ip string) bool {
	host := strings.TrimSpace(ip)
	if host == "" {
		return false
	}
	if parsed := net.ParseIP(host); parsed != nil {
		return parsed.IsLoopback()
	}
	return false
}
