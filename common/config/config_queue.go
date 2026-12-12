// config_queue.go —— 异步与调度配置：RabbitMQ 队列路由、定时任务、
// 支付对账任务、整点通知。
//
// 拆自 config.go（2026-12）：按域分文件便于定位，Load 门面仍在 config.go。
package config

import (
	"sort"
	"strings"
	"time"
)

// QueueConfig 异步任务队列与多实例 WS 广播配置。
type QueueConfig struct {
	Enabled   bool                `mapstructure:"enabled"`
	PushAsync *bool               `mapstructure:"push_async"`
	RabbitMQ  QueueRabbitMQConfig `mapstructure:"rabbitmq"`
	PubSub    QueuePubSubConfig   `mapstructure:"pubsub"`
	// Routing 任务类型前缀（"realtime" / "payment" …）→ 独立队列。
	// 为空 = 单队列模式（全部走 rabbitmq.queue），升级前的部署不需要改配置。
	Routing map[string]QueueRouteConfig `mapstructure:"routing"`
	// DedupTTLHours 消费幂等键（mq:dedup:*）的 TTL，<=0 取 24 小时。
	DedupTTLHours int `mapstructure:"dedup_ttl_hours"`
	// RetryDelaySeconds 消费失败后的延迟重投秒数（0 = 立即重投）。
	// >0 时第 n 次重试延迟 retry_delay * 2^(n-1)，用 TTL+DLX 实现，避免打满失败中的下游。
	RetryDelaySeconds int `mapstructure:"retry_delay_seconds"`
}

// QueueRouteConfig 一条路由的队列参数；留空字段按默认队列派生。
// QueueRouteConfig 一条路由的队列参数；留空字段按默认队列派生。
type QueueRouteConfig struct {
	// Queue 队列名；留空按 <默认队列>.<前缀> 派生。
	Queue string `mapstructure:"queue"`
	// Prefetch / MaxRetries 留空（<=0）时沿用 queue.rabbitmq 的同名配置。
	Prefetch   int `mapstructure:"prefetch"`
	MaxRetries int `mapstructure:"max_retries"`
	// DLQ 留空按 <队列名>.dlq 派生。
	DLQ string `mapstructure:"dlq"`
}

// QueueRoute 已解析的队列路由。
//
// Key 是任务类型的前缀（默认路由为空串）。创建消费者、发布消息都只用这个结构，
// 避免调用方重复解析 map + 默认值。
// QueueRoute 已解析的队列路由。
//
// Key 是任务类型的前缀（默认路由为空串）。创建消费者、发布消息都只用这个结构，
// 避免调用方重复解析 map + 默认值。
type QueueRoute struct {
	Key        string
	Name       string
	Prefetch   int
	MaxRetries int
	DLX        string
	DLQ        string
}

// QueueRabbitMQConfig RabbitMQ 任务队列参数。
// QueueRabbitMQConfig RabbitMQ 任务队列参数。
type QueueRabbitMQConfig struct {
	URL      string `mapstructure:"url"`
	Queue    string `mapstructure:"queue"`
	Prefetch int    `mapstructure:"prefetch"`
	// DLX / DLQ 留空时按队列名派生（<queue>.dlx / <queue>.dlq）。
	DLX string `mapstructure:"dlx"`
	DLQ string `mapstructure:"dlq"`
	// MaxRetries 单条消息最多尝试次数（含首次）；超限后 Nack(requeue=false) 进死信。
	MaxRetries int `mapstructure:"max_retries"`
	// HandlerTimeoutSeconds 单条消息处理超时，防止一条卡死整个 prefetch 窗口。
	HandlerTimeoutSeconds int `mapstructure:"handler_timeout_seconds"`
	// PublisherConfirm 发布侧是否等 broker 落盘确认；nil/true = 开（吞吐略降，换入队失败可见）。
	PublisherConfirm *bool `mapstructure:"publisher_confirm"`
}

// QueuePubSubConfig Redis Pub/Sub 多实例 WS 广播参数。
// QueuePubSubConfig Redis Pub/Sub 多实例 WS 广播参数。
type QueuePubSubConfig struct {
	Channel string `mapstructure:"channel"`
}

