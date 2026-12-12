// =============================================================================
// 文件：push_enqueuer.go
// 作用：把 core/queue 的 RabbitMQ Client 适配成 realtime.PushEnqueuer 端口。
//
// 【为什么放在 adapter 而不是 repository？】
//
//	这个适配器是「业务端口 → 基建客户端」的翻译器，它必须 import 业务侧类型
//	（realtime.PushInput），却又被业务侧依赖。放在 repository 包里会让
//	「仓储层」出现对 usecase 的反向 import，边界检查器无法区分「适配器」与
//	「仓储实现」，等于给后续所有人开了例外口子。
//
//	放到 app/internal/adapter/queue 后方向清晰：usecase 定义端口 → adapter 实现端口
//	→ core/queue 提供客户端。repository/queue 只留 outbox / fanout 这类纯基建适配。
//
// =============================================================================
package queue

import (
	"context"

	"app/internal/realtime"
	pkgqueue "core/queue"
)

// PushEnqueuer 将 realtime.PushInput 转换为队列载荷并入队。
type PushEnqueuer struct {
	client *pkgqueue.Client
}

// NewPushEnqueuer 创建适配器。client 为 nil 时返回 nil，调用方按「未启用队列」处理。
func NewPushEnqueuer(client *pkgqueue.Client) *PushEnqueuer {
	if client == nil {
		return nil
	}
	return &PushEnqueuer{client: client}
}

// EnqueueRealtimePush 实现 realtime.PushEnqueuer。
func (e *PushEnqueuer) EnqueueRealtimePush(ctx context.Context, input realtime.PushInput) (string, error) {
	return e.client.EnqueuePushNotify(ctx, toPayload(input))
}

// toPayload 业务输入 → 队列载荷。
//
// 两者字段同名同序，但目前是两个独立的类型：业务侧改名不该改协议。
func toPayload(input realtime.PushInput) pkgqueue.PushNotifyPayload {
	return pkgqueue.PushNotifyPayload{
		UserID: input.UserID,
		Topic:  input.Topic,
		Title:  input.Title,
		Body:   input.Body,
		Name:   input.Name,
		Extra:  input.Extra,
	}
}
