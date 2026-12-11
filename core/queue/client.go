// client.go RabbitMQ 任务入队客户端。
package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"common/config"
	"common/metrics"
	amqp "github.com/rabbitmq/amqp091-go"
	"go.uber.org/zap"
)

// Client 封装 RabbitMQ 入队操作。
//
// 连接层交给 amqpConn：broker 重启/网络闪断后自动退避重连，并按配置重新声明
// 全部队列拓扑与 publisher confirm（升级前只能重启进程）。
type Client struct {
	cfg  config.Config
	log  *zap.Logger
	conn *amqpConn
	// topologies 默认队列 + 各路由队列的拓扑（每次重连都要重新声明）。
	topologies []taskTopology
	// publishMu 串行化「发布 → 读 confirm」，同时保护 confirms。
	publishMu sync.Mutex
	confirms  chan amqp.Confirmation
	// dlqWired 默认队列的死信拓扑是否声明成功（406 时为 false）。
	dlqWired atomic.Bool
	// delayMu 保护 delayDeclared：延迟队列按「队列名 + 连接」缓存，重连后重声明。
	delayMu       sync.Mutex
	delayDeclared map[string]*amqp.Connection
}

// NewClient 创建 RabbitMQ 客户端并声明队列（含死信拓扑）。
func NewClient(cfg config.Config, log *zap.Logger) (*Client, error) {
	if log == nil {
		log = zap.NewNop()
	}
	c := &Client{
		cfg:           cfg,
		log:           log,
		topologies:    topologiesFromConfig(cfg),
		delayDeclared: make(map[string]*amqp.Connection),
	}
	conn, err := newAmqpConn(cfg.Queue.RabbitMQURL(), log, c.setupChannel)
	if err != nil {
		return nil, err
	}
	c.conn = conn
	return c, nil
}

// topologiesFromConfig 默认队列 + 各路由队列（按队列名去重）。
func topologiesFromConfig(cfg config.Config) []taskTopology {
	out := []taskTopology{newTaskTopology(cfg)}
	seen := map[string]bool{out[0].queue: true}
	for _, r := range cfg.Queue.Routes() {
		if seen[r.Name] {
			continue
		}
		seen[r.Name] = true
		out = append(out, newRouteTopology(r))
	}
	return out
}

// setupChannel 每次（重）连成功后执行：开 confirm、重新声明全部拓扑。
func (c *Client) setupChannel(conn *amqp.Connection, ch *amqp.Channel) error {
	if c.cfg.Queue.UsePublisherConfirm() {
		if err := ch.Confirm(false); err != nil {
			return fmt.Errorf("rabbitmq confirm mode: %w", err)
		}
		conf := ch.NotifyPublish(make(chan amqp.Confirmation, 1))
		c.publishMu.Lock()
		c.confirms = conf
		c.publishMu.Unlock()
	}
	defaultQueue := c.cfg.Queue.DefaultRoute().Name
	for _, topo := range c.topologies {
		wired, err := ensureTopology(conn, topo, c.log)
		if err != nil {
			return fmt.Errorf("declare task topology %s: %w", topo.queue, err)
		}
		if topo.queue == defaultQueue {
			c.dlqWired.Store(wired)
		}
	}
	return nil
}

// Queue 返回默认任务队列名。
func (c *Client) Queue() string { return c.cfg.Queue.DefaultRoute().Name }

// QueueNames 返回本次装配要声明/采集深度的全部队列名。
func (c *Client) QueueNames() []string { return c.cfg.Queue.QueueNames() }

// DLQ 返回默认死信队列名。
func (c *Client) DLQ() string { return c.cfg.Queue.DefaultRoute().DLQ }

// DLQWired 死信拓扑是否声明成功（false = 406 降级沿用旧队列）。
func (c *Client) DLQWired() bool { return c.dlqWired.Load() }

// DLQDepth 返回默认死信队列当前消息数。
func (c *Client) DLQDepth() (int, error) { return c.Depth(c.DLQ()) }

