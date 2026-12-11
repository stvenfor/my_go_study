// tasks.go 定义任务类型与 envelope（RabbitMQ JSON）。
package queue

import (
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
)

const (
	TypeRealtimePushNotify       = "realtime:push_notify"
	TypeScheduledBroadcastNotify = "scheduled:broadcast_notify"
	TypeSendSMS                  = "sms:send"
	TypeJPushRegister            = "jpush:register"
	// TypePaymentQueryPending 主动查单兜底：扫超时未核销的渠道流水并向渠道查单。
	TypePaymentQueryPending = "payment:query_pending"
	// TypePaymentReconcile T+1 对账：比对本日流水与渠道事实，差异落表。
	TypePaymentReconcile = "payment:reconcile"
	// TypeEmailSend 认证邮件异步发送（验证邮箱 / 重置密码）。
	TypeEmailSend = "email:send"
	// TypeNotifyFanout 一条通知扇出给多个用户（社区点赞/评论/关注）。
	TypeNotifyFanout = "notify:fanout"
)

// 邮件类型取值（EmailSendPayload.Kind）。
const (
	EmailKindVerify        = "verify_email"
	EmailKindPasswordReset = "reset_password"
)

// Envelope 入队/消费统一信封。
type Envelope struct {
	Type    string          `json:"type"`
	TaskID  string          `json:"task_id"`
	Payload json.RawMessage `json:"payload"`
}

// PushNotifyPayload Realtime 推送任务载荷。
type PushNotifyPayload struct {
	UserID string         `json:"userId"`
	Topic  string         `json:"topic"`
	Title  string         `json:"title"`
	Body   string         `json:"body"`
	Name   string         `json:"name"`
	Extra  map[string]any `json:"extra,omitempty"`
}

// SendSMSPayload 短信发送任务载荷（生产 OTP 预留）。
type SendSMSPayload struct {
	Phone   string `json:"phone"`
	Message string `json:"message"`
}

// JPushRegisterPayload 极光推送注册任务载荷（预留）。
type JPushRegisterPayload struct {
	UserID     string `json:"userId"`
	DeviceID   string `json:"deviceId"`
	Platform   string `json:"platform"`
	RegisterID string `json:"registerId"`
}

// BroadcastNotifyPayload 定时广播任务载荷。
type BroadcastNotifyPayload struct {
	ScheduleSlot string `json:"scheduleSlot,omitempty"`
}

// PaymentQueryPendingPayload 主动查单任务载荷。阈值/批量一律取 worker 侧
// scheduler.payment.*，不放载荷：改配置不用重放旧任务，避免队列里留着过期参数。
type PaymentQueryPendingPayload struct{}

// PaymentReconcilePayload T+1 对账任务载荷。
// Date 为空表示「昨天」；显式传 2026-11-03 可人工补跑某日。
type PaymentReconcilePayload struct {
	Date string `json:"date,omitempty"`
}

// EmailSendPayload 邮件发送任务载荷。
// Kind 区分模板（verify_email / reset_password），Token 是邮件里的链接凭证。
type EmailSendPayload struct {
	Kind  string `json:"kind"`
	To    string `json:"to"`
	Token string `json:"token"`
}

// NotifyFanoutPayload 一条通知扇出给多个用户。
//
// 扇出在 worker 侧展开成单用户的 realtime:push_notify，子任务 ID 由
// 「父任务 ID + 用户」派生，重投时天然幂等（不会给同一用户重复推送）。
type NotifyFanoutPayload struct {
	UserIDs []string       `json:"userIds"`
	Topic   string         `json:"topic,omitempty"`
	Title   string         `json:"title"`
	Body    string         `json:"body"`
	Name    string         `json:"name,omitempty"`
	Extra   map[string]any `json:"extra,omitempty"`
}

func newEnvelope(taskType string, payload any, taskID string) (Envelope, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return Envelope{}, fmt.Errorf("marshal payload: %w", err)
	}
	if taskID == "" {
		taskID = uuid.NewString()
	}
	return Envelope{Type: taskType, TaskID: taskID, Payload: data}, nil
}

