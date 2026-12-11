// =============================================================================
// 文件：handler.go
// 作用：RabbitMQ Worker 侧的任务分发器（Push / SMS / JPush / 定时广播 / 支付查单与对账）。
//
// 【为什么放在 delivery 层而不是 pkg/queue？】
//
//	它持有 RealtimePushUsecase / HourlyNotifyUsecase / JPushUsecase / SessionRepository，
//	是业务逻辑而非基建。原先放在 pkg/queue 导致 pkg → internal/usecase 反向依赖，
//	模块化时成环。基建部分（连接、信封、消费循环）仍在 pkg/queue。
//
// =============================================================================
package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"app/internal/payment"
	"app/internal/usecase"
	"common/config"
	"common/metrics"
	pkgqueue "core/queue"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
	"model/repository"
)

const (
	schedulerDedupKeyFmt = "scheduler:dedup:%s"
	// mqDedupKeyFmt 消费幂等键：同一任务重复投递（at-least-once、重投、relay 重发）
	// 只执行一次。TTL 由 queue.dedup_ttl_hours 控制（默认 24h）。
	mqDedupKeyFmt = "mq:dedup:%s:%s"
)

// DedupStore 消费幂等键存储。
//
// 抽成接口只为一件事：去重是「至少一次 → 至多一次」的关键逻辑，必须有单测
// 覆盖（重复跳过、失败回滚、Redis 故障 fail-open）。默认实现包 redis.Client。
type DedupStore interface {
	// Claim 抢占键：true=首次执行，false=重复投递。
	Claim(ctx context.Context, key string, ttl time.Duration) (bool, error)
	// Release 回滚键：任务失败后让重投能真正重跑。
	Release(ctx context.Context, key string) error
}

// redisDedupStore SetNX / Del 实现。
type redisDedupStore struct{ client *redis.Client }

func (s redisDedupStore) Claim(ctx context.Context, key string, ttl time.Duration) (bool, error) {
	return s.client.SetNX(ctx, key, 1, ttl).Result()
}

func (s redisDedupStore) Release(ctx context.Context, key string) error {
	return s.client.Del(ctx, key).Err()
}

// EmailSender 邮件发送端口（worker 侧最小依赖）。
//
// 不直接用 usecase.EmailSender：认证域的同步发信实现与本包无关，
// 这里只要「能发这两种邮件」；usecase 的 SMTP 实现天然满足。
type EmailSender interface {
	SendVerifyEmail(ctx context.Context, to, token string) error
	SendPasswordResetEmail(ctx context.Context, to, token string) error
}

// Handler 按任务类型分发业务逻辑。
type Handler struct {
	deliver  *usecase.RealtimePushUsecase
	sessions repository.SessionRepository
	enqueue  *pkgqueue.Client
	hourly   *usecase.HourlyNotifyUsecase
	jpushUC  *usecase.JPushUsecase
	pay      *payment.Service
	email    EmailSender
	cfg      config.Config
	redis    *redis.Client
	dedup    DedupStore
	dedupTTL time.Duration
	log      *zap.Logger
}

// NewHandler 创建任务处理器。
func NewHandler(
	deliver *usecase.RealtimePushUsecase,
	sessions repository.SessionRepository,
	enqueue *pkgqueue.Client,
	cfg config.Config,
	redisClient *redis.Client,
	log *zap.Logger,
) *Handler {
	h := &Handler{
		deliver:  deliver,
		sessions: sessions,
		enqueue:  enqueue,
		hourly:   usecase.NewHourlyNotifyUsecase(cfg),
		cfg:      cfg,
		redis:    redisClient,
		dedupTTL: cfg.Queue.DedupTTL(),
		log:      log,
	}
	if redisClient != nil {
		h.dedup = redisDedupStore{client: redisClient}
	}
	return h
}

// WithJPush 注入极光设备登记 usecase（可选）。
func (h *Handler) WithJPush(uc *usecase.JPushUsecase) *Handler {
	if h != nil {
		h.jpushUC = uc
	}
	return h
}

// WithPayment 注入支付服务（查单 / 对账任务需要）。
func (h *Handler) WithPayment(svc *payment.Service) *Handler {
	if h != nil {
		h.pay = svc
	}
	return h
}

// WithEmailSender 注入邮件发送实现（email:send 任务需要）。
func (h *Handler) WithEmailSender(s EmailSender) *Handler {
	if h != nil {
		h.email = s
	}
	return h
}

