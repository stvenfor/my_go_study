// =============================================================================
// 文件：realtime_push_usecase.go
// 作用：Go → Flutter 推送（如 sys.notify 通知）
//
// 【为什么先写 Redis 再广播？】
//  1. 用户离线时 delivered=0，但 sync 仍能补拉
//  2. seq 持久化后，客户端可按序号去重
//
// 【异步模式】queue.enabled=true 时 HTTP 入队 RabbitMQ，Worker 投递并经 Pub/Sub 广播。
// =============================================================================
package realtime

import (
	"context"
	"fmt"
	"time"

	"common/config"
	"common/metrics"
	"github.com/google/uuid"
	"model/entity"
	"model/repository"
)

type PushInput struct {
	UserID string
	Topic  string
	Title  string
	Body   string
	Name   string
	Extra  map[string]any
}

// PushOutput 推送结果（同步或异步入队）。
type PushOutput struct {
	Envelope  entity.RealtimeEnvelope
	Delivered int
	Queued    bool
	TaskID    string
}

// PushEnqueuer 异步入队接口（RabbitMQ Client 实现）。
type PushEnqueuer interface {
	EnqueueRealtimePush(ctx context.Context, input PushInput) (taskID string, err error)
}

// OfflinePusher 离线通道（极光）；失败不阻断 WS 投递。
type OfflinePusher interface {
	NotifyUser(ctx context.Context, userID, title, body, deeplink string, extras map[string]any) error
}

type PushUsecase struct {
	events  repository.RealtimeEventRepository
	cfg     config.Config
	hub     Broadcaster
	queue   PushEnqueuer
	offline OfflinePusher
}

// Broadcaster 接口：Usecase 不依赖具体 Hub，方便单元测试 mock。
type Broadcaster interface {
	BroadcastToUser(userID, topic string, envelope entity.RealtimeEnvelope) int
}

func NewPushUsecase(
	events repository.RealtimeEventRepository,
	cfg config.Config,
	hub Broadcaster,
	queue PushEnqueuer,
) *PushUsecase {
	return &PushUsecase{events: events, cfg: cfg, hub: hub, queue: queue}
}

// SetOfflinePusher 注入极光等离线推送（可在构造后设置）。
func (u *PushUsecase) SetOfflinePusher(p OfflinePusher) {
	if u != nil {
		u.offline = p
	}
}

// PushToUser 推送通知：queue.enabled 时异步入队，否则同步投递。
func (u *PushUsecase) PushToUser(ctx context.Context, input PushInput) (PushOutput, error) {
	if input.UserID == "" {
		return PushOutput{}, fmt.Errorf("userId 不能为空")
	}

	if u.cfg.Queue.UseAsyncPush() && u.queue != nil {
		taskID, err := u.queue.EnqueueRealtimePush(ctx, input)
		if err != nil {
			return PushOutput{}, err
		}
		return PushOutput{
			Queued:    true,
			TaskID:    taskID,
			Delivered: -1,
		}, nil
	}

	envelope, delivered, err := u.DeliverPush(ctx, input)
	if err != nil {
		return PushOutput{}, err
	}
	return PushOutput{
		Envelope:  envelope,
		Delivered: delivered,
	}, nil
}

// DeliverPush 同步投递：写 Redis 事件日志并广播（Worker 或同步模式调用）。
func (u *PushUsecase) DeliverPush(ctx context.Context, input PushInput) (entity.RealtimeEnvelope, int, error) {
	if input.UserID == "" {
		return entity.RealtimeEnvelope{}, 0, fmt.Errorf("userId 不能为空")
	}
	if u.hub == nil {
		return entity.RealtimeEnvelope{}, 0, fmt.Errorf("broadcaster 未配置")
	}

	topic := input.Topic
	if topic == "" {
		topic = entity.TopicSysNotify
	}
	name := input.Name
	if name == "" {
		name = entity.EventSysNotifyShow
	}

	seq, err := u.events.NextSeq(ctx, input.UserID)
	if err != nil {
		return entity.RealtimeEnvelope{}, 0, err
	}

	notifyID := uuid.NewString()
	payload := map[string]any{
		"name":     name,
		"notifyId": notifyID,
		"title":    input.Title,
		"body":     input.Body,
	}
	for k, v := range input.Extra {
		payload[k] = v
	}

	envelope := entity.RealtimeEnvelope{
		ID:      fmt.Sprintf("evt_%d", time.Now().UnixMilli()),
		Type:    "event",
		Topic:   topic,
		TS:      time.Now().UnixMilli(),
		Seq:     seq,
		Payload: payload,
	}

	if err := u.events.Append(ctx, input.UserID, envelope, u.cfg.Realtime.EventRetention); err != nil {
		return entity.RealtimeEnvelope{}, 0, err
	}

	delivered := u.hub.BroadcastToUser(input.UserID, topic, envelope)

	if u.offline != nil {
		deeplink := ""
		extras := map[string]any{}
		for k, v := range input.Extra {
			extras[k] = v
			if k == "deeplink" {
				if s, ok := v.(string); ok {
					deeplink = s
				}
			}
		}
		// 离线通道失败不阻断 WS 投递（保持原 best-effort 降级），但必须留痕 + 指标，
		// 否则「用户收不到且无人知」。usecase 层无 zap logger，走 DegradedPathsTotal。
		if err := u.offline.NotifyUser(ctx, input.UserID, input.Title, input.Body, deeplink, extras); err != nil {
			metrics.DegradedPathsTotal.WithLabelValues("offline_push_failed").Inc()
		}
	}

	return envelope, delivered, nil
}
