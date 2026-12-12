// auth_audit.go 登录审计：结构化日志 + 落库。
//
// 请求侧通过 WithAuditMeta 把 IP/UA/device_id 放进 context，Usecase 在
// 成功/失败分支统一记录，避免把 HTTP 细节泄漏到业务层。
package usecase

import (
	"context"
	"log"
	"strings"

	"model/entity"
)

// AuditMeta 请求来源信息。
type AuditMeta struct {
	IP        string
	UserAgent string
	DeviceID  string
}

type auditMetaKey struct{}

// WithAuditMeta 把审计上下文注入 context。
func WithAuditMeta(ctx context.Context, meta AuditMeta) context.Context {
	return context.WithValue(ctx, auditMetaKey{}, meta)
}

func auditMetaFromContext(ctx context.Context) AuditMeta {
	if v, ok := ctx.Value(auditMetaKey{}).(AuditMeta); ok {
		return v
	}
	return AuditMeta{}
}

// AuthAuditWriter 审计落库端口。
type AuthAuditWriter interface {
	WriteLoginAudit(ctx context.Context, audit entity.AuthLoginAudit) error
}

// 审计结果/原因常量。
const (
	AuditResultSuccess = "success"
	AuditResultFailure = "failure"

	AuditReasonInvalidPassword = "invalid_password"
	AuditReasonUnknownAccount  = "unknown_account"
	AuditReasonAccountLocked   = "account_locked"
	AuditReasonAccountDisabled = "account_disabled"
	AuditReasonRateLimited     = "rate_limited"
	AuditReasonInvalidToken    = "invalid_token"
	AuditReasonRefreshReused   = "refresh_reused"
	AuditReasonRegistered      = "registered"
)

// recordAudit 写日志 + 落库；落库失败不影响主流程。
func (u *LocalAuthUsecase) recordAudit(ctx context.Context, userID, email, result, reason string) {
	meta := auditMetaFromContext(ctx)
	email = strings.ToLower(strings.TrimSpace(email))
	log.Printf("[auth-audit] result=%s reason=%s user_id=%s email=%s ip=%s device_id=%s",
		result, reason, userID, email, meta.IP, meta.DeviceID)
	if u.audits == nil {
		return
	}
	audit := entity.AuthLoginAudit{
		UserID:    userID,
		Email:     email,
		IP:        meta.IP,
		UserAgent: truncate(meta.UserAgent, 512),
		DeviceID:  meta.DeviceID,
		Result:    result,
		Reason:    reason,
	}
	if err := u.audits.WriteLoginAudit(ctx, audit); err != nil {
		log.Printf("[auth-audit] 落库失败: %v", err)
	}
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}
