// email_sender.go 邮件发送端口。
//
// 当前仓库未接入 SMTP，默认实现只写结构化日志（含 token），
// 生产接入邮件服务时实现 EmailSender 并注入即可。
package usecase

import (
	"context"
	"log"
	"strings"
)

// EmailSender 邮箱验证 / 找回密码邮件。
type EmailSender interface {
	SendVerifyEmail(ctx context.Context, to, token string) error
	SendPasswordResetEmail(ctx context.Context, to, token string) error
}

// LogEmailSender 开发环境实现：把 token 打到日志，便于本地联调。
type LogEmailSender struct {
	// BaseURL 拼接可点击链接，留空则只输出 token。
	BaseURL string
}

func (s LogEmailSender) SendVerifyEmail(_ context.Context, to, token string) error {
	log.Printf("[auth-email] verify_email to=%s token=%s link=%s", to, token, s.link("/verify-email", token))
	return nil
}

func (s LogEmailSender) SendPasswordResetEmail(_ context.Context, to, token string) error {
	log.Printf("[auth-email] reset_password to=%s token=%s link=%s", to, token, s.link("/reset-password", token))
	return nil
}

func (s LogEmailSender) link(path, token string) string {
	base := strings.TrimRight(strings.TrimSpace(s.BaseURL), "/")
	if base == "" {
		return ""
	}
	return base + path + "?token=" + token
}
