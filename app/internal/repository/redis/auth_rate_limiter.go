// auth_rate_limiter.go Redis 固定窗口限流（认证入口共用）。
package redis

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"
)

// AuthRateLimiter 基于 Redis INCR + PEXPIRE 的固定窗口限流。
type AuthRateLimiter struct {
	client *redis.Client
	script *redis.Script
}

// NewAuthRateLimiter 创建 Redis 限流器。
func NewAuthRateLimiter(client *redis.Client) *AuthRateLimiter {
	return &AuthRateLimiter{
		client: client,
		script: redis.NewScript(`
local count = redis.call('INCR', KEYS[1])
if count == 1 then
  redis.call('PEXPIRE', KEYS[1], ARGV[1])
end
return count
`),
	}
}

// Allow 在 window 内最多放行 limit 次；返回 false 表示超限。
func (l *AuthRateLimiter) Allow(ctx context.Context, key string, limit int64, window time.Duration) (bool, error) {
	if l == nil || l.client == nil || limit <= 0 || window <= 0 {
		return true, nil
	}
	count, err := l.script.Run(ctx, l.client, []string{key}, window.Milliseconds()).Int64()
	if err != nil {
		return false, err
	}
	return count <= limit, nil
}