// Depth 返回任意队列当前消息数。
//
// 走独立 channel，避免与发布争用同一 channel；QueueInspect 失败会关闭所在
// channel，这里用完即关，故每次新建。
func (c *Client) Depth(queue string) (int, error) {
	if c == nil {
		return 0, errors.New("queue client is nil")
	}
	conn := c.conn.connection()
	if conn == nil {
		return 0, errors.New("rabbitmq connection not ready")
	}
	ch, err := conn.Channel()
	if err != nil {
		return 0, fmt.Errorf("rabbitmq channel: %w", err)
	}
	defer func() { _ = ch.Close() }()
	q, err := ch.QueueInspect(queue)
	if err != nil {
		return 0, fmt.Errorf("inspect queue %s: %w", queue, err)
	}
	return q.Messages, nil
}

// Close 关闭 RabbitMQ 连接（并停止自动重连）。
func (c *Client) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

func (c *Client) publish(ctx context.Context, env Envelope) (string, error) {
	body, err := json.Marshal(env)
	if err != nil {
		return "", fmt.Errorf("marshal envelope: %w", err)
	}
	queueName := c.cfg.Queue.RouteForType(env.Type).Name
	return c.publishEnvelope(ctx, env.Type, queueName, env.TaskID, body, "ok")
}

// publishEnvelope 发布主体：连接级失败自动重建连接并重试一次。
//
// 只对「channel 已关闭」的失败重试——publisher nack 是 broker 明确拒收，
// 立刻重发只会再被拒一次；把错误交给调用方比原地重试更有意义。
func (c *Client) publishEnvelope(ctx context.Context, taskType, queueName, msgID string, body []byte, okLabel string) (string, error) {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		ch, err := c.conn.waitChannel(ctx)
		if err != nil {
			metrics.MQPublishTotal.WithLabelValues(taskType, "error").Inc()
			return "", fmt.Errorf("wait rabbitmq channel: %w", err)
		}
		lastErr = c.publishBody(ctx, ch, queueName, msgID, body)
		if lastErr == nil {
			metrics.MQPublishTotal.WithLabelValues(taskType, okLabel).Inc()
			return msgID, nil
		}
		if ctx.Err() != nil || !ch.IsClosed() {
			break
		}
		// 连接已断：让守护 goroutine 退避重建，下一轮等新 channel 再试一次。
		c.conn.invalidate()
	}
	metrics.MQPublishTotal.WithLabelValues(taskType, "error").Inc()
	return "", lastErr
}

// publishBody 单次发布：发布与读 confirm 在同一把锁内，读到的必是自己那条。
func (c *Client) publishBody(ctx context.Context, ch *amqp.Channel, queueName, msgID string, body []byte) error {
	c.publishMu.Lock()
	defer c.publishMu.Unlock()

	if err := ch.PublishWithContext(ctx, "", queueName, false, false, amqp.Publishing{
		ContentType:  "application/json",
		DeliveryMode: amqp.Persistent,
		MessageId:    msgID,
		Body:         body,
	}); err != nil {
		return err
	}
	// broker 未落盘（连接断开 / 内存告警拒收）时 PublishWithContext 仍可能返回 nil，
	// 必须靠 confirm 才能判定失败；失败一律上抛，调用方不得当成功。
	if c.confirms == nil {
		return nil
	}
	select {
	case conf, ok := <-c.confirms:
		if !ok {
			return errors.New("publisher confirm channel closed")
		}
		if !conf.Ack {
			return errors.New("publisher nack: broker 未接收消息")
		}
	case <-ctx.Done():
		return fmt.Errorf("wait publisher confirm: %w", ctx.Err())
	}
	return nil
}

// Enqueue 入队任意已构造好的信封。
// 定时任务（payment 查单/对账）用它，避免每加一种任务就抄一份 6 行样板。
func (c *Client) Enqueue(ctx context.Context, env Envelope) (string, error) {
	id, err := c.publish(ctx, env)
	if err != nil {
		return "", fmt.Errorf("enqueue %s: %w", env.Type, err)
	}
	return id, nil
}

// EnqueueDelayed 投递一条延迟消息：先落 <queue>.delay.<档位>s（TTL=档位），
// 到期由 broker 死信回业务队列，语义与直接入队一致（同样等 publisher confirm）。
func (c *Client) EnqueueDelayed(ctx context.Context, env Envelope, delay time.Duration) (string, error) {
	queueName := c.cfg.Queue.RouteForType(env.Type).Name
	name, ttl, err := delayQueueName(queueName, delay)
	if err != nil {
		return "", err
	}
	if err := c.ensureDelayQueue(queueName, name, ttl); err != nil {
		return "", err
	}
	body, err := json.Marshal(env)
	if err != nil {
		return "", fmt.Errorf("marshal envelope: %w", err)
	}
	return c.publishEnvelope(ctx, env.Type, name, env.TaskID, body, "delayed")
}

