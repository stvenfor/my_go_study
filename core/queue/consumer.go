// consumer.go RabbitMQ 任务消费循环。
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

// Dispatcher 消费侧分发契约。
//
// 用接口而非具体的 *Handler：业务分发器已迁出本包
// （见 internal/delivery/worker），基建层不应知道它长什么样。
type Dispatcher interface {
	Dispatch(ctx context.Context, body []byte) error
}

// Consumer RabbitMQ 消费者。
type Consumer struct {
	conn       *amqpConn
	queue      string
	dlq        string
	prefetch   int
	maxRetries int
	timeout    time.Duration
	retryDelay time.Duration
	// dlqWired 死信拓扑是否声明成功；重连会在守护 goroutine 里改写，用原子量。
	dlqWired atomic.Bool
	log      *zap.Logger
	inflight sync.WaitGroup
	// publish 注入 amqp.Channel.PublishWithContext；单测替换成 fake。
	publish func(ctx context.Context, exchange, routingKey string, mandatory, immediate bool, msg amqp.Publishing) error
}

// NewConsumer 创建消费默认队列的消费者（单队列模式）。
func NewConsumer(cfg config.Config, log *zap.Logger) (*Consumer, error) {
	return NewConsumerForRoute(cfg, cfg.Queue.DefaultRoute(), log)
}

// NewConsumerForRoute 创建消费指定路由队列的消费者。
//
// 每个队列独立连接、独立 prefetch / 重试上限 / DLQ：某个类型打满 prefetch
// 不会挤占其它类型（单队列模式下共用一份 prefetch 是已知瓶颈）。
func NewConsumerForRoute(cfg config.Config, route config.QueueRoute, log *zap.Logger) (*Consumer, error) {
	if log == nil {
		log = zap.NewNop()
	}
	topo := newRouteTopology(route)
	c := &Consumer{
		queue:      topo.queue,
		dlq:        topo.dlq,
		prefetch:   route.Prefetch,
		maxRetries: route.MaxRetries,
		timeout:    cfg.Queue.HandlerTimeout(),
		retryDelay: cfg.Queue.RetryDelay(),
		log:        log,
	}
	conn, err := newAmqpConn(cfg.Queue.RabbitMQURL(), log, func(conn *amqp.Connection, ch *amqp.Channel) error {
		wired, err := ensureTopology(conn, topo, log)
		if err != nil {
			return fmt.Errorf("declare task topology %s: %w", topo.queue, err)
		}
		c.dlqWired.Store(wired)
		if err := ch.Qos(route.Prefetch, 0, false); err != nil {
			return fmt.Errorf("rabbitmq qos: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	c.conn = conn
	c.publish = c.publishViaConn
	return c, nil
}

// Prefetch 返回 QoS prefetch（同时在途的消息上限）。
func (c *Consumer) Prefetch() int { return c.prefetch }

// Queue 返回队列名。
func (c *Consumer) Queue() string { return c.queue }

// DLQ 返回死信队列名。
func (c *Consumer) DLQ() string { return c.dlq }

// DLQWired 死信拓扑是否声明成功。
//
// false = 旧队列参数冲突（406）后降级沿用：重试上限仍生效，但消息不会真的进 DLQ。
func (c *Consumer) DLQWired() bool { return c.dlqWired.Load() }

// Wait 等待在途消息处理结束。
//
// 优雅退出顺序：cancel() → Run 返回（此后不会再 Add 新任务）→ Wait() → Close()。
func (c *Consumer) Wait() { c.inflight.Wait() }

// Close 关闭连接（并停止自动重连）。
func (c *Consumer) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

// publishViaConn 把消息发布到当前连接（重连后自动用新 channel）。
func (c *Consumer) publishViaConn(ctx context.Context, exchange, routingKey string, mandatory, immediate bool, msg amqp.Publishing) error {
	ch, err := c.conn.waitChannel(ctx)
	if err != nil {
		return err
	}
	return ch.PublishWithContext(ctx, exchange, routingKey, mandatory, immediate, msg)
}

// Run 消费消息直至 ctx 取消；连接断开时自动等重连后重新订阅。
//
// 每条消息独立 goroutine，并发上限 = prefetch。
func (c *Consumer) Run(ctx context.Context, h Dispatcher) error {
	for {
		ch, err := c.conn.waitChannel(ctx)
		if err != nil {
			return err
		}
		deliveries, err := ch.Consume(c.queue, "", false, false, false, false, nil)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// channel 可能已被服务端关闭：交给守护 goroutine 重建，稍后重新订阅。
			c.log.Error("RabbitMQ 订阅失败，等待重连后重试",
				zap.String("queue", c.queue), zap.Error(err))
			c.conn.invalidate()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
			continue
		}
		if err := c.consume(ctx, h, deliveries); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			c.log.Warn("RabbitMQ 投递通道关闭，等待重连后重新订阅",
				zap.String("queue", c.queue), zap.Error(err))
			c.conn.invalidate()
			continue
		}
		return ctx.Err()
	}
}

// consume 读投递通道直到关闭或 ctx 取消。
func (c *Consumer) consume(ctx context.Context, h Dispatcher, deliveries <-chan amqp.Delivery) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case d, ok := <-deliveries:
			if !ok {
				return fmt.Errorf("rabbitmq deliveries closed")
			}
			c.inflight.Add(1)
			// 在途消息数（对照 prefetch）：长期贴近 prefetch 说明消费跟不上入队。
			metrics.MQInflight.WithLabelValues(c.queue).Inc()
			go func() {
				defer metrics.MQInflight.WithLabelValues(c.queue).Dec()
				defer c.inflight.Done()
				c.handle(ctx, h, d)
			}()
		}
	}
}

