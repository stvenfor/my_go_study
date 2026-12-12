// stream_gate.go SSE 双闸门：全局在途上限 + 每用户在途上限。
package controller

import (
	"context"
	"sync"
	"time"

	"common/config"
	"common/metrics"
)

// StreamGate 限制同时在跑的 SSE 流数量。
//
// 为什么 SSE 必须单独限流：一条流 = 一个 handler goroutine + 一个上游 Provider 连接，
// 生命周期以分钟计。QPS 限流拦不住它（慢请求不占 QPS），没有闸门时突发流量会把
// goroutine / 上游配额 / DB 连接一起吃掉，表现为「整个 API 变慢」。
//
// 两道门：
//   - 全局门（sse.max_inflight，默认 32）：保护整机资源；
//   - 每用户门（max_inflight_per_user，默认 1）：防单用户重试风暴。
//
// 抢门只等 gate_wait（默认 200ms）：长时间排队同样占着连接，超时直接 429 让调用方退避。
type StreamGate struct {
	global       chan struct{}
	perUserLimit int
	wait         time.Duration

	mu      sync.Mutex
	perUser map[string]*userGate
}

// userGate 单用户名额 + 引用计数。
//
// 引用计数用于安全回收：只有「没有任何 goroutine 还在抢或持有」时才允许删除 map 项，
// 否则刚删掉的 channel 会被并发 Acquire 取走，名额上限就失效了。
type userGate struct {
	sem  chan struct{}
	refs int
}

// NewStreamGate 按 sse 配置创建闸门。
func NewStreamGate(cfg config.SSEConfig) *StreamGate {
	return &StreamGate{
		global:       make(chan struct{}, cfg.MaxInflightOrDefault()),
		perUserLimit: cfg.MaxInflightPerUserOrDefault(),
		wait:         cfg.GateWait(),
		perUser:      make(map[string]*userGate),
	}
}

// Acquire 抢双闸门。失败返回 (nil, reason)，reason 为 "global" / "user"，供指标区分。
// 成功必须 defer 返回的 release。
func (g *StreamGate) Acquire(ctx context.Context, userID string) (func(), string) {
	if g == nil {
		return func() {}, ""
	}

	waitCtx, cancel := context.WithTimeout(ctx, g.wait)
	defer cancel()

	ug, ok := g.grabUserSlot(waitCtx, userID)
	if !ok {
		metrics.SSERejectedTotal.WithLabelValues("user").Inc()
		return nil, "user"
	}

	select {
	case g.global <- struct{}{}:
	case <-waitCtx.Done():
		g.releaseUserSlot(userID, ug)
		metrics.SSERejectedTotal.WithLabelValues("global").Inc()
		return nil, "global"
	}
	metrics.SSEInflight.WithLabelValues("global").Inc()
	metrics.SSEInflight.WithLabelValues("user").Inc()

	var once sync.Once
	return func() {
		once.Do(func() {
			<-g.global
			metrics.SSEInflight.WithLabelValues("global").Dec()
			g.releaseUserSlot(userID, ug)
			metrics.SSEInflight.WithLabelValues("user").Dec()
		})
	}, ""
}

// grabUserSlot 取该用户的名额，refs++ 后由调用方负责 releaseUserSlot。
func (g *StreamGate) grabUserSlot(ctx context.Context, userID string) (*userGate, bool) {
	g.mu.Lock()
	ug, ok := g.perUser[userID]
	if !ok {
		ug = &userGate{sem: make(chan struct{}, g.perUserLimit)}
		g.perUser[userID] = ug
	}
	ug.refs++
	g.mu.Unlock()

	select {
	case ug.sem <- struct{}{}:
		return ug, true
	case <-ctx.Done():
		g.dropUserRef(userID, ug)
		return nil, false
	}
}

// releaseUserSlot 归还名额并释放一次引用。
func (g *StreamGate) releaseUserSlot(userID string, ug *userGate) {
	<-ug.sem
	g.dropUserRef(userID, ug)
}

func (g *StreamGate) dropUserRef(userID string, ug *userGate) {
	g.mu.Lock()
	ug.refs--
	if ug.refs == 0 && len(ug.sem) == 0 {
		delete(g.perUser, userID)
	}
	g.mu.Unlock()
}
