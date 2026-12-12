// auth_rate_limiter.go 认证限流端口 + 进程内兜底实现。
//
// 生产实现（Redis 固定窗口）在 app/internal/repository/redis/auth_rate_limiter.go；
// 这里的内存实现用于未配置 Redis 的测试，以及 Redis 故障时的可观测降级。
package usecase

import (
	"context"
	"sync"
	"time"
)

// RateLimiter 固定窗口限流：window 内最多 limit 次。
type AuthRateLimiter interface {
	Allow(ctx context.Context, key string, limit int64, window time.Duration) (bool, error)
}

// MemoryAuthRateLimiter 进程内固定窗口限流（多实例不共享，仅兜底/测试）。
type MemoryAuthRateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*rateBucket
}

type rateBucket struct {
	count   int64
	resetAt time.Time
}

// NewMemoryRateLimiter 创建内存限流器。
func NewMemoryAuthRateLimiter() *MemoryAuthRateLimiter {
	return &MemoryAuthRateLimiter{buckets: make(map[string]*rateBucket)}
}

// Allow 实现 RateLimiter。
func (l *MemoryAuthRateLimiter) Allow(_ context.Context, key string, limit int64, window time.Duration) (bool, error) {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[key]
	if !ok || now.After(b.resetAt) {
		l.buckets[key] = &rateBucket{count: 1, resetAt: now.Add(window)}
		return true, nil
	}
	if b.count >= limit {
		return false, nil
	}
	b.count++
	return true, nil
}