// handle 处理单条消息：成功 Ack，失败按重试上限决定 requeue 还是进死信。
//
// 在途计数由 Run 在 spawn 处 Add/Done，这里不碰 WaitGroup，便于单测直接调用。
func (c *Consumer) handle(ctx context.Context, h Dispatcher, d amqp.Delivery) {
	taskType := taskTypeOf(d.Body)
	started := time.Now()

	// WithoutCancel：关机时不再往在途任务传取消，收尾交给 Wait()；
	// 单条卡死仍由 HandlerTimeout 兜住。
	taskCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), c.timeout)
	err := h.Dispatch(taskCtx, d.Body)
	cancel()
	metrics.MQConsumeDuration.WithLabelValues(taskType).Observe(time.Since(started).Seconds())

	if err == nil {
		metrics.MQConsumeTotal.WithLabelValues(taskType, "ok").Inc()
		if ackErr := d.Ack(false); ackErr != nil {
			c.log.Error("ack failed (broker will redeliver)", zap.Error(ackErr), zap.String("message_id", d.MessageId))
		}
		return
	}

	attempt, known := deliveryAttempt(d)
	// 计数不可得的重复投递一律按超限处理：
	// 「必然失败的消息不会无限循环」是硬门槛，宁可误投 DLQ。
	exhausted := (known && attempt >= c.maxRetries) || (!known && d.Redelivered)
	if exhausted {
		metrics.MQConsumeTotal.WithLabelValues(taskType, "dlq").Inc()
		if nackErr := d.Nack(false, false); nackErr != nil {
			c.log.Error("nack to DLQ failed", zap.Error(nackErr), zap.String("message_id", d.MessageId))
			return
		}
		c.log.Warn("task exhausted retries, moved to DLQ",
			zap.String("dlq", c.dlq),
			zap.Bool("dlq_wired", c.dlqWired.Load()),
			zap.Int("attempt", attempt),
			zap.Bool("attempt_known", known),
			zap.Error(err),
		)
		return
	}

	// 靠 Nack(requeue=true) 数不出次数（broker 不写计数头），
	// 所以重投由我们做：带 x-retry-count+1 重新发布，再 Ack 原消息。
	// 配了 queue.retry_delay_seconds 时投延迟队列（TTL+DLX）而不是立刻回到队头。
	if retryErr := c.retryLater(ctx, d, attempt+1); retryErr != nil {
		metrics.MQConsumeTotal.WithLabelValues(taskType, "retry_failed").Inc()
		c.log.Error("republish for retry failed, requeueing original",
			zap.Error(retryErr),
			zap.String("message_id", d.MessageId),
		)
		// 原消息不能 Ack（会连带丢内容），退回队列等下次再来。
		if nackErr := d.Nack(false, true); nackErr != nil {
			c.log.Error("nack(requeue) failed", zap.Error(nackErr), zap.String("message_id", d.MessageId))
		}
		return
	}
	metrics.MQConsumeTotal.WithLabelValues(taskType, "retry").Inc()
	// 先重投成功、后 Ack：中间崩溃只会重复一次（at-least-once），不会丢。
	if ackErr := d.Ack(false); ackErr != nil {
		c.log.Error("ack after republish failed (duplicate possible)",
			zap.Error(ackErr), zap.String("message_id", d.MessageId))
	}
	c.log.Warn("task failed, republished for retry",
		zap.Int("finished_attempt", attempt),
		zap.Int("next_attempt", attempt+1),
		zap.Int("max_retries", c.maxRetries),
		zap.String("message_id", d.MessageId),
		zap.Error(err),
	)
}

// retryLater 把消息带新的重试计数重新发布回任务队列（落到队尾，不阻塞头部）。
// 配了 retry_delay 时改投延迟队列，让失败中的下游有恢复窗口。
func (c *Consumer) retryLater(ctx context.Context, d amqp.Delivery, nextAttempt int) error {
	if c.publish == nil {
		return errors.New("publish not initialised")
	}
	headers := amqp.Table{}
	for k, v := range d.Headers {
		headers[k] = v
	}
	headers[retryCountHeader] = int64(nextAttempt)
	target := c.queue
	if c.retryDelay > 0 {
		if name, err := c.delayTarget(nextAttempt); err == nil {
			target = name
		} else {
			c.log.Warn("延迟重投不可用，回落立即重投", zap.Error(err))
		}
	}
	return c.publish(ctx, "", target, false, false, amqp.Publishing{
		ContentType:  d.ContentType,
		DeliveryMode: amqp.Persistent,
		MessageId:    d.MessageId,
		Headers:      headers,
		Body:         d.Body,
	})
}

// delayTarget 返回第 nextAttempt 次重试应使用的延迟队列（指数退避）。
func (c *Consumer) delayTarget(nextAttempt int) (string, error) {
	delay := c.retryDelay
	for i := 1; i < nextAttempt; i++ {
		delay *= 2
		if delay > 24*time.Hour {
			delay = 24 * time.Hour
			break
		}
	}
	name, ttl, err := delayQueueName(c.queue, delay)
	if err != nil {
		return "", err
	}
	conn := c.conn.connection()
	if conn == nil {
		return "", errors.New("rabbitmq connection not ready")
	}
	if err := declareDelayQueue(conn, c.queue, name, ttl, c.log); err != nil {
		return "", err
	}
	return name, nil
}

// taskTypeOf 取信封上的任务类型，供指标打标签；解析失败归 unknown。
func taskTypeOf(body []byte) string {
	var env struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(body, &env); err != nil || env.Type == "" {
		return "unknown"
	}
	return env.Type
}