// Dispatch 按 envelope.type 分发。实现 pkg/queue.Dispatcher。
//
// 先做消费幂等（SETNX mq:dedup:{type}:{task_id}）：队列是 at-least-once，
// 重投/relay 重发/手动重放都可能让同一 task_id 到达多次。失败时把键删掉，
// 否则「第一次失败 → 重投」会被自己的去重键挡成永久丢失。
func (h *Handler) Dispatch(ctx context.Context, body []byte) error {
	var env pkgqueue.Envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return fmt.Errorf("unmarshal envelope: %w", err)
	}
	dedupKey, claimed, duplicate := h.claimDedup(ctx, env)
	if duplicate {
		// 重复投递：ACK 掉，不重复执行业务。
		return nil
	}
	err := h.dispatch(ctx, env)
	if err != nil && claimed {
		h.releaseDedup(ctx, dedupKey, env, err)
	}
	return err
}

// claimDedup 抢占幂等键。
//
// 返回 claimed=true 表示本次抢到了键（失败时要释放）；duplicate=true 表示
// 该 task_id 已在 TTL 内执行过，调用方应直接 ACK。
//
// 存储不可用时 fail-open：去重是「少重复」的优化，不能因为 Redis 抖动
// 把整条任务链卡进重试/死信。留痕 + 指标让告警侧可见。
func (h *Handler) claimDedup(ctx context.Context, env pkgqueue.Envelope) (key string, claimed, duplicate bool) {
	if h.dedup == nil || strings.TrimSpace(env.TaskID) == "" {
		return "", false, false
	}
	key = fmt.Sprintf(mqDedupKeyFmt, env.Type, env.TaskID)
	ok, err := h.dedup.Claim(ctx, key, h.dedupTTL)
	if err != nil {
		metrics.DegradedPathsTotal.WithLabelValues("mq_dedup_unavailable").Inc()
		h.log.Warn("消费去重不可用，按未去重继续",
			zap.String("type", env.Type),
			zap.String("task_id", env.TaskID),
			zap.Error(err),
		)
		return "", false, false
	}
	if ok {
		return key, true, false
	}
	metrics.MQConsumeTotal.WithLabelValues(env.Type, "duplicate").Inc()
	h.log.Info("重复任务已跳过（幂等键命中）",
		zap.String("type", env.Type),
		zap.String("task_id", env.TaskID),
	)
	return "", false, true
}

// releaseDedup 任务失败时回滚幂等键，让重投能真正重跑。
func (h *Handler) releaseDedup(ctx context.Context, key string, env pkgqueue.Envelope, cause error) {
	if key == "" || h.dedup == nil {
		return
	}
	if err := h.dedup.Release(ctx, key); err != nil {
		metrics.DegradedPathsTotal.WithLabelValues("mq_dedup_del_failed").Inc()
		h.log.Error("释放消费幂等键失败（重投会被去重挡掉）",
			zap.String("key", key),
			zap.String("type", env.Type),
			zap.Error(err),
			zap.NamedError("task_error", cause),
		)
	}
}

// dispatch 真正的按类型分发。
func (h *Handler) dispatch(ctx context.Context, env pkgqueue.Envelope) error {
	switch env.Type {
	case pkgqueue.TypeRealtimePushNotify:
		return h.handlePushNotify(ctx, env.Payload)
	case pkgqueue.TypeScheduledBroadcastNotify:
		return h.handleBroadcastNotify(ctx, env.Payload)
	case pkgqueue.TypeSendSMS:
		return h.handleSendSMS(ctx, env.Payload)
	case pkgqueue.TypeJPushRegister:
		return h.handleJPushRegister(ctx, env.Payload)
	case pkgqueue.TypePaymentQueryPending:
		return h.handlePaymentQuery(ctx, env.Payload)
	case pkgqueue.TypePaymentReconcile:
		return h.handlePaymentReconcile(ctx, env.Payload)
	case pkgqueue.TypeEmailSend:
		return h.handleEmailSend(ctx, env.Payload)
	case pkgqueue.TypeNotifyFanout:
		return h.handleNotifyFanout(ctx, env)
	default:
		return fmt.Errorf("unknown task type: %s", env.Type)
	}
}

// handlePaymentQuery 主动查单：回调丢失兜底。
// pay==nil 是装配错误，不能 ACK 掉（那样「渠道收了钱、本地永远 pending」就静默了），
// 交给重试→死信，告警可见。
func (h *Handler) handlePaymentQuery(ctx context.Context, payload []byte) error {
	if _, err := pkgqueue.ParsePaymentQueryPendingPayload(payload); err != nil {
		return err
	}
	if h.pay == nil {
		return fmt.Errorf("payment service not wired, cannot run query job")
	}
	scanned, err := h.pay.QueryStalePending(ctx,
		time.Duration(h.cfg.Scheduler.Payment.PendingStaleMinutesOrDefault())*time.Minute,
		h.cfg.Scheduler.Payment.QueryBatchOrDefault(),
	)
	if err != nil {
		return fmt.Errorf("query stale pending: %w", err)
	}
	h.log.Info("payment query job done", zap.Int("scanned", scanned))
	return nil
}