// ensureDelayQueue 声明延迟队列；同一连接内只声明一次（重连后自动重声明）。
func (c *Client) ensureDelayQueue(baseQueue, name string, ttl time.Duration) error {
	conn := c.conn.connection()
	if conn == nil {
		return errors.New("rabbitmq connection not ready")
	}
	c.delayMu.Lock()
	defer c.delayMu.Unlock()
	if c.delayDeclared[name] == conn {
		return nil
	}
	if err := declareDelayQueue(conn, baseQueue, name, ttl, c.log); err != nil {
		return err
	}
	c.delayDeclared[name] = conn
	return nil
}

// EnqueuePushNotify 将 Realtime 推送任务入队。
//
// 入参用 queue 自己的 PushNotifyPayload，而非 usecase.RealtimePushInput：
// 本包是基建层，不能反向依赖业务层。业务侧的类型转换见
// internal/repository/queue/push_enqueuer.go。
func (c *Client) EnqueuePushNotify(ctx context.Context, p PushNotifyPayload) (string, error) {
	env, err := NewPushNotifyTask(p)
	if err != nil {
		return "", err
	}
	id, err := c.publish(ctx, env)
	if err != nil {
		return "", fmt.Errorf("enqueue push notify: %w", err)
	}
	return id, nil
}

// EnqueuePushNotifyWithTaskID 将推送任务入队并指定幂等 Task ID。
func (c *Client) EnqueuePushNotifyWithTaskID(ctx context.Context, p PushNotifyPayload, taskID string) (string, error) {
	env, err := newEnvelope(TypeRealtimePushNotify, p, taskID)
	if err != nil {
		return "", err
	}
	id, err := c.publish(ctx, env)
	if err != nil {
		return "", fmt.Errorf("enqueue push notify: %w", err)
	}
	return id, nil
}

// EnqueueBroadcastNotify 入队定时广播任务。
func (c *Client) EnqueueBroadcastNotify(ctx context.Context, p BroadcastNotifyPayload) (string, error) {
	env, err := NewBroadcastNotifyTask(p)
	if err != nil {
		return "", err
	}
	id, err := c.publish(ctx, env)
	if err != nil {
		return "", fmt.Errorf("enqueue broadcast notify: %w", err)
	}
	return id, nil
}

// EnqueueSendSMS 将短信发送任务入队（生产 OTP 预留）。
func (c *Client) EnqueueSendSMS(ctx context.Context, phone, message string) (string, error) {
	env, err := NewSendSMSTask(SendSMSPayload{Phone: phone, Message: message})
	if err != nil {
		return "", err
	}
	id, err := c.publish(ctx, env)
	if err != nil {
		return "", fmt.Errorf("enqueue send sms: %w", err)
	}
	return id, nil
}

// EnqueueJPushRegister 将极光推送注册任务入队（预留）。
func (c *Client) EnqueueJPushRegister(ctx context.Context, p JPushRegisterPayload) (string, error) {
	env, err := NewJPushRegisterTask(p)
	if err != nil {
		return "", err
	}
	id, err := c.publish(ctx, env)
	if err != nil {
		return "", fmt.Errorf("enqueue jpush register: %w", err)
	}
	return id, nil
}

// EnqueueEmailSend 将邮件发送任务入队（认证邮件异步化）。
func (c *Client) EnqueueEmailSend(ctx context.Context, p EmailSendPayload) (string, error) {
	env, err := NewEmailSendTask(p)
	if err != nil {
		return "", err
	}
	id, err := c.publish(ctx, env)
	if err != nil {
		return "", fmt.Errorf("enqueue email send: %w", err)
	}
	return id, nil
}

// EnqueueNotifyFanout 将「一条通知扇出给多个用户」入队（社区互动通知）。
func (c *Client) EnqueueNotifyFanout(ctx context.Context, p NotifyFanoutPayload) (string, error) {
	env, err := NewNotifyFanoutTask(p)
	if err != nil {
		return "", err
	}
	id, err := c.publish(ctx, env)
	if err != nil {
		return "", fmt.Errorf("enqueue notify fanout: %w", err)
	}
	return id, nil
}
