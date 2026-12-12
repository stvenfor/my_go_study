// domain_error.go 领域错误：携带稳定的业务码、HTTP 状态与可直接展示的文案。
//
// Delivery 层只做「DomainError → 统一响应」的翻译，不再猜测错误文本；
// 内部错误（SQL、网络）不得把原始 message 透传给客户端。
package usecase

import (
	"errors"
	"net/http"
)

// 领域错误码（字符串稳定，供日志/告警聚合；HTTP 数值码由 delivery 映射）。
const (
	CodeInvalidParams      = "invalid_params"
	CodeUnauthorized       = "unauthorized"
	CodeForbidden          = "forbidden"
	CodeNotFound           = "not_found"
	CodeConflict           = "conflict"
	CodeRateLimited        = "rate_limited"
	CodeWeakPassword       = "weak_password"
	CodeTokenInvalid       = "token_invalid"
	CodeTokenRevoked       = "token_revoked"
	CodeEmailUnverified    = "email_unverified"
	CodeUnsupported        = "unsupported"
	CodeInternal           = "internal"
	CodeServiceUnavailable = "service_unavailable"
)

// DomainError 业务错误。
type DomainError struct {
	Code       string
	HTTPStatus int
	Message    string
	Err        error
}

func (e *DomainError) Error() string { return e.Message }

// Unwrap 支持 errors.Is/As 穿透到内部错误。
func (e *DomainError) Unwrap() error { return e.Err }

// NewDomainError 构造领域错误。
func NewDomainError(code string, status int, message string) *DomainError {
	return &DomainError{Code: code, HTTPStatus: status, Message: message}
}

// AsDomainError 提取链上的 DomainError。
func AsDomainError(err error) (*DomainError, bool) {
	var de *DomainError
	if errors.As(err, &de) {
		return de, true
	}
	return nil, false
}

var (
	// ErrAuthRateLimited 触发认证限流。
	ErrAuthRateLimited = NewDomainError(CodeRateLimited, http.StatusTooManyRequests, "操作过于频繁，请稍后再试")
	// ErrWeakPassword 密码强度不达标。
	ErrWeakPassword = NewDomainError(CodeWeakPassword, http.StatusBadRequest, "密码强度不足：至少 10 位，且需包含字母与数字")
	// ErrTokenInvalid 邮箱验证 / 找回密码 token 无效或已过期。
	ErrTokenInvalid = NewDomainError(CodeTokenInvalid, http.StatusBadRequest, "链接无效或已过期")
	// ErrTokenRevoked access token 版本过期（改密/注销后）。
	ErrTokenRevoked = NewDomainError(CodeTokenRevoked, http.StatusUnauthorized, "登录状态已失效，请重新登录")
	// ErrEmailNotVerified 需要先完成邮箱验证。
	ErrEmailNotVerified = NewDomainError(CodeEmailUnverified, http.StatusForbidden, "请先完成邮箱验证")
	// ErrAuthUnsupported 当前认证后端不支持该能力（如 Supabase 模式的找回密码）。
	ErrAuthUnsupported = NewDomainError(CodeUnsupported, http.StatusBadRequest, "当前认证方式不支持该操作")
)
