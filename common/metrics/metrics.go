// Package metrics registers Prometheus collectors for the HTTP API.
package metrics

import (
	"database/sql"
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Registry is the process-wide registry used by /metrics and HTTP middleware.
var Registry = prometheus.NewRegistry()

var (
	HTTPRequestsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "http_requests_total",
			Help: "Total HTTP requests by method, route template, and status class.",
		},
		[]string{"method", "route", "status_class"},
	)
	HTTPRequestDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "http_request_duration_seconds",
			Help:    "HTTP request latency by method and route template.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
		},
		[]string{"method", "route"},
	)
	ESTransactionIndexFailures = prometheus.NewCounter(
		prometheus.CounterOpts{
			Name: "es_transaction_index_failures_total",
			Help: "Failed best-effort Elasticsearch index/delete for transactions.",
		},
	)
	// ESSearchTotal 交易搜索请求结果（ok/degraded/unavailable/error）。
	ESSearchTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "es_transaction_search_total",
			Help: "Elasticsearch transaction search requests by result.",
		},
		[]string{"result"},
	)
	// ESOutboxRelayTotal 搜索 outbox 投递结果（processed/failed/dead）。
	ESOutboxRelayTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "es_outbox_relay_total",
			Help: "Search outbox relay outcomes (processed/failed/dead).",
		},
		[]string{"result"},
	)
	// DegradedPathsTotal 统计「能返回成功但没做真事」的降级路径命中次数，
	// 标签取值与 docs/reference/placeholder-inventory.md 的条目名一一对应。
	DegradedPathsTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "degraded_path_total",
			Help: "Hits on placeholder/degraded code paths registered in docs/reference/placeholder-inventory.md, by name.",
		},
		[]string{"name"},
	)
	// AuthLoginTotal 认证入口结果（provider=local/supabase, result=success/failure, reason）。
	AuthLoginTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "auth_login_total",
			Help: "Authentication attempts by provider, result, and failure reason.",
		},
		[]string{"provider", "result", "reason"},
	)
	// AuthRefreshTotal refresh token 结果；reused 表示检测到 token 复用并吊销 family。
	AuthRefreshTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "auth_refresh_total",
			Help: "Refresh token attempts by result (success/failure/reused).",
		},
		[]string{"provider", "result"},
	)
	// AuthPasswordResetTotal 找回密码流程计数。
	AuthPasswordResetTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "auth_password_reset_total",
			Help: "Password reset requests by stage (requested/completed/failed).",
		},
		[]string{"stage"},
	)
	// MQPublishTotal 入队结果（type=任务类型, result=ok/error）。
	MQPublishTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "mq_publish_total",
			Help: "Messages published to the task queue by task type and result.",
		},
		[]string{"type", "result"},
	)
	// MQConsumeTotal 消费结果（result=ok/retry/dlq/duplicate）。
	MQConsumeTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "mq_consume_total",
			Help: "Task queue messages consumed by task type and result (ok/retry/dlq/duplicate).",
		},
		[]string{"type", "result"},
	)
	// MQConsumeDuration 单条任务处理耗时。
	MQConsumeDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "mq_consume_duration_seconds",
			Help:    "Task handler latency by task type.",
			Buckets: []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60},
		},
		[]string{"type"},
	)
	// MQOutboxRelayTotal 事务 outbox 投递结果（processed/failed/dead）。
	MQOutboxRelayTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "mq_outbox_relay_total",
			Help: "Transactional outbox relay outcomes for the task queue (processed/failed/dead).",
		},
		[]string{"result"},
	)
	// SSEInflight 在途 SSE 流数量（scope=global 全进程合计 / user 已占用用户名额合计）。
	// 与 sse.max_inflight / max_inflight_per_user 对照看：贴着上限说明该扩容或该限流。
	SSEInflight = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "sse_inflight",
			Help: "In-flight SSE streams by scope (global/user).",
		},
		[]string{"scope"},
	)
	// SSERejectedTotal 被闸门拒绝的 SSE 请求数（reason=global/user）。
	SSERejectedTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "sse_rejected_total",
			Help: "SSE requests rejected by the inflight gate, by which gate (global/user).",
		},
		[]string{"reason"},
	)
	// HTTPInflight 路由级 bulkhead 的在途请求数（limiter=闸门名）。
	HTTPInflight = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "http_inflight",
			Help: "In-flight HTTP requests inside a route-level bulkhead, by limiter name.",
		},
		[]string{"limiter"},
	)
	// MQInflight 每条队列正在处理的消息数（queue=队列名）。
	// prefetch 是上限，这个值长期接近 prefetch 说明消费跟不上入队。
	MQInflight = prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "mq_inflight",
			Help: "Messages currently being handled, by queue name.",
		},
		[]string{"queue"},
	)
)

