// email_async.go 邮件的两种实现：SMTP 直发与「入队后由 worker 发送」。
//
// 为什么改异步：认证邮件（验证邮箱 / 重置密码）在 HTTP 请求里同步发信，
// SMTP 一慢就把注册/找回密码接口拖到超时。改成 email:send 任务后，
// 接口只等入队，发信由 worker 在独立队列上做，失败也有重试与死信。
package usecase

import (
	"context"
	"fmt"
	"log"
	"net/smtp"
	"strings"

	"common/config"
)

// 邮件类型取值，与 core/queue 的 EmailKindVerify / EmailKindPasswordReset 一致。
const (
	EmailKindVerify        = "verify_email"
	EmailKindPasswordReset = "reset_password"
)

// SMTPEmailSender 真实 SMTP 实现（worker 侧）。
type SMTPEmailSender struct {
	cfg config.EmailConfig
}

// NewSMTPEmailSender 创建 SMTP 发信器。
func NewSMTPEmailSender(cfg config.EmailConfig) *SMTPEmailSender {
	return &SMTPEmailSender{cfg: cfg}
}

func (s *SMTPEmailSender) SendVerifyEmail(ctx context.Context, to, token string) error {
	return s.send(ctx, to, "验证你的邮箱", s.withLink("/verify-email", token,
		"请点击下面的链接完成邮箱验证："))
}

func (s *SMTPEmailSender) SendPasswordResetEmail(ctx context.Context, to, token string) error {
	return s.send(ctx, to, "重置密码", s.withLink("/reset-password", token,
		"请点击下面的链接重置密码（如非本人操作请忽略）："))
}

func (s *SMTPEmailSender) withLink(path, token, intro string) string {
	base := strings.TrimRight(strings.TrimSpace(s.cfg.BaseURL), "/")
	body := intro + "\n\n"
	if base != "" {
		body += base + path + "?token=" + token + "\n\n"
	}
	body += "校验码：" + token + "\n"
	return body
}

// send 通过 SMTP 发送纯文本邮件。
//
// 未配置 SMTP 时不报错、只打日志（token 在正文里）：这条路径发生在 worker 的
// email:send 任务里，返回 error 会让所有认证邮件堆进死信；本地联调需要能拿到 token。
// 换 SES/SendGrid 时实现「两个 Send* 方法」的接口即可，worker 装配处替换一行。
func (s *SMTPEmailSender) send(_ context.Context, to, subject, body string) error {
	if !s.cfg.Configured() {
		log.Printf("[auth-email] SMTP 未配置，仅记录日志 to=%s subject=%s\n%s", to, subject, body)
		return nil
	}
	from := s.cfg.FromAddr()
	if from == "" {
		return fmt.Errorf("smtp not configured: email.from / email.username is empty")
	}
	var auth smtp.Auth
	if strings.TrimSpace(s.cfg.Username) != "" {
		auth = smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, strings.TrimSpace(s.cfg.SMTPHost))
	}
	msg := strings.Join([]string{
		"From: " + from,
		"To: " + to,
		"Subject: " + subject,
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=UTF-8",
		"",
		body,
	}, "\r\n")
	return smtp.SendMail(s.cfg.SMTPAddr(), auth, from, []string{to}, []byte(msg))
}

// EmailEnqueuer 邮件入队端口（repository/queue 的 EmailEnqueuer 实现）。
type EmailEnqueuer interface {
	EnqueueEmail(ctx context.Context, kind, to, token string) (string, error)
}

// AsyncEmailSender 把发信改成投递 email:send 任务。
//
// 装配处：queue.enabled=true 时用 NewAsyncEmailSender(队列适配器) 替换同步实现；
// worker 侧再用 SMTPEmailSender（或日志实现）真正发信。
type AsyncEmailSender struct {
	enq EmailEnqueuer
}

// NewAsyncEmailSender 创建异步入队实现；enq 为 nil 时返回 nil（调用方回落同步路径）。
func NewAsyncEmailSender(enq EmailEnqueuer) *AsyncEmailSender {
	if enq == nil {
		return nil
	}
	return &AsyncEmailSender{enq: enq}
}

func (s *AsyncEmailSender) SendVerifyEmail(ctx context.Context, to, token string) error {
	return s.enqueue(ctx, EmailKindVerify, to, token)
}

func (s *AsyncEmailSender) SendPasswordResetEmail(ctx context.Context, to, token string) error {
	return s.enqueue(ctx, EmailKindPasswordReset, to, token)
}

func (s *AsyncEmailSender) enqueue(ctx context.Context, kind, to, token string) error {
	if s == nil || s.enq == nil {
		return fmt.Errorf("email enqueuer not configured")
	}
	if _, err := s.enq.EnqueueEmail(ctx, kind, to, token); err != nil {
		return fmt.Errorf("enqueue %s mail: %w", kind, err)
	}
	return nil
}