// RabbitMQURL 返回 AMQP URL。
// RabbitMQURL 返回 AMQP URL。
func (q QueueConfig) RabbitMQURL() string {
	if u := strings.TrimSpace(q.RabbitMQ.URL); u != "" {
		return u
	}
	return "amqp://guest:guest@localhost:5672/"
}

// RabbitMQQueue 返回任务队列名。
// RabbitMQQueue 返回任务队列名。
func (q QueueConfig) RabbitMQQueue() string {
	if n := strings.TrimSpace(q.RabbitMQ.Queue); n != "" {
		return n
	}
	return "my_go_study.tasks"
}

// Prefetch 返回消费者 QoS prefetch（原 asynq concurrency 语义）。
// Prefetch 返回消费者 QoS prefetch（原 asynq concurrency 语义）。
func (q QueueConfig) Prefetch() int {
	if q.RabbitMQ.Prefetch <= 0 {
		return 10
	}
	return q.RabbitMQ.Prefetch
}

// DeadLetterExchange 返回死信交换机名（默认 <queue>.dlx）。
// DeadLetterExchange 返回死信交换机名（默认 <queue>.dlx）。
func (q QueueConfig) DeadLetterExchange() string {
	if n := strings.TrimSpace(q.RabbitMQ.DLX); n != "" {
		return n
	}
	return q.RabbitMQQueue() + ".dlx"
}

// DeadLetterQueue 返回死信队列名（默认 <queue>.dlq）。
// DeadLetterQueue 返回死信队列名（默认 <queue>.dlq）。
func (q QueueConfig) DeadLetterQueue() string {
	if n := strings.TrimSpace(q.RabbitMQ.DLQ); n != "" {
		return n
	}
	return q.RabbitMQQueue() + ".dlq"
}

// MaxRetries 返回单条消息最大尝试次数（含首次），<=0 时取 3。
// MaxRetries 返回单条消息最大尝试次数（含首次），<=0 时取 3。
func (q QueueConfig) MaxRetries() int {
	if q.RabbitMQ.MaxRetries <= 0 {
		return 3
	}
	return q.RabbitMQ.MaxRetries
}

// HandlerTimeout 返回单条消息处理超时，<=0 时取 30s。
// HandlerTimeout 返回单条消息处理超时，<=0 时取 30s。
func (q QueueConfig) HandlerTimeout() time.Duration {
	if q.RabbitMQ.HandlerTimeoutSeconds <= 0 {
		return 30 * time.Second
	}
	return time.Duration(q.RabbitMQ.HandlerTimeoutSeconds) * time.Second
}

// UsePublisherConfirm 发布侧是否等待 publisher confirm。
// UsePublisherConfirm 发布侧是否等待 publisher confirm。
func (q QueueConfig) UsePublisherConfirm() bool {
	if q.RabbitMQ.PublisherConfirm == nil {
		return true
	}
	return *q.RabbitMQ.PublisherConfirm
}

// PubSubChannel 返回 Pub/Sub 广播频道名。
// PubSubChannel 返回 Pub/Sub 广播频道名。
func (q QueueConfig) PubSubChannel() string {
	if ch := strings.TrimSpace(q.PubSub.Channel); ch != "" {
		return ch
	}
	return "realtime:fanout"
}

// UseAsyncPush 是否将 /realtime/push 异步入队（默认真；开发可设 push_async=false 同步直投 WS）。
// UseAsyncPush 是否将 /realtime/push 异步入队（默认真；开发可设 push_async=false 同步直投 WS）。
func (q QueueConfig) UseAsyncPush() bool {
	if !q.Enabled {
		return false
	}
	if q.PushAsync == nil {
		return true
	}
	return *q.PushAsync
}

// DefaultRoute 默认路由：沿用 rabbitmq.queue / prefetch / max_retries / dlq。
// DefaultRoute 默认路由：沿用 rabbitmq.queue / prefetch / max_retries / dlq。
func (q QueueConfig) DefaultRoute() QueueRoute {
	return QueueRoute{
		Key:        "",
		Name:       q.RabbitMQQueue(),
		Prefetch:   q.Prefetch(),
		MaxRetries: q.MaxRetries(),
		DLX:        q.DeadLetterExchange(),
		DLQ:        q.DeadLetterQueue(),
	}
}