// handlePaymentReconcile T+1 对账：差异写 wys_payment_reconcile_diff 并打指标。
func (h *Handler) handlePaymentReconcile(ctx context.Context, payload []byte) error {
	p, err := pkgqueue.ParsePaymentReconcilePayload(payload)
	if err != nil {
		return err
	}
	if h.pay == nil {
		return fmt.Errorf("payment service not wired, cannot run reconcile job")
	}
	loc := h.cfg.Scheduler.Location()
	day := time.Now().In(loc).AddDate(0, 0, -1)
	if p.Date != "" {
		if parsed, parseErr := time.ParseInLocation("2006-01-02", p.Date, loc); parseErr == nil {
			day = parsed
		}
	}
	diffs, err := h.pay.Reconcile(ctx, day)
	if err != nil {
		return fmt.Errorf("reconcile %s: %w", day.Format("2006-01-02"), err)
	}
	h.log.Info("payment reconcile job done",
		zap.String("recon_date", day.Format("2006-01-02")),
		zap.Int("diffs", diffs),
	)
	return nil
}

func (h *Handler) handlePushNotify(ctx context.Context, payload []byte) error {
	p, err := pkgqueue.ParsePushNotifyPayload(payload)
	if err != nil {
		return err
	}
	_, _, err = h.deliver.DeliverPush(ctx, usecase.RealtimePushInput{
		UserID: p.UserID,
		Topic:  p.Topic,
		Title:  p.Title,
		Body:   p.Body,
		Name:   p.Name,
		Extra:  p.Extra,
	})
	if err != nil {
		return fmt.Errorf("deliver push: %w", err)
	}
	return nil
}

func (h *Handler) handleBroadcastNotify(ctx context.Context, payload []byte) error {
	p, err := pkgqueue.ParseBroadcastNotifyPayload(payload)
	if err != nil {
		return err
	}

	slot := time.Now().In(h.cfg.Scheduler.Location()).Truncate(time.Hour)
	if p.ScheduleSlot != "" {
		if parsed, parseErr := time.Parse(time.RFC3339, p.ScheduleSlot); parseErr == nil {
			slot = parsed.In(h.cfg.Scheduler.Location()).Truncate(time.Hour)
		}
	}

	userIDs, err := h.sessions.ListActiveUserIDs(ctx)
	if err != nil {
		return fmt.Errorf("list active sessions: %w", err)
	}

	enqueued := 0
	skipped := 0
	for _, userID := range userIDs {
		if h.cfg.Auth.IsSessionExempt(userID, "") {
			skipped++
			continue
		}
		taskID := h.hourly.DedupTaskID(userID, slot)
		dedupKey := fmt.Sprintf(schedulerDedupKeyFmt, taskID)
		ok, err := h.redis.SetNX(ctx, dedupKey, 1, 2*time.Hour).Result()
		if err != nil {
			return fmt.Errorf("dedup check: %w", err)
		}
		if !ok {
			skipped++
			continue
		}

		input := h.hourly.BuildPushInput(userID, slot)
		if _, err := h.enqueue.EnqueuePushNotifyWithTaskID(ctx, pkgqueue.PushNotifyPayload{
			UserID: input.UserID,
			Topic:  input.Topic,
			Title:  input.Title,
			Body:   input.Body,
			Name:   input.Name,
			Extra:  input.Extra,
		}, taskID); err != nil {
			return h.cleanupDedupAfterEnqueueError(ctx, dedupKey, userID, err)
		}
		enqueued++
	}

	h.log.Info("hourly broadcast enqueued",
		zap.String("schedule_slot", slot.Format(time.RFC3339)),
		zap.Int("total_sessions", len(userIDs)),
		zap.Int("enqueued", enqueued),
		zap.Int("skipped", skipped),
	)
	return nil
}

// cleanupDedupAfterEnqueueError 入队失败后回滚刚抢占的去重键，否则该用户该时段
// 会被永久跳过推送（丢数）。删键失败必须参与返回 error：宁可整任务重投走既有
// 重试/死信，也不要静默留下一个坏键；同时留痕 + 指标，便于告警侧发现。
func (h *Handler) cleanupDedupAfterEnqueueError(ctx context.Context, dedupKey, userID string, enqueueErr error) error {
	if _, delErr := h.redis.Del(ctx, dedupKey).Result(); delErr != nil {
		metrics.DegradedPathsTotal.WithLabelValues("push_dedup_del_failed").Inc()
		h.log.Error("cleanup dedup key failed after enqueue failure",
			zap.String("dedup_key", dedupKey),
			zap.String("user_id", userID),
			zap.Error(delErr),
		)
		return fmt.Errorf("enqueue push for %s: %w; cleanup dedup key: %w", userID, enqueueErr, delErr)
	}
	return fmt.Errorf("enqueue push for %s: %w", userID, enqueueErr)
}

