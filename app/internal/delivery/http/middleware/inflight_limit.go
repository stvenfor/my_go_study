// inflight_limit.go 按 URL 前缀做并发隔离（bulkhead）。
package middleware

import (
	"net/http"
	"sort"
	"strings"

	"common/metrics"
	"github.com/gin-gonic/gin"
)

// InflightLimitByPrefix 按 URL 前缀限制在途请求数。
//
// 为什么要按前缀而不是全局：重接口（下单、支付、搜索）把资源打满时，
// 只该让它们自己变慢/快速失败，不能一起拖垮轻接口（登录、健康检查）。
//
// 为什么用 URL 前缀而不是 Gin 的 FullPath()：FullPath 要等路由匹配完才可用，
// 而中间件在匹配前执行；前缀段都是固定字面量（/api/v1/mall 等），不含 :param，不会误判。
//
// 满了返回 503 + Retry-After 且不排队：排队只会把连接越堆越高，
// 快速失败把「何时重试」交给调用方更可控。
func InflightLimitByPrefix(limits map[string]int) gin.HandlerFunc {
	if len(limits) == 0 {
		return func(c *gin.Context) { c.Next() }
	}

	prefixes := make([]string, 0, len(limits))
	for p, n := range limits {
		if n > 0 && strings.TrimSpace(p) != "" {
			prefixes = append(prefixes, p)
		}
	}
	// 长前缀优先：避免 /api/v1 与 /api/v1/mall 同时命中时用了更宽的那条规则。
	sort.Slice(prefixes, func(i, j int) bool { return len(prefixes[i]) > len(prefixes[j]) })

	sems := make([]chan struct{}, len(prefixes))
	for i, p := range prefixes {
		sems[i] = make(chan struct{}, limits[p])
	}

	return func(c *gin.Context) {
		path := c.Request.URL.Path
		for i, p := range prefixes {
			if !strings.HasPrefix(path, p) {
				continue
			}
			select {
			case sems[i] <- struct{}{}:
				metrics.HTTPInflight.WithLabelValues(p).Inc()
				defer func(sem chan struct{}, prefix string) {
					<-sem
					metrics.HTTPInflight.WithLabelValues(prefix).Dec()
				}(sems[i], p)
			default:
				c.Header("Retry-After", "1")
				c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "service busy"})
				return
			}
			break
		}
		c.Next()
	}
}