// RouteForType 按任务类型（"payment:reconcile" → "payment"）选路由；
// 未配置该前缀时回落默认路由（单队列兼容路径）。
// RouteForType 按任务类型（"payment:reconcile" → "payment"）选路由；
// 未配置该前缀时回落默认路由（单队列兼容路径）。
func (q QueueConfig) RouteForType(taskType string) QueueRoute {
	key := taskType
	if i := strings.IndexByte(key, ':'); i >= 0 {
		key = key[:i]
	}
	rc, ok := q.Routing[key]
	if !ok {
		return q.DefaultRoute()
	}
	return q.resolveRoute(key, rc)
}

// Routes 返回所有已配置的独立路由（按前缀排序，保证启动日志/消费顺序稳定）。
// Routes 返回所有已配置的独立路由（按前缀排序，保证启动日志/消费顺序稳定）。
func (q QueueConfig) Routes() []QueueRoute {
	if len(q.Routing) == 0 {
		return nil
	}
	keys := make([]string, 0, len(q.Routing))
	for k := range q.Routing {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]QueueRoute, 0, len(keys))
	for _, k := range keys {
		out = append(out, q.resolveRoute(k, q.Routing[k]))
	}
	return out
}

// QueueNames 返回启动时需声明/采集的全部队列名（默认队列 + 各路由，去重有序）。
// QueueNames 返回启动时需声明/采集的全部队列名（默认队列 + 各路由，去重有序）。
func (q QueueConfig) QueueNames() []string {
	names := []string{q.DefaultRoute().Name}
	seen := map[string]bool{names[0]: true}
	for _, r := range q.Routes() {
		if seen[r.Name] {
			continue
		}
		seen[r.Name] = true
		names = append(names, r.Name)
	}
	return names
}

func (q QueueConfig) resolveRoute(key string, rc QueueRouteConfig) QueueRoute {
	name := strings.TrimSpace(rc.Queue)
	if name == "" {
		name = q.RabbitMQQueue() + "." + key
	}
	prefetch := rc.Prefetch
	if prefetch <= 0 {
		prefetch = q.Prefetch()
	}
	maxRetries := rc.MaxRetries
	if maxRetries <= 0 {
		maxRetries = q.MaxRetries()
	}
	dlq := strings.TrimSpace(rc.DLQ)
	if dlq == "" {
		dlq = name + ".dlq"
	}
	return QueueRoute{
		Key:        key,
		Name:       name,
		Prefetch:   prefetch,
		MaxRetries: maxRetries,
		DLX:        name + ".dlx",
		DLQ:        dlq,
	}
}

// DedupTTL 消费幂等键有效期，<=0 取 24h。
// DedupTTL 消费幂等键有效期，<=0 取 24h。
func (q QueueConfig) DedupTTL() time.Duration {
	if q.DedupTTLHours <= 0 {
		return 24 * time.Hour
	}
	return time.Duration(q.DedupTTLHours) * time.Hour
}

// RetryDelay 消费失败后的首次延迟重投间隔；0 表示立即重投（历史行为）。
// RetryDelay 消费失败后的首次延迟重投间隔；0 表示立即重投（历史行为）。
func (q QueueConfig) RetryDelay() time.Duration {
	if q.RetryDelaySeconds <= 0 {
		return 0
	}
	return time.Duration(q.RetryDelaySeconds) * time.Second
}

// EmailConfig 认证邮件发送配置。
//
// SMTPHost 为空 = 未接入真实 SMTP：worker 回落到日志实现（token 打日志，便于本地联调）。
// SchedulerConfig 定时任务调度配置。
type SchedulerConfig struct {
	Enabled      bool               `mapstructure:"enabled"`
	Timezone     string             `mapstructure:"timezone"`
	HourlyNotify HourlyNotifyConfig `mapstructure:"hourly_notify"`
	Payment      PaymentJobsConfig  `mapstructure:"payment"`
}