// NewBroadcastNotifyTask 创建定时广播任务。
func NewBroadcastNotifyTask(p BroadcastNotifyPayload) (Envelope, error) {
	return newEnvelope(TypeScheduledBroadcastNotify, p, "")
}

// ParseBroadcastNotifyPayload 解析定时广播任务载荷。
func ParseBroadcastNotifyPayload(payload []byte) (BroadcastNotifyPayload, error) {
	var p BroadcastNotifyPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return BroadcastNotifyPayload{}, fmt.Errorf("unmarshal broadcast payload: %w", err)
	}
	return p, nil
}

// NewPushNotifyTask 创建 Realtime 推送任务。
func NewPushNotifyTask(p PushNotifyPayload) (Envelope, error) {
	return newEnvelope(TypeRealtimePushNotify, p, "")
}

// ParsePushNotifyPayload 解析 Realtime 推送任务载荷。
func ParsePushNotifyPayload(payload []byte) (PushNotifyPayload, error) {
	var p PushNotifyPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return PushNotifyPayload{}, fmt.Errorf("unmarshal push payload: %w", err)
	}
	return p, nil
}

// NewSendSMSTask 创建短信发送任务。
func NewSendSMSTask(p SendSMSPayload) (Envelope, error) {
	return newEnvelope(TypeSendSMS, p, "")
}

// NewJPushRegisterTask 创建极光推送注册任务。
func NewJPushRegisterTask(p JPushRegisterPayload) (Envelope, error) {
	return newEnvelope(TypeJPushRegister, p, "")
}

// NewPaymentQueryPendingTask 创建主动查单任务。
func NewPaymentQueryPendingTask(p PaymentQueryPendingPayload) (Envelope, error) {
	return newEnvelope(TypePaymentQueryPending, p, "")
}

// ParsePaymentQueryPendingPayload 解析主动查单任务载荷。
func ParsePaymentQueryPendingPayload(payload []byte) (PaymentQueryPendingPayload, error) {
	var p PaymentQueryPendingPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return PaymentQueryPendingPayload{}, fmt.Errorf("unmarshal payment query payload: %w", err)
	}
	return p, nil
}

// NewPaymentReconcileTask 创建 T+1 对账任务。
func NewPaymentReconcileTask(p PaymentReconcilePayload) (Envelope, error) {
	return newEnvelope(TypePaymentReconcile, p, "")
}

// ParsePaymentReconcilePayload 解析对账任务载荷。
func ParsePaymentReconcilePayload(payload []byte) (PaymentReconcilePayload, error) {
	var p PaymentReconcilePayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return PaymentReconcilePayload{}, fmt.Errorf("unmarshal payment reconcile payload: %w", err)
	}
	return p, nil
}

// NewEmailSendTask 创建邮件发送任务。
func NewEmailSendTask(p EmailSendPayload) (Envelope, error) {
	return newEnvelope(TypeEmailSend, p, "")
}

// ParseEmailSendPayload 解析邮件发送任务载荷。
func ParseEmailSendPayload(payload []byte) (EmailSendPayload, error) {
	var p EmailSendPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return EmailSendPayload{}, fmt.Errorf("unmarshal email payload: %w", err)
	}
	return p, nil
}

// NewNotifyFanoutTask 创建通知扇出任务。
func NewNotifyFanoutTask(p NotifyFanoutPayload) (Envelope, error) {
	return newEnvelope(TypeNotifyFanout, p, "")
}

// ParseNotifyFanoutPayload 解析通知扇出任务载荷。
func ParseNotifyFanoutPayload(payload []byte) (NotifyFanoutPayload, error) {
	var p NotifyFanoutPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return NotifyFanoutPayload{}, fmt.Errorf("unmarshal notify fanout payload: %w", err)
	}
	return p, nil
}
