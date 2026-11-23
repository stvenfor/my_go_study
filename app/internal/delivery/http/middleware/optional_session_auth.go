// optional_session_auth.go 联调环境「可选鉴权」的逐步包装器。
//
// 设计约束（不能写成单个中间件里 auth(c); gate(c)）：注入的 strict handler
// 内部成功时会调用 c.Next()，把后续链（含路由 handler）嵌套执行完才返回——
// 在同一个包装器里接着调 gate 就太晚了。因此这里按链上每一 strict 步骤
// 生成一个独立包装器：匿名请求该步自己 c.Next() 跳过自己、链继续；带凭据
// 的请求直接调 strict 本体（其内部 c.Next() 推进到链的下一元素）。链序
// auth → gate → handler 与严格环境完全一致，gate 拒绝时 Abort 保证
// handler 永不执行。
//
// 匿名判定：Authorization、X-Session-ID、X-Device-ID 三个头全为空才算匿名；
// 任一头出现都走 strict——半凭据（有会话头没 Authorization）会被 Session
// Auth 以 401 拒绝，绝不伪造身份。
package middleware

import (
	"github.com/gin-gonic/gin"
)

// hasAnyCredential 请求带了任一身份凭据头（Authorization / 会话 / 设备）。
func hasAnyCredential(c *gin.Context) bool {
	return c.GetHeader("Authorization") != "" ||
		c.GetHeader("X-Session-ID") != "" ||
		c.GetHeader("X-Device-ID") != ""
}

// optionalStep 包装一个 strict 中间件：匿名时跳过该步（自己 c.Next()），
// 带凭据时执行 strict（其内部 c.Next() 推进链）。
func optionalStep(strict gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !hasAnyCredential(c) {
			c.Next()
			return
		}
		strict(c)
	}
}

// OptionalSessionAuthChain 联调读链：auth（可选）→ accountGate（可选）。
// 步骤顺序与严格链一致；gate 拒绝时受保护 handler 永不执行。
func OptionalSessionAuthChain(auth, accountGate gin.HandlerFunc) []gin.HandlerFunc {
	chain := []gin.HandlerFunc{optionalStep(auth)}
	if accountGate != nil {
		chain = append(chain, optionalStep(accountGate))
	}
	return chain
}
