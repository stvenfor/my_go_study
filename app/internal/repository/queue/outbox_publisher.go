// outbox_publisher.go 事务 outbox → RabbitMQ 的投递适配器。
//
// outbox 包只声明 Publisher 端口，不 import core/queue：基建细节（信封、路由、
// confirm）留在本包，业务侧（payment / community）只依赖 outbox 的行结构。
package queue

import (
	"context"

	"app/internal/outbox"
	pkgqueue "core/queue"
	"model/entity"
)

// OutboxPublisher 把 outbox 事件投递到任务队列。
type OutboxPublisher struct {
	client *pkgqueue.Client
}

// NewOutboxPublisher 创建适配器；client 为 nil 时返回 nil，调用方按「未启用队列」处理。
func NewOutboxPublisher(client *pkgqueue.Client) *OutboxPublisher {
	if client == nil {
		return nil
	}
	return &OutboxPublisher{client: client}
}

// Publish 实现 outbox.Publisher。
//
// TaskID 用 outbox 主键派生（ClaimedEvent.TaskID），保证 relay 重发时消费侧能去重。
func (p *OutboxPublisher) Publish(ctx context.Context, ev outbox.ClaimedEvent) error {
	_, err := p.client.Enqueue(ctx, pkgqueue.Envelope{
		Type:    ev.Type,
		TaskID:  ev.TaskID(),
		Payload: ev.Payload,
	})
	return err
}

// FanoutNotifier 把「一条通知扇出给多个用户」投递到 notify:fanout 队列。
type FanoutNotifier struct {
	client *pkgqueue.Client
}

// NewFanoutNotifier 创建适配器；client 为 nil 时返回 nil（队列未启用 = 不通知）。
func NewFanoutNotifier(client *pkgqueue.Client) *FanoutNotifier {
	if client == nil {
		return nil
	}
	return &FanoutNotifier{client: client}
}

// NotifyFanout 实现社区域的 FanoutNotifier。
func (n *FanoutNotifier) NotifyFanout(ctx context.Context, userIDs []string, title, body string, extra map[string]any) error {
	_, err := n.client.EnqueueNotifyFanout(ctx, pkgqueue.NotifyFanoutPayload{
		UserIDs: userIDs,
		Topic:   entity.TopicSysNotify,
		Title:   title,
		Body:    body,
		Name:    entity.EventSysNotifyShow,
		Extra:   extra,
	})
	return err
}

// EmailEnqueuer 把认证邮件投递到 email:send 队列（usecase.AsyncEmailSender 的依赖）。
type EmailEnqueuer struct {
	client *pkgqueue.Client
}

// NewEmailEnqueuer 创建适配器；client 为 nil 时返回 nil（队列未启用 = 同步发信）。
func NewEmailEnqueuer(client *pkgqueue.Client) *EmailEnqueuer {
	if client == nil {
		return nil
	}
	return &EmailEnqueuer{client: client}
}

// EnqueueEmail 实现 usecase.EmailEnqueuer。
func (e *EmailEnqueuer) EnqueueEmail(ctx context.Context, kind, to, token string) (string, error) {
	return e.client.EnqueueEmailSend(ctx, pkgqueue.EmailSendPayload{Kind: kind, To: to, Token: token})
}
