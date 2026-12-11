// delayed.go 延迟消息（TTL + 死信回主队列）。
//
// RabbitMQ 没有「延迟队列」原语，业界通用做法是把消息先投到一条带
// x-message-ttl 的队列，过期后由 broker 死信（x-dead-letter-*）转回业务队列。
// TTL 是队列级参数、不可变，所以按「延迟档位」建队列：<queue>.delay.<档位秒数>s。
//
// 为什么不用「单队列 + 每条消息 expiration」：消息级 TTL 只在到达队头时才判定，
// 前面压着长延迟消息就会把后面的短延迟一起拖住（队头阻塞）。
package queue

import (
	"fmt"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"go.uber.org/zap"
)

// delayBuckets 延迟档位：取「≥ 目标延迟」的最小档，档位有限避免队列爆炸。
var delayBuckets = []time.Duration{
	5 * time.Second,
	15 * time.Second,
	30 * time.Second,
	1 * time.Minute,
	2 * time.Minute,
	5 * time.Minute,
	10 * time.Minute,
	15 * time.Minute,
	30 * time.Minute,
	1 * time.Hour,
	6 * time.Hour,
	24 * time.Hour,
}

// delayQueueName 把请求延迟向上取整到档位，返回延迟队列名与该队列的 TTL。
func delayQueueName(queue string, delay time.Duration) (string, time.Duration, error) {
	if delay <= 0 {
		return "", 0, fmt.Errorf("delay must be positive, got %s", delay)
	}
	for _, b := range delayBuckets {
		if delay <= b {
			return fmt.Sprintf("%s.delay.%ds", queue, int(b.Seconds())), b, nil
		}
	}
	return "", 0, fmt.Errorf("delay %s exceeds max supported bucket %s", delay, delayBuckets[len(delayBuckets)-1])
}

// delayQueueArgs 延迟队列参数：过期后死信到默认交换机、routing key = 业务队列名。
func delayQueueArgs(queue string, ttl time.Duration) amqp.Table {
	return amqp.Table{
		"x-message-ttl":             int64(ttl / time.Millisecond),
		"x-dead-letter-exchange":    "",
		"x-dead-letter-routing-key": queue,
	}
}

// declareDelayQueue 在独立临时 channel 上声明延迟队列。
//
// 用临时 channel 是因为声明失败（参数漂移导致 406）会被服务端直接关掉所在
// channel；拿主发布 channel 去声明等于把正常收发一起拖下水。
func declareDelayQueue(conn *amqp.Connection, baseQueue, name string, ttl time.Duration, log *zap.Logger) error {
	if conn == nil {
		return fmt.Errorf("rabbitmq connection is nil")
	}
	ch, err := conn.Channel()
	if err != nil {
		return fmt.Errorf("rabbitmq channel: %w", err)
	}
	defer func() { _ = ch.Close() }()
	if _, err := ch.QueueDeclare(name, true, false, false, false, delayQueueArgs(baseQueue, ttl)); err != nil {
		return fmt.Errorf("declare delay queue %s: %w", name, err)
	}
	if log != nil {
		log.Debug("延迟队列已声明", zap.String("queue", name), zap.Duration("ttl", ttl))
	}
	return nil
}