// PaymentJobsConfig 渠道支付兜底任务（P0-2）。
//
// QueryIntervalMinutes 每隔多久扫一次超时未核销流水；
// PendingStaleMinutes 是「超过多久还没核销就算异常」的阈值；
// ReconcileHour 是 T+1 对账的本地整点小时（对昨天的自然日）。
// PaymentJobsConfig 渠道支付兜底任务（P0-2）。
//
// QueryIntervalMinutes 每隔多久扫一次超时未核销流水；
// PendingStaleMinutes 是「超过多久还没核销就算异常」的阈值；
// ReconcileHour 是 T+1 对账的本地整点小时（对昨天的自然日）。
type PaymentJobsConfig struct {
	Enabled              bool `mapstructure:"enabled"`
	QueryIntervalMinutes int  `mapstructure:"query_interval_minutes"`
	PendingStaleMinutes  int  `mapstructure:"pending_stale_minutes"`
	QueryBatch           int  `mapstructure:"query_batch"`
	ReconcileEnabled     bool `mapstructure:"reconcile_enabled"`
	ReconcileHour        int  `mapstructure:"reconcile_hour"`
}

// 默认值：查单每 5 分钟一轮、超 10 分钟视为待兜底、单轮 200 条、每天 03:00 对账。
// 默认值：查单每 5 分钟一轮、超 10 分钟视为待兜底、单轮 200 条、每天 03:00 对账。
func (p PaymentJobsConfig) QueryIntervalMinutesOrDefault() int {
	if p.QueryIntervalMinutes > 0 {
		return p.QueryIntervalMinutes
	}
	return 5
}

func (p PaymentJobsConfig) PendingStaleMinutesOrDefault() int {
	if p.PendingStaleMinutes > 0 {
		return p.PendingStaleMinutes
	}
	return 10
}

func (p PaymentJobsConfig) QueryBatchOrDefault() int {
	if p.QueryBatch > 0 {
		return p.QueryBatch
	}
	return 200
}

func (p PaymentJobsConfig) ReconcileHourOrDefault() int {
	if p.ReconcileHour >= 0 && p.ReconcileHour <= 23 {
		return p.ReconcileHour
	}
	return 3
}

// HourlyNotifyConfig 每天 10:00–19:00 每小时系统通知。
// HourlyNotifyConfig 每天 10:00–19:00 每小时系统通知。
type HourlyNotifyConfig struct {
	Enabled        bool                     `mapstructure:"enabled"`
	Cron           string                   `mapstructure:"cron"`
	TitleTemplate  string                   `mapstructure:"title_template"`
	BodyTemplate   string                   `mapstructure:"body_template"`
	DefaultMessage string                   `mapstructure:"default_message"`
	ExpiresMinutes int                      `mapstructure:"expires_minutes"`
	Action         HourlyNotifyActionConfig `mapstructure:"action"`
}

// HourlyNotifyActionConfig 通知点击行为配置。
// HourlyNotifyActionConfig 通知点击行为配置。
type HourlyNotifyActionConfig struct {
	Type   string         `mapstructure:"type"`
	Route  string         `mapstructure:"route"`
	Params map[string]any `mapstructure:"params"`
	URL    string         `mapstructure:"url"`
}

// Location 返回调度时区。
// Location 返回调度时区。
func (s SchedulerConfig) Location() *time.Location {
	tz := strings.TrimSpace(s.Timezone)
	if tz == "" {
		tz = "Asia/Shanghai"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc, _ = time.LoadLocation("Asia/Shanghai")
	}
	return loc
}

// ExpiresMinutesOrDefault 返回通知过期分钟数。
// ExpiresMinutesOrDefault 返回通知过期分钟数。
func (h HourlyNotifyConfig) ExpiresMinutesOrDefault() int {
	if h.ExpiresMinutes <= 0 {
		return 120
	}
	return h.ExpiresMinutes
}

// CronSpec 返回 Cron 表达式。
// CronSpec 返回 Cron 表达式。
func (h HourlyNotifyConfig) CronSpec() string {
	if spec := strings.TrimSpace(h.Cron); spec != "" {
		return spec
	}
	return "0 10-19 * * *"
}

// RealtimeConfig WebSocket Realtime 网关配置。