func (h *Handler) handleSendSMS(ctx context.Context, payload []byte) error {
	var p pkgqueue.SendSMSPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return fmt.Errorf("unmarshal sms payload: %w", err)
	}
	// 供应商未接入：返回 error 会触发无限重投，故 ACK 丢弃，但必须 Warn 可见。
	// 登记见 docs/placeholder-inventory.md。
	h.log.Warn("sms task NOT IMPLEMENTED: provider not integrated, task acked and dropped",
		zap.String("phone", p.Phone),
		zap.String("status", "placeholder"),
	)
	return nil
}

func (h *Handler) handleJPushRegister(ctx context.Context, payload []byte) error {
	var p pkgqueue.JPushRegisterPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return fmt.Errorf("unmarshal jpush payload: %w", err)
	}
	if h.jpushUC == nil {
		h.log.Info("jpush register skipped — usecase nil",
			zap.String("userId", p.UserID),
			zap.String("deviceId", p.DeviceID),
		)
		return nil
	}
	_, err := h.jpushUC.RegisterDevice(ctx, usecase.RegisterDeviceInput{
		UserID:         p.UserID,
		DeviceID:       p.DeviceID,
		Platform:       p.Platform,
		RegistrationID: p.RegisterID,
	})
	if err != nil {
		return fmt.Errorf("jpush register: %w", err)
	}
	h.log.Info("jpush device registered",
		zap.String("userId", p.UserID),
		zap.String("deviceId", p.DeviceID),
		zap.String("platform", p.Platform),
	)
	return nil
}

// handleEmailSend 异步发送认证邮件（验证邮箱 / 重置密码）。
//
// 与 SMS 占位不同：邮件必须真的发出去（token 只在邮件里），所以 sender 缺失
// 返回 error 交重试/死信，不 ACK 丢弃。
func (h *Handler) handleEmailSend(ctx context.Context, payload []byte) error {
	p, err := pkgqueue.ParseEmailSendPayload(payload)
	if err != nil {
		return err
	}
	if h.email == nil {
		return fmt.Errorf("email sender not wired, cannot send %s", p.Kind)
	}
	switch p.Kind {
	case pkgqueue.EmailKindVerify:
		if err := h.email.SendVerifyEmail(ctx, p.To, p.Token); err != nil {
			return fmt.Errorf("send verify email: %w", err)
		}
	case pkgqueue.EmailKindPasswordReset:
		if err := h.email.SendPasswordResetEmail(ctx, p.To, p.Token); err != nil {
			return fmt.Errorf("send password reset email: %w", err)
		}
	default:
		return fmt.Errorf("unknown email kind: %s", p.Kind)
	}
	h.log.Info("email task sent", zap.String("kind", p.Kind), zap.String("to", p.To))
	return nil
}

// handleNotifyFanout 把一条通知展开成单用户推送任务。
//
// 子任务 ID = 父 task_id + 用户：父任务重投/重放时不会给同一用户重复入队，
// 配合消费侧 SETNX 去重，整条链路是「至少一次投递、至多一次入队」。
func (h *Handler) handleNotifyFanout(ctx context.Context, env pkgqueue.Envelope) error {
	p, err := pkgqueue.ParseNotifyFanoutPayload(env.Payload)
	if err != nil {
		return err
	}
	if h.enqueue == nil {
		return fmt.Errorf("queue client not wired, cannot fanout notify")
	}
	queued, skipped := 0, 0
	for _, uid := range p.UserIDs {
		uid = strings.TrimSpace(uid)
		if uid == "" {
			skipped++
			continue
		}
		taskID := fmt.Sprintf("%s:%s", env.TaskID, uid)
		if _, err := h.enqueue.EnqueuePushNotifyWithTaskID(ctx, pkgqueue.PushNotifyPayload{
			UserID: uid,
			Topic:  p.Topic,
			Title:  p.Title,
			Body:   p.Body,
			Name:   p.Name,
			Extra:  p.Extra,
		}, taskID); err != nil {
			return fmt.Errorf("fanout push to %s: %w", uid, err)
		}
		queued++
	}
	h.log.Info("notify fanout enqueued",
		zap.String("task_id", env.TaskID),
		zap.Int("users", len(p.UserIDs)),
		zap.Int("queued", queued),
		zap.Int("skipped", skipped),
	)
	return nil
}

// NewDeliveryPushUsecase 创建 Worker 侧推送投递 Usecase（经 Pub/Sub 广播）。
func NewDeliveryPushUsecase(
	events repository.RealtimeEventRepository,
	cfg config.Config,
	publisher *pkgqueue.FanoutPublisher,
) *usecase.RealtimePushUsecase {
	return usecase.NewRealtimePushUsecase(events, cfg, publisher, nil)
}