func init() {
	Registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		HTTPRequestsTotal,
		HTTPRequestDuration,
		ESTransactionIndexFailures,
		ESSearchTotal,
		ESOutboxRelayTotal,
		DegradedPathsTotal,
		AuthLoginTotal,
		AuthRefreshTotal,
		AuthPasswordResetTotal,
		MQPublishTotal,
		MQConsumeTotal,
		MQConsumeDuration,
		MQOutboxRelayTotal,
		SSEInflight,
		SSERejectedTotal,
		HTTPInflight,
		MQInflight,
	)
}

// Handler serves Prometheus text exposition from Registry.
func Handler() http.Handler {
	return promhttp.HandlerFor(Registry, promhttp.HandlerOpts{EnableOpenMetrics: false})
}

// depthCollector 把「拉取式」的第三方队列长度暴露成 gauge。
//
// 之所以不用 GaugeFunc：GaugeFunc 无法表达采集失败，只能返回 0，
// 而 DLQ 读不到 ≠ 死信为空 —— 这里选择「失败就不出数」，让告警侧
// 靠 absent_metric 判断。
type depthCollector struct {
	desc *prometheus.Desc
	fn   func() (float64, error)
}

func (c *depthCollector) Describe(ch chan<- *prometheus.Desc) { ch <- c.desc }

func (c *depthCollector) Collect(ch chan<- prometheus.Metric) {
	v, err := c.fn()
	if err != nil {
		return
	}
	ch <- prometheus.MustNewConstMetric(c.desc, prometheus.GaugeValue, v)
}

// NewDepthCollector 构造一个 gauge Collector，供调用方 Registry.MustRegister。
//
// labels 用 map[string]string 而非 prometheus.Labels：调用方（cmd 装配层）
// 不必为此再 import prometheus。
func NewDepthCollector(name, help string, labels map[string]string, fn func() (float64, error)) prometheus.Collector {
	return &depthCollector{
		desc: prometheus.NewDesc(name, help, nil, prometheus.Labels(labels)),
		fn:   fn,
	}
}

// dbPoolCollector 把 database/sql 连接池状态暴露出来。
//
// 连接池耗尽的典型表现是「接口变慢但没报错」：goroutine 数在涨、错误率正常，
// 所有请求都卡在等连接上。只暴露 goroutine 看不出这个，所以这里补上「等连接
// 的累计时长/次数」，直接从指标上定位排队。
type dbPoolCollector struct {
	db      *sql.DB
	inUse   *prometheus.Desc
	idle    *prometheus.Desc
	maxOpen *prometheus.Desc
	wait    *prometheus.Desc
	waitCnt *prometheus.Desc
}

func (c *dbPoolCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.inUse
	ch <- c.idle
	ch <- c.maxOpen
	ch <- c.wait
	ch <- c.waitCnt
}

func (c *dbPoolCollector) Collect(ch chan<- prometheus.Metric) {
	st := c.db.Stats()
	ch <- prometheus.MustNewConstMetric(c.inUse, prometheus.GaugeValue, float64(st.InUse))
	ch <- prometheus.MustNewConstMetric(c.idle, prometheus.GaugeValue, float64(st.Idle))
	ch <- prometheus.MustNewConstMetric(c.maxOpen, prometheus.GaugeValue, float64(st.MaxOpenConnections))
	ch <- prometheus.MustNewConstMetric(c.wait, prometheus.CounterValue, st.WaitDuration.Seconds())
	ch <- prometheus.MustNewConstMetric(c.waitCnt, prometheus.CounterValue, float64(st.WaitCount))
}

// NewDBPoolCollector 采集 sql.DB 连接池指标：
// db_pool_in_use / db_pool_idle / db_pool_max_open / db_pool_wait_seconds_total / db_pool_wait_count_total。
func NewDBPoolCollector(db *sql.DB) prometheus.Collector {
	return &dbPoolCollector{
		db:      db,
		inUse:   prometheus.NewDesc("db_pool_in_use", "Connections currently in use.", nil, nil),
		idle:    prometheus.NewDesc("db_pool_idle", "Idle connections in the pool.", nil, nil),
		maxOpen: prometheus.NewDesc("db_pool_max_open", "Configured max open connections.", nil, nil),
		wait:    prometheus.NewDesc("db_pool_wait_seconds_total", "Total time blocked waiting for a connection.", nil, nil),
		waitCnt: prometheus.NewDesc("db_pool_wait_count_total", "Total number of waits for a connection.", nil, nil),
	}
}

// StatusClass maps an HTTP status to a low-cardinality label.
func StatusClass(code int) string {
	switch {
	case code < 200:
		return "1xx"
	case code < 300:
		return "2xx"
	case code < 400:
		return "3xx"
	case code < 500:
		return "4xx"
	default:
		return "5xx"
	}
}
