// conn.go RabbitMQ 连接的生命周期管理（断线自动重连）。
//
// 为什么单独抽一层：Client（发布）与 Consumer（消费）都需要「连接断了自动重建」。
// amqp091 的 *amqp.Connection / *amqp.Channel 一旦断开就永久不可用，只能整体重建；
// 重建还必须重新声明拓扑、重新开 confirm / Qos —— 这些是调用方才知道的事，
// 所以本层只负责「连、守、退避重连」，重建后的初始化交给 setup 回调。
package queue

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
	"go.uber.org/zap"
)

const (
	// reconnectInitialBackoff 首次重连等待；之后每次翻倍。
	reconnectInitialBackoff = time.Second
	// reconnectMaxBackoff 退避上限，避免无限拉长。
	reconnectMaxBackoff = 30 * time.Second
	// waitChannelPoll 等待「重连完成」的轮询间隔。
	waitChannelPoll = 100 * time.Millisecond
)

// errConnClosed 连接已被 Close，不再重连。
var errConnClosed = errors.New("rabbitmq connection closed")

// connSetup 每次（重）连成功后调用：声明拓扑、开 publisher confirm、设 Qos。
// 返回 error 视为本次连接不可用，会关闭并继续退避重连。
type connSetup func(conn *amqp.Connection, ch *amqp.Channel) error

// amqpConn 带自动重连的 AMQP 连接。
type amqpConn struct {
	url   string
	log   *zap.Logger
	setup connSetup

	mu     sync.RWMutex
	conn   *amqp.Connection
	ch     *amqp.Channel
	closes chan *amqp.Error

	done     chan struct{}
	closeOne sync.Once
	wg       sync.WaitGroup
}

// newAmqpConn 建立首个连接并启动守护 goroutine。
func newAmqpConn(url string, log *zap.Logger, setup connSetup) (*amqpConn, error) {
	if log == nil {
		log = zap.NewNop()
	}
	c := &amqpConn{url: url, log: log, setup: setup, done: make(chan struct{})}
	if err := c.dial(); err != nil {
		return nil, err
	}
	c.wg.Add(1)
	go c.watch()
	return c, nil
}

// dial 建连 + 开 channel + 执行 setup，成功后原子替换当前连接。
func (c *amqpConn) dial() error {
	conn, err := amqp.Dial(c.url)
	if err != nil {
		return fmt.Errorf("rabbitmq dial: %w", err)
	}
	ch, err := conn.Channel()
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("rabbitmq channel: %w", err)
	}
	if c.setup != nil {
		if err := c.setup(conn, ch); err != nil {
			_ = ch.Close()
			_ = conn.Close()
			return fmt.Errorf("rabbitmq setup: %w", err)
		}
	}
	select {
	case <-c.done:
		// Close 与 dial 竞争：不要在关闭后还留下一根连接。
		_ = ch.Close()
		_ = conn.Close()
		return errConnClosed
	default:
	}
	c.mu.Lock()
	c.conn, c.ch = conn, ch
	c.closes = conn.NotifyClose(make(chan *amqp.Error, 1))
	c.mu.Unlock()
	return nil
}

// channel 返回当前 channel；断开期间为 nil。
func (c *amqpConn) channel() *amqp.Channel {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.ch
}

// connection 返回当前连接；断开期间为 nil。
func (c *amqpConn) connection() *amqp.Connection {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.conn
}

// closeNotify 当前连接的通知通道（重连后是一个新管道）。
func (c *amqpConn) closeNotify() chan *amqp.Error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.closes
}

// waitChannel 等到有可用 channel；连接断开期间挂起，ctx 取消或 Close 时返回错误。
//
// 不设固定超时：调用方的 ctx（HTTP 请求 / 单条任务 / 进程生命周期）才是真正的
// 上界，内部再套一层超时只会把「broker 正在重启」误判成永久失败。
func (c *amqpConn) waitChannel(ctx context.Context) (*amqp.Channel, error) {
	for {
		if ch := c.channel(); ch != nil {
			return ch, nil
		}
		select {
		case <-c.done:
			return nil, errConnClosed
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(waitChannelPoll):
		}
	}
}

// invalidate 主动丢弃当前连接：由守护 goroutine 统一退避重连。
//
// 只清引用 + Close 旧连接（幂等），不在这里重连 —— 避免发布/消费路径上
// 并发重连打出多根连接。
func (c *amqpConn) invalidate() {
	c.mu.Lock()
	conn, ch := c.conn, c.ch
	c.conn, c.ch, c.closes = nil, nil, nil
	c.mu.Unlock()
	if ch != nil {
		_ = ch.Close()
	}
	if conn != nil {
		_ = conn.Close()
	}
}

// watch 守护连接：断开 → 指数退避重连，直到 Close。
func (c *amqpConn) watch() {
	defer c.wg.Done()
	for {
		if c.channel() == nil {
			if !c.reconnect() {
				return
			}
			continue
		}
		closes := c.closeNotify()
		select {
		case <-c.done:
			return
		case amqpErr, ok := <-closes:
			select {
			case <-c.done:
				// 我方 Close：不需要重连。
				return
			default:
			}
			reason := "broker 或网络断开"
			if ok && amqpErr != nil {
				reason = amqpErr.Reason
			}
			c.log.Warn("RabbitMQ 连接断开，开始自动重连",
				zap.String("reason", reason),
				zap.Bool("server_initiated_close", ok),
			)
			c.invalidate()
			if !c.reconnect() {
				return
			}
		}
	}
}

// reconnect 退避重连直到成功；Close 时返回 false。
func (c *amqpConn) reconnect() bool {
	backoff := reconnectInitialBackoff
	for attempt := 1; ; attempt++ {
		select {
		case <-c.done:
			return false
		case <-time.After(backoff):
		}
		if err := c.dial(); err != nil {
			if errors.Is(err, errConnClosed) {
				return false
			}
			c.log.Error("RabbitMQ 重连失败",
				zap.Int("attempt", attempt),
				zap.Duration("next_backoff", nextBackoff(backoff)),
				zap.Error(err),
			)
			backoff = nextBackoff(backoff)
			continue
		}
		c.log.Info("RabbitMQ 重连成功", zap.Int("attempts", attempt))
		return true
	}
}

// nextBackoff 指数退避：1s → 2s → 4s … 封顶 30s。
func nextBackoff(d time.Duration) time.Duration {
	d *= 2
	if d > reconnectMaxBackoff {
		return reconnectMaxBackoff
	}
	return d
}

// Close 停止重连并关闭连接。
func (c *amqpConn) Close() error {
	if c == nil {
		return nil
	}
	c.closeOne.Do(func() { close(c.done) })
	// 先等守护 goroutine 退出，再关连接：否则它可能刚 dial 成功、留下泄漏。
	c.wg.Wait()
	c.mu.Lock()
	conn, ch := c.conn, c.ch
	c.conn, c.ch, c.closes = nil, nil, nil
	c.mu.Unlock()
	var first error
	if ch != nil {
		if err := ch.Close(); err != nil && first == nil {
			first = err
		}
	}
	if conn != nil {
		if err := conn.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}
