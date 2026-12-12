// config.go 负责加载应用配置，支持 YAML 文件与环境变量覆盖。
package config

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/viper"
)

// Config 聚合所有运行时配置项。
type Config struct {
	// AppEnv 来自 APP_ENV（dev/lan/prod…），与 gin server.mode（debug/release）无关。
	AppEnv        string              `mapstructure:"-"`
	Server        ServerConfig        `mapstructure:"server"`
	GRPC          GRPCConfig          `mapstructure:"grpc"`
	Database      DatabaseConfig      `mapstructure:"database"`
	Redis         RedisConfig         `mapstructure:"redis"`
	JWT           JWTConfig           `mapstructure:"jwt"`
	Auth          AuthConfig          `mapstructure:"auth"`
	Log           LogConfig           `mapstructure:"log"`
	Supabase      SupabaseConfig      `mapstructure:"supabase"`
	Realtime      RealtimeConfig      `mapstructure:"realtime"`
	Queue         QueueConfig         `mapstructure:"queue"`
	Scheduler     SchedulerConfig     `mapstructure:"scheduler"`
	SSE           SSEConfig           `mapstructure:"sse"`
	Community     CommunityConfig     `mapstructure:"community"`
	ShortVideo    ShortVideoConfig    `mapstructure:"short_video"`
	ThirdParty    ThirdPartyConfig    `mapstructure:"third_party"`
	Elasticsearch ElasticsearchConfig `mapstructure:"elasticsearch"`
	Email         EmailConfig         `mapstructure:"email"`
	MallSplit     MallSplitConfig     `mapstructure:"mall_split"`
	CsAgent       CsAgentConfig       `mapstructure:"cs_agent"`
	RAG           RAGConfig           `mapstructure:"rag"`

	// serviceRoleSource 记 SUPABASE_SERVICE_ROLE_KEY 的来源文件（""=OS env/yaml，".env"=入库文件）。
	serviceRoleSource string
}

// CsAgentConfig 客服 Agent（Eino Tool + SSE）。
type CsAgentConfig struct {
	Enabled               bool   `mapstructure:"enabled"`
	Provider              string `mapstructure:"provider"` // mock | openai_compatible（本轮 mock 主路径）
	ChunkDelayMS          int    `mapstructure:"chunk_delay_ms"`
	KeepaliveSeconds      int    `mapstructure:"keepalive_seconds"`
	RequestTimeoutSeconds int    `mapstructure:"request_timeout_seconds"`
	Model                 string `mapstructure:"model"`
}

// ModelName 对外 meta.model。
func (c CsAgentConfig) ModelName() string {
	if m := strings.TrimSpace(c.Model); m != "" {
		return m
	}
	if strings.EqualFold(strings.TrimSpace(c.Provider), "openai_compatible") {
		return "cs-openai"
	}
	return "cs-mock"
}

// RAGConfig 客服 RAG 管线配置：本地 KB 文档 → 向量化 → Elasticsearch 检索。
// embedding 字段为空时回落到 sse.openai（即 SSE_OPENAI_* env），零新增环境变量。
type RAGConfig struct {
	Enabled                bool   `mapstructure:"enabled"`
	EmbeddingBaseURL       string `mapstructure:"embedding_base_url"`       // 空 → SSE_OPENAI_BASE_URL
	EmbeddingAPIKey        string `mapstructure:"embedding_api_key"`        // 空 → SSE_OPENAI_API_KEY
	EmbeddingModel         string `mapstructure:"embedding_model"`          // 空 → text-embedding-3-small
	IndexName              string `mapstructure:"index_name"`               // 空 → rag_chunks
	KBDir                  string `mapstructure:"kb_dir"`                   // 空 → data/cs-kb
	ChunkSize              int    `mapstructure:"chunk_size"`               // 空 → 800
	ChunkOverlap           int    `mapstructure:"chunk_overlap"`            // 空 → 100
	TopK                   int    `mapstructure:"top_k"`                    // 空 → 4
	ReindexIntervalSeconds int    `mapstructure:"reindex_interval_seconds"` // 0 = 不自动重建
}

// EnabledOrDefault 是否启用 RAG（还需 Elasticsearch 可用，装配处再校验）。
func (c RAGConfig) EnabledOrDefault() bool {
	return c.Enabled
}

// EmbeddingModelOrDefault 默认 text-embedding-3-small（1536 维）。
func (c RAGConfig) EmbeddingModelOrDefault() string {
	if m := strings.TrimSpace(c.EmbeddingModel); m != "" {
		return m
	}
	return "text-embedding-3-small"
}

// IndexNameOrDefault 向量索引名。
func (c RAGConfig) IndexNameOrDefault() string {
	if n := strings.TrimSpace(c.IndexName); n != "" {
		return n
	}
	return "rag_chunks"
}

// KBDirOrDefault KB 文档目录。
func (c RAGConfig) KBDirOrDefault() string {
	if d := strings.TrimSpace(c.KBDir); d != "" {
		return d
	}
	return "data/cs-kb"
}

// ChunkSizeOrDefault 切块大小（字符）。
func (c RAGConfig) ChunkSizeOrDefault() int {
	if c.ChunkSize > 0 {
		return c.ChunkSize
	}
	return 800
}

// ChunkOverlapOrDefault 切块重叠（字符）。
func (c RAGConfig) ChunkOverlapOrDefault() int {
	if c.ChunkOverlap > 0 {
		return c.ChunkOverlap
	}
	return 100
}

// TopKOrDefault 检索召回数。
func (c RAGConfig) TopKOrDefault() int {
	if c.TopK > 0 {
		return c.TopK
	}
	return 4
}

// ReindexIntervalOrDefault 周期重建间隔；<=0 表示关闭。
func (c RAGConfig) ReindexIntervalOrDefault() time.Duration {
	if c.ReindexIntervalSeconds <= 0 {
		return 0
	}
	return time.Duration(c.ReindexIntervalSeconds) * time.Second
}

// ChunkDelay 吐字间隔；测试可配 0。
func (c CsAgentConfig) ChunkDelay() time.Duration {
	if c.ChunkDelayMS < 0 {
		return 0
	}
	if c.ChunkDelayMS == 0 && strings.TrimSpace(c.Provider) == "" {
		return 20 * time.Millisecond
	}
	return time.Duration(c.ChunkDelayMS) * time.Millisecond
}

// KeepaliveOrDefault SSE 注释心跳。
func (c CsAgentConfig) KeepaliveOrDefault() time.Duration {
	if c.KeepaliveSeconds <= 0 {
		return 15 * time.Second
	}
	return time.Duration(c.KeepaliveSeconds) * time.Second
}

// RequestTimeout 单次对话超时。
func (c CsAgentConfig) RequestTimeout() time.Duration {
	if c.RequestTimeoutSeconds <= 0 {
		return 120 * time.Second
	}
	return time.Duration(c.RequestTimeoutSeconds) * time.Second
}

// ElasticsearchConfig 交易全文索引（空 URL 表示关闭）。
//
// 索引命名：物理索引 = `<index_prefix>_v1`，对外只认别名 `<index_prefix>`。
// mapping 变更时升版本号并 reindex，别名一次切换，调用方无需改 URL。
type ElasticsearchConfig struct {
	URL            string `mapstructure:"url"`
	Username       string `mapstructure:"username"`
	Password       string `mapstructure:"password"`
	IndexPrefix    string `mapstructure:"index_prefix"`
	TimeoutSeconds int    `mapstructure:"timeout_seconds"`
}

// Enabled 是否配置了 ES。
func (e ElasticsearchConfig) Enabled() bool {
	return strings.TrimSpace(e.URL) != ""
}

// BaseURL 去掉尾斜杠。
func (e ElasticsearchConfig) BaseURL() string {
	return strings.TrimRight(strings.TrimSpace(e.URL), "/")
}

// IndexPrefixOrDefault 索引前缀 / 别名，默认 transactions。
func (e ElasticsearchConfig) IndexPrefixOrDefault() string {
	if p := strings.TrimSpace(e.IndexPrefix); p != "" {
		return p
	}
	return "transactions"
}

// Timeout 单次请求超时，默认 5s。
func (e ElasticsearchConfig) Timeout() time.Duration {
	if e.TimeoutSeconds > 0 {
		return time.Duration(e.TimeoutSeconds) * time.Second
	}
	return 5 * time.Second
}

// CommunityConfig 社区动态。
type CommunityConfig struct {
	AskEveryoneInviteUserIDs []string `mapstructure:"ask_everyone_invite_user_ids"`
}

// 小视频审核模式。
const (
	// ShortVideoReviewRejectUntilManual 默认：入库后一直是 reviewing，只有人工放行才对外可见。
	ShortVideoReviewRejectUntilManual = "reject_until_manual"
	// ShortVideoReviewAutoAllowLocalOnly 演示模式：读取即放行，仅在 APP_ENV 非正式时生效。
	ShortVideoReviewAutoAllowLocalOnly = "auto_allow_local_only"
)

// ShortVideoConfig 小视频。
type ShortVideoConfig struct {
	ReviewMode string `mapstructure:"review_mode"`
}

// ReviewModeOrDefault 审核模式，未配置回落 reject_until_manual。
func (c ShortVideoConfig) ReviewModeOrDefault() string {
	mode := strings.ToLower(strings.TrimSpace(c.ReviewMode))
	if mode == "" {
		return ShortVideoReviewRejectUntilManual
	}
	return mode
}

// ShortVideoAutoAllowUnreviewed 是否允许「未过审即刻可见」的演示模式。
// 只在显式配置 auto_allow_local_only 且 APP_ENV 非正式时成立；正式环境永远拒绝。
func (c ShortVideoConfig) ShortVideoAutoAllowUnreviewed(appEnv string) bool {
	return c.ReviewModeOrDefault() == ShortVideoReviewAutoAllowLocalOnly && IsLabAppEnv(appEnv)
}

// ServerConfig HTTP 服务配置。
type ServerConfig struct {
	Host string `mapstructure:"host"`
	Port int    `mapstructure:"port"`
	Mode string `mapstructure:"mode"`
}

// GRPCConfig gRPC 服务配置（与 HTTP 同进程双端口）。
type GRPCConfig struct {
	Enabled bool `mapstructure:"enabled"`
	Port    int  `mapstructure:"port"`
	// InternalToken 内部服务调用凭证：带上它的请求跳过用户鉴权（catalog/order 互调）。
	// 留空 = 不启用内部放行，此时跨服务调用会被当成未登录拒绝。
	InternalToken string `mapstructure:"internal_token"`
}

// DatabaseConfig PostgreSQL 连接配置。
type DatabaseConfig struct {
	Host                   string `mapstructure:"host"`
	Port                   int    `mapstructure:"port"`
	User                   string `mapstructure:"user"`
	Password               string `mapstructure:"password"`
	DBName                 string `mapstructure:"dbname"`
	SSLMode                string `mapstructure:"sslmode"`
	MaxOpenConns           int    `mapstructure:"max_open_conns"`
	MaxIdleConns           int    `mapstructure:"max_idle_conns"`
	ConnMaxLifetimeMinutes int    `mapstructure:"conn_max_lifetime_minutes"`
	// AutoMigrate 是否允许进程启动期执行 DDL（GORM 建表 + 内嵌补建 SQL）。
	// 默认 false；正式环境与 lan 由 enforceSchemaPolicy 强制置 false，DDL 归发布流程。
	AutoMigrate bool `mapstructure:"auto_migrate"`
	// SchemaVersionCheck 启动期比对 schema_migrations 与 migrations/ 目录版本，落后即拒绝启动。
	SchemaVersionCheck bool `mapstructure:"schema_version_check"`
	// MigrationsDir migrations 目录（容器内需指向镜像里的 /app/migrations）。
	MigrationsDir string `mapstructure:"migrations_dir"`
}

// RedisConfig Redis 连接配置。
type RedisConfig struct {
	Addr     string `mapstructure:"addr"`
	Password string `mapstructure:"password"`
	DB       int    `mapstructure:"db"`
}

// JWTConfig JWT 签发配置。
//
// 默认 access token 30 分钟（可用 expire_minutes 覆盖；expire_hours 仅保留旧配置兼容）。
// previous_secrets 用于密钥轮换：新 token 用当前 secret + key_id 签发，旧 secret 仍可验签。
type JWTConfig struct {
	Secret          string   `mapstructure:"secret"`
	ExpireHours     int      `mapstructure:"expire_hours"`
	ExpireMinutes   int      `mapstructure:"expire_minutes"`
	Issuer          string   `mapstructure:"issuer"`
	Audience        string   `mapstructure:"audience"`
	KeyID           string   `mapstructure:"key_id"`
	PreviousSecrets []string `mapstructure:"previous_secrets"`
}

// IssuerOrDefault 返回 iss；未配置时用稳定默认值。
func (j JWTConfig) IssuerOrDefault() string {
	if v := strings.TrimSpace(j.Issuer); v != "" {
		return v
	}
	return "wys-api"
}

// AudienceOrDefault 返回 aud；未配置时用稳定默认值。
func (j JWTConfig) AudienceOrDefault() string {
	if v := strings.TrimSpace(j.Audience); v != "" {
		return v
	}
	return "wys-client"
}

// KeyIDOrDefault 返回当前签名密钥的 kid。
func (j JWTConfig) KeyIDOrDefault() string {
	if v := strings.TrimSpace(j.KeyID); v != "" {
		return v
	}
	return "v1"
}

// AuthProviderLocal / AuthProviderSupabase 认证后端切换（见 docs/local-auth-postgres.md）。
const (
	AuthProviderLocal    = "local"
	AuthProviderSupabase = "supabase"
)

// AuthConfig 单设备登录等认证策略配置。
type AuthConfig struct {
	// Provider: local（本机 Postgres Auth）| supabase（Cloud GoTrue）；空则按 supabase 兼容旧行为。
	Provider                string   `mapstructure:"provider"`
	SessionTTLHours         int      `mapstructure:"session_ttl_hours"`
	SessionWhitelistUserIDs []string `mapstructure:"session_whitelist_user_ids"`
	SessionWhitelistEmails  []string `mapstructure:"session_whitelist_emails"`
	DevTestPhone            string   `mapstructure:"dev_test_phone"`
	DevTestOTP              string   `mapstructure:"dev_test_otp"`
	DevTestPassword         string   `mapstructure:"dev_test_password"`
	// AllowInsecureHTTP 仅用于明确知道链路由内网明文承载时关闭 HTTPS 强制校验。
	AllowInsecureHTTP bool `mapstructure:"allow_insecure_http"`
	// EmailVerifyTTLHours 邮箱验证/找回密码 token 有效期，默认 24 小时。
	EmailVerifyTTLHours int `mapstructure:"email_verify_ttl_hours"`
	// RateLimitDisabled 仅用于测试/压测环境关闭认证限流。
	RateLimitDisabled bool `mapstructure:"rate_limit_disabled"`
}

// EmailVerifyTTL 返回邮箱 token 有效期。
func (a AuthConfig) EmailVerifyTTL() time.Duration {
	if a.EmailVerifyTTLHours <= 0 {
		return 24 * time.Hour
	}
	return time.Duration(a.EmailVerifyTTLHours) * time.Hour
}

// RequireHTTPSFor 正式环境默认 true；非正式环境 false。
func (a AuthConfig) RequireHTTPSFor(appEnv string) bool {
	if a.AllowInsecureHTTP {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(appEnv)) {
	case "prod", "production":
		return true
	default:
		return false
	}
}

// ProviderName 归一化认证后端名称。
func (a AuthConfig) ProviderName() string {
	switch strings.ToLower(strings.TrimSpace(a.Provider)) {
	case AuthProviderLocal:
		return AuthProviderLocal
	default:
		return AuthProviderSupabase
	}
}

// IsLocalProvider 是否使用本机 Auth + Postgres 业务库。
func (a AuthConfig) IsLocalProvider() bool {
	return a.ProviderName() == AuthProviderLocal
}

// SessionTTL 返回 Redis device session 有效期；0 表示永不过期（仅 logout / 互踢删除）。
func (a AuthConfig) SessionTTL() time.Duration {
	if a.SessionTTLHours <= 0 {
		return 0
	}
	return time.Duration(a.SessionTTLHours) * time.Hour
}

// IsSessionExempt 账号是否在单设备 session 白名单（可多设备同时在线）。
// 仅认显式白名单；测试号多端见 [DevTestSessionExempt]。
func (a AuthConfig) IsSessionExempt(userID, email string) bool {
	userID = strings.TrimSpace(userID)
	if userID != "" {
		for _, id := range a.SessionWhitelistUserIDs {
			if strings.TrimSpace(id) == userID {
				return true
			}
		}
	}
	normalizedEmail := strings.ToLower(strings.TrimSpace(email))
	if normalizedEmail != "" {
		for _, item := range a.SessionWhitelistEmails {
			if strings.ToLower(strings.TrimSpace(item)) == normalizedEmail {
				return true
			}
		}
	}
	return false
}

// DevTestSessionExempt 测试 OTP 账号是否允许多端（须非 prod APP_ENV + 已配 DevTest*）。
func (a AuthConfig) DevTestSessionExempt(appEnv, email string) bool {
	if !a.DevBypassEnabled(appEnv) {
		return false
	}
	return a.IsDevTestEmail(email)
}

// IsDevTestEmail 是否为测试 OTP 账号邮箱（与 LocalAuth VerifyPhoneOTP 一致）。
func (a AuthConfig) IsDevTestEmail(email string) bool {
	email = strings.ToLower(strings.TrimSpace(email))
	const suffix = "@dev.test.local"
	if !strings.HasSuffix(email, suffix) {
		return false
	}
	local := strings.TrimSuffix(email, suffix)
	return a.IsDevTestPhone(local)
}

// IsLabAppEnv APP_ENV 是否为联调/开发类（非正式）。与 gin server.mode、二进制 debug/release 无关。
func IsLabAppEnv(appEnv string) bool {
	switch strings.ToLower(strings.TrimSpace(appEnv)) {
	case "prod", "production":
		return false
	default:
		return true
	}
}

// NoDDLAppEnv 该 APP_ENV 是否禁止进程启动期执行 DDL（parity-p0-1）。
// prod/production 是硬要求；lan 跑在 compose 里，DDL 交一次性 migrate 服务，
// 多实例同时建表会撞 DDL 锁与 42701（重复列）。
func NoDDLAppEnv(appEnv string) bool {
	switch strings.ToLower(strings.TrimSpace(appEnv)) {
	case "prod", "production", "lan":
		return true
	default:
		return false
	}
}

// IsDevMode 兼容旧名：按 APP_ENV 判断是否非正式环境（勿传 server.mode）。
func IsDevMode(appEnv string) bool {
	return IsLabAppEnv(appEnv)
}

// IsDevTestPhone 是否为配置的测试手机号（仅比较数字部分）。
// DevTestPhone 支持逗号分隔多个号，例如 "13400000000,13400000001"。
func (a AuthConfig) IsDevTestPhone(phone string) bool {
	digits := NormalizePhoneDigits(phone)
	if digits == "" {
		return false
	}
	for _, configured := range a.DevTestPhones() {
		if digits == configured {
			return true
		}
	}
	return false
}

// DevTestPhones 解析配置的测试手机号列表（已规范化为 11 位数字）。
func (a AuthConfig) DevTestPhones() []string {
	raw := strings.TrimSpace(a.DevTestPhone)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	seen := map[string]struct{}{}
	for _, part := range parts {
		digits := NormalizePhoneDigits(part)
		if digits == "" {
			continue
		}
		if _, ok := seen[digits]; ok {
			continue
		}
		seen[digits] = struct{}{}
		out = append(out, digits)
	}
	return out
}

// DevBypassEnabled 是否启用测试手机号 OTP bypass（看 APP_ENV，不看 server.mode）。
func (a AuthConfig) DevBypassEnabled(appEnv string) bool {
	return IsLabAppEnv(appEnv) &&
		len(a.DevTestPhones()) > 0 &&
		strings.TrimSpace(a.DevTestOTP) != ""
}

// DevTestDisplayName 测试号默认展示名（方便双端 IM 区分）。
func DevTestDisplayName(digits string) string {
	switch NormalizePhoneDigits(digits) {
	case "13400000000":
		return "测试甲"
	case "13400000001":
		return "测试乙"
	case "13400000002":
		return "测试丙"
	case "13400000003":
		return "测试丁"
	case "13400000004":
		return "测试戊"
	default:
		d := NormalizePhoneDigits(digits)
		if len(d) >= 4 {
			return "用户" + d[len(d)-4:]
		}
		return "测试用户"
	}
}

// DevTestAvatarURL 测试号固定 http 头像（可同步融云 portraitUri）。
func DevTestAvatarURL(digits string) string {
	d := NormalizePhoneDigits(digits)
	if d == "" {
		d = "im"
	}
	return "https://picsum.photos/seed/im_" + d + "/200/200"
}

// DevTestPasswordOrDefault 返回 Admin 创建测试用户用的内部密码。
func (a AuthConfig) DevTestPasswordOrDefault() string {
	if pwd := strings.TrimSpace(a.DevTestPassword); pwd != "" {
		return pwd
	}
	return "dev-test-phone-secret"
}

// NormalizePhoneDigits 规范化手机号为大陆 11 位数字。
func NormalizePhoneDigits(phone string) string {
	digits := strings.ReplaceAll(strings.TrimSpace(phone), " ", "")
	if strings.HasPrefix(digits, "+86") {
		digits = digits[3:]
	} else if strings.HasPrefix(digits, "86") && len(digits) == 13 {
		digits = digits[2:]
	}
	return digits
}

// ToE164China 格式化为 Supabase 要求的 E.164（+86 前缀）。
func ToE164China(phone string) string {
	return "+86" + NormalizePhoneDigits(phone)
}

// DevPhoneEmail 测试手机号映射邮箱（仅 dev bypass 使用）。
func DevPhoneEmail(digits string) string {
	return NormalizePhoneDigits(digits) + "@dev.test.local"
}

// SupabaseConfig Supabase 连接配置（与 Flutter my_ai_project 共用同一 Project）。
type SupabaseConfig struct {
	URL            string `mapstructure:"url"`
	AnonKey        string `mapstructure:"anon_key"`
	ServiceRoleKey string `mapstructure:"service_role_key"`
}

// Enabled 是否已配置 Supabase（用于启用 profile / transactions 路由）。
func (s SupabaseConfig) Enabled() bool {
	return s.URL != "" && s.AnonKey != ""
}

// DBKey 返回访问 PostgREST 的 API Key（优先 service_role）。
func (s SupabaseConfig) DBKey() string {
	if s.ServiceRoleKey != "" {
		return s.ServiceRoleKey
	}
	return s.AnonKey
}

// LogConfig 日志输出配置。
type LogConfig struct {
	Level      string `mapstructure:"level"`
	File       string `mapstructure:"file"`
	MaxSize    int    `mapstructure:"max_size"`
	MaxBackups int    `mapstructure:"max_backups"`
	MaxAge     int    `mapstructure:"max_age"`
	Compress   bool   `mapstructure:"compress"`
}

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
type QueueRoute struct {
	Key        string
	Name       string
	Prefetch   int
	MaxRetries int
	DLX        string
	DLQ        string
}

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
type QueuePubSubConfig struct {
	Channel string `mapstructure:"channel"`
}

// RabbitMQURL 返回 AMQP URL。
func (q QueueConfig) RabbitMQURL() string {
	if u := strings.TrimSpace(q.RabbitMQ.URL); u != "" {
		return u
	}
	return "amqp://guest:guest@localhost:5672/"
}

// RabbitMQQueue 返回任务队列名。
func (q QueueConfig) RabbitMQQueue() string {
	if n := strings.TrimSpace(q.RabbitMQ.Queue); n != "" {
		return n
	}
	return "my_go_study.tasks"
}

// Prefetch 返回消费者 QoS prefetch（原 asynq concurrency 语义）。
func (q QueueConfig) Prefetch() int {
	if q.RabbitMQ.Prefetch <= 0 {
		return 10
	}
	return q.RabbitMQ.Prefetch
}

// DeadLetterExchange 返回死信交换机名（默认 <queue>.dlx）。
func (q QueueConfig) DeadLetterExchange() string {
	if n := strings.TrimSpace(q.RabbitMQ.DLX); n != "" {
		return n
	}
	return q.RabbitMQQueue() + ".dlx"
}

// DeadLetterQueue 返回死信队列名（默认 <queue>.dlq）。
func (q QueueConfig) DeadLetterQueue() string {
	if n := strings.TrimSpace(q.RabbitMQ.DLQ); n != "" {
		return n
	}
	return q.RabbitMQQueue() + ".dlq"
}

// MaxRetries 返回单条消息最大尝试次数（含首次），<=0 时取 3。
func (q QueueConfig) MaxRetries() int {
	if q.RabbitMQ.MaxRetries <= 0 {
		return 3
	}
	return q.RabbitMQ.MaxRetries
}

// HandlerTimeout 返回单条消息处理超时，<=0 时取 30s。
func (q QueueConfig) HandlerTimeout() time.Duration {
	if q.RabbitMQ.HandlerTimeoutSeconds <= 0 {
		return 30 * time.Second
	}
	return time.Duration(q.RabbitMQ.HandlerTimeoutSeconds) * time.Second
}

// UsePublisherConfirm 发布侧是否等待 publisher confirm。
func (q QueueConfig) UsePublisherConfirm() bool {
	if q.RabbitMQ.PublisherConfirm == nil {
		return true
	}
	return *q.RabbitMQ.PublisherConfirm
}

// PubSubChannel 返回 Pub/Sub 广播频道名。
func (q QueueConfig) PubSubChannel() string {
	if ch := strings.TrimSpace(q.PubSub.Channel); ch != "" {
		return ch
	}
	return "realtime:fanout"
}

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
func (q QueueConfig) DedupTTL() time.Duration {
	if q.DedupTTLHours <= 0 {
		return 24 * time.Hour
	}
	return time.Duration(q.DedupTTLHours) * time.Hour
}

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
type EmailConfig struct {
	SMTPHost string `mapstructure:"smtp_host"`
	SMTPPort int    `mapstructure:"smtp_port"`
	Username string `mapstructure:"username"`
	Password string `mapstructure:"password"`
	From     string `mapstructure:"from"`
	// BaseURL 拼接邮件里的可点击链接（如 https://app.example.com），留空只输出 token。
	BaseURL string `mapstructure:"base_url"`
}

// Configured 是否配置了真实 SMTP。
func (e EmailConfig) Configured() bool { return strings.TrimSpace(e.SMTPHost) != "" }

// MallSplitConfig 商品 / 订单拆分开关。
//
// Mode 取值：
//   - monolith（默认）：api 直连 mall.Service，gRPC 入口只用于并行验证；
//   - catalog_remote：商品读路径走 catalog gRPC client；
//   - full：商品与订单读写都走 gRPC（库存预留表生效）。
//
// 回滚方式：把 mode 改回 monolith 并重启，无需回滚数据。
type MallSplitConfig struct {
	Mode           string `mapstructure:"mode"`
	CatalogAddr    string `mapstructure:"catalog_addr"`
	OrderAddr      string `mapstructure:"order_addr"`
	TimeoutMS      int    `mapstructure:"timeout_ms"`
	ReserveTTLSecs int    `mapstructure:"reserve_ttl_seconds"`
}

const (
	MallSplitMonolith      = "monolith"
	MallSplitCatalogRemote = "catalog_remote"
	MallSplitFull          = "full"
)

// NormalizedMode 未配置或非法值一律回落 monolith（安全默认）。
func (c MallSplitConfig) NormalizedMode() string {
	switch strings.ToLower(strings.TrimSpace(c.Mode)) {
	case MallSplitCatalogRemote:
		return MallSplitCatalogRemote
	case MallSplitFull:
		return MallSplitFull
	default:
		return MallSplitMonolith
	}
}

// UseRemoteCatalog 商品读路径是否走远程 catalog。
func (c MallSplitConfig) UseRemoteCatalog() bool {
	return c.NormalizedMode() != MallSplitMonolith
}

// UseRemoteOrder 订单写路径是否走远程 order 服务。
func (c MallSplitConfig) UseRemoteOrder() bool {
	return c.NormalizedMode() == MallSplitFull
}

// Timeout 单次 RPC 超时，默认 800ms：下单链路宁可快速失败，也不吃长尾。
func (c MallSplitConfig) Timeout() time.Duration {
	if c.TimeoutMS > 0 {
		return time.Duration(c.TimeoutMS) * time.Millisecond
	}
	return 800 * time.Millisecond
}

// ReserveTTL 库存预留有效期，默认 15 分钟（与订单支付超时对齐）。
func (c MallSplitConfig) ReserveTTL() time.Duration {
	if c.ReserveTTLSecs > 0 {
		return time.Duration(c.ReserveTTLSecs) * time.Second
	}
	return 15 * time.Minute
}

// SMTPAddr 返回 host:port（port<=0 取 587，即 submission 端口）。
func (e EmailConfig) SMTPAddr() string {
	port := e.SMTPPort
	if port <= 0 {
		port = 587
	}
	return fmt.Sprintf("%s:%d", strings.TrimSpace(e.SMTPHost), port)
}

// FromAddr 返回发件人；未配 from 时用 username。
func (e EmailConfig) FromAddr() string {
	if f := strings.TrimSpace(e.From); f != "" {
		return f
	}
	return strings.TrimSpace(e.Username)
}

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
type PaymentJobsConfig struct {
	Enabled              bool `mapstructure:"enabled"`
	QueryIntervalMinutes int  `mapstructure:"query_interval_minutes"`
	PendingStaleMinutes  int  `mapstructure:"pending_stale_minutes"`
	QueryBatch           int  `mapstructure:"query_batch"`
	ReconcileEnabled     bool `mapstructure:"reconcile_enabled"`
	ReconcileHour        int  `mapstructure:"reconcile_hour"`
}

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
type HourlyNotifyActionConfig struct {
	Type   string         `mapstructure:"type"`
	Route  string         `mapstructure:"route"`
	Params map[string]any `mapstructure:"params"`
	URL    string         `mapstructure:"url"`
}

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
func (h HourlyNotifyConfig) ExpiresMinutesOrDefault() int {
	if h.ExpiresMinutes <= 0 {
		return 120
	}
	return h.ExpiresMinutes
}

// CronSpec 返回 Cron 表达式。
func (h HourlyNotifyConfig) CronSpec() string {
	if spec := strings.TrimSpace(h.Cron); spec != "" {
		return spec
	}
	return "0 10-19 * * *"
}

// RealtimeConfig WebSocket Realtime 网关配置。
type RealtimeConfig struct {
	WsPath                string `mapstructure:"ws_path"`
	TicketTTLSeconds      int    `mapstructure:"ticket_ttl_seconds"`
	HeartbeatIntervalSec  int    `mapstructure:"heartbeat_interval_seconds"`
	MaxConnectionsPerUser int    `mapstructure:"max_connections_per_user"`
	EventRetention        int    `mapstructure:"event_retention"`
	PublicWSHost          string `mapstructure:"public_ws_host"`
}

// TicketTTL 返回 ticket 有效期。
func (r RealtimeConfig) TicketTTL() time.Duration {
	if r.TicketTTLSeconds <= 0 {
		return 120 * time.Second
	}
	return time.Duration(r.TicketTTLSeconds) * time.Second
}

// WSURL 构建 WebSocket 连接地址（供 ticket 接口返回）。
func (r RealtimeConfig) WSURL(httpPort int) string {
	path := r.WsPath
	if path == "" {
		path = "/realtime/v1/connect"
	}
	host := r.PublicWSHost
	if host == "" {
		host = "127.0.0.1"
	}
	return fmt.Sprintf("ws://%s:%d%s", host, httpPort, path)
}

// SSEProviderMock / SSEProviderOpenAICompatible Provider 开关。
const (
	SSEProviderMock             = "mock"
	SSEProviderOpenAICompatible = "openai_compatible"
)

// SSEConfig AI 小石头 HTTP SSE 生成流配置。
type SSEConfig struct {
	Enabled                   bool   `mapstructure:"enabled"`
	Provider                  string `mapstructure:"provider"` // mock | openai_compatible
	MaxPromptBytes            int    `mapstructure:"max_prompt_bytes"`
	MaxTokens                 int    `mapstructure:"max_tokens"`
	KeepaliveSeconds          int    `mapstructure:"keepalive_seconds"`
	RequestTimeoutSeconds     int    `mapstructure:"request_timeout_seconds"`
	RateLimitPerUserPerMinute int    `mapstructure:"rate_limit_per_user_per_minute"`
	ConversationTTLSeconds    int    `mapstructure:"conversation_ttl_seconds"`
	MaxTurns                  int    `mapstructure:"max_turns"`
	// MaxInflight 全局在途流上限（所有用户合计），<=0 取 32。
	MaxInflight int `mapstructure:"max_inflight"`
	// MaxInflightPerUser 单用户在途流上限，<=0 取 1。
	MaxInflightPerUser int `mapstructure:"max_inflight_per_user"`
	// GateWaitMillis 抢闸门最长等待毫秒数，<=0 取 200；超时即 429。
	GateWaitMillis int             `mapstructure:"gate_wait_millis"`
	OpenAI         SSEOpenAIConfig `mapstructure:"openai"`
}

// SSEOpenAIConfig OpenAI 兼容上游（密钥优先环境变量）。
type SSEOpenAIConfig struct {
	BaseURL string `mapstructure:"base_url"`
	Model   string `mapstructure:"model"`
	APIKey  string `mapstructure:"api_key"` // 建议仅 env：SSE_OPENAI_API_KEY
}

// ProviderName 归一化 Provider。
func (s SSEConfig) ProviderName() string {
	switch strings.ToLower(strings.TrimSpace(s.Provider)) {
	case SSEProviderOpenAICompatible:
		return SSEProviderOpenAICompatible
	default:
		return SSEProviderMock
	}
}

// ConversationTTL 停留会话滑动 TTL。
func (s SSEConfig) ConversationTTL() time.Duration {
	if s.ConversationTTLSeconds <= 0 {
		return 30 * time.Minute
	}
	return time.Duration(s.ConversationTTLSeconds) * time.Second
}

// MaxTurnsOrDefault 上下文最大轮数。
func (s SSEConfig) MaxTurnsOrDefault() int {
	if s.MaxTurns <= 0 {
		return 10
	}
	return s.MaxTurns
}

// MaxPromptBytesOrDefault prompt 字节上限。
func (s SSEConfig) MaxPromptBytesOrDefault() int {
	if s.MaxPromptBytes <= 0 {
		return 8192
	}
	return s.MaxPromptBytes
}

// MaxTokensOrDefault 生成 token 上限。
func (s SSEConfig) MaxTokensOrDefault() int {
	if s.MaxTokens <= 0 {
		return 2048
	}
	return s.MaxTokens
}

// KeepaliveOrDefault keepalive 注释帧间隔。
func (s SSEConfig) KeepaliveOrDefault() time.Duration {
	if s.KeepaliveSeconds <= 0 {
		return 15 * time.Second
	}
	return time.Duration(s.KeepaliveSeconds) * time.Second
}

// RequestTimeout 单次生成超时。
func (s SSEConfig) RequestTimeout() time.Duration {
	if s.RequestTimeoutSeconds <= 0 {
		return 120 * time.Second
	}
	return time.Duration(s.RequestTimeoutSeconds) * time.Second
}

// MaxInflightOrDefault 全局在途流上限。
func (s SSEConfig) MaxInflightOrDefault() int {
	if s.MaxInflight <= 0 {
		return 32
	}
	return s.MaxInflight
}

// MaxInflightPerUserOrDefault 单用户在途流上限。
func (s SSEConfig) MaxInflightPerUserOrDefault() int {
	if s.MaxInflightPerUser <= 0 {
		return 1
	}
	return s.MaxInflightPerUser
}

// GateWait 抢闸门最长等待时间。
func (s SSEConfig) GateWait() time.Duration {
	if s.GateWaitMillis <= 0 {
		return 200 * time.Millisecond
	}
	return time.Duration(s.GateWaitMillis) * time.Millisecond
}

// normalizeAppEnv 把 APP_ENV 收敛到覆盖文件名口径（小写 + 去空白）：
//   - 别名 production -> prod（IsLabAppEnv/NoDDLAppEnv 同时认两个名字，文件只有 config.prod.yaml）；
//   - 其余名字原样保留。
//
// 归一化后 cfg.AppEnv 与合并用的 config.<env>.yaml 一一对应，杜绝「语义认 production、
// 文件只认 prod」导致的静默回退 debug 基础配置。
func normalizeAppEnv(env string) string {
	e := strings.ToLower(strings.TrimSpace(env))
	if e == "production" {
		return "prod"
	}
	return e
}

// knownLabAppEnv 无覆盖文件时仍允许回退基础配置的已知联调/开发环境（既有 P0-1 行为）。
// 其余环境（正式环境、拼错的名字、未知名字）缺覆盖文件一律拒绝启动，
// 绝不静默以 debug / sslmode=disable 的 configs/config.yaml 运行。
func knownLabAppEnv(env string) bool {
	switch env {
	case "dev", "development", "lan", "local", "test", "staging":
		return true
	default:
		return false
	}
}

// Load 读取配置文件并解析为 Config。
// configPath 传 configs 目录路径，env 传 dev/prod 等环境名。
func Load(configPath, env string) (*Config, error) {
	env = normalizeAppEnv(env)
	v := viper.New()
	v.AddConfigPath(configPath)
	v.SetConfigName("config")
	v.SetConfigType("yaml")

	if err := v.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("读取基础配置失败: %w", err)
	}

	if env != "" {
		v.SetConfigName("config." + env)
		if err := v.MergeInConfig(); err != nil {
			var nfErr viper.ConfigFileNotFoundError
			if !errors.As(err, &nfErr) {
				return nil, fmt.Errorf("读取环境配置 config.%s.yaml 失败: %w", env, err)
			}
			if !knownLabAppEnv(env) {
				return nil, fmt.Errorf("APP_ENV=%q 缺少环境覆盖文件 configs/config.%s.yaml：拒绝以基础 config.yaml（debug / sslmode=disable）启动", env, env)
			}
			// 已知联调环境无覆盖文件时回退基础配置（P0-1：staging 等曾因此起不来）。
			log.Printf("[config] APP_ENV=%q 无 configs/config.%s.yaml，使用基础 configs/config.yaml", env, env)
		}
	}

	// 启动期 DDL 闸门默认值（parity-p0-1）：viper 布尔零值是 false，「没配」不能读成「不校验版本」。
	v.SetDefault("database.auto_migrate", false)
	v.SetDefault("database.schema_version_check", true)
	v.SetDefault("database.migrations_dir", "migrations")

	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	// 常用环境变量映射
	_ = v.BindEnv("server.host", "SERVER_HOST")
	_ = v.BindEnv("server.port", "SERVER_PORT")
	_ = v.BindEnv("grpc.enabled", "GRPC_ENABLED")
	_ = v.BindEnv("grpc.port", "GRPC_PORT")
	_ = v.BindEnv("database.host", "DATABASE_HOST")
	_ = v.BindEnv("database.port", "DATABASE_PORT")
	_ = v.BindEnv("database.user", "DATABASE_USER")
	_ = v.BindEnv("database.password", "DATABASE_PASSWORD")
	_ = v.BindEnv("database.dbname", "DATABASE_DBNAME")
	_ = v.BindEnv("database.auto_migrate", "DATABASE_AUTO_MIGRATE")
	_ = v.BindEnv("database.schema_version_check", "DATABASE_SCHEMA_VERSION_CHECK")
	_ = v.BindEnv("database.migrations_dir", "DATABASE_MIGRATIONS_DIR")
	_ = v.BindEnv("redis.addr", "REDIS_ADDR")
	_ = v.BindEnv("redis.password", "REDIS_PASSWORD")
	_ = v.BindEnv("jwt.secret", "JWT_SECRET")
	_ = v.BindEnv("supabase.url", "SUPABASE_URL")
	_ = v.BindEnv("supabase.anon_key", "SUPABASE_ANON_KEY", "SUPABASE_KEY")
	_ = v.BindEnv("supabase.service_role_key", "SUPABASE_SERVICE_ROLE_KEY")
	_ = v.BindEnv("auth.provider", "AUTH_PROVIDER")
	_ = v.BindEnv("auth.session_ttl_hours", "AUTH_SESSION_TTL_HOURS")
	_ = v.BindEnv("auth.session_whitelist_user_ids", "AUTH_SESSION_WHITELIST_USER_IDS")
	_ = v.BindEnv("auth.session_whitelist_emails", "AUTH_SESSION_WHITELIST_EMAILS")
	_ = v.BindEnv("auth.dev_test_phone", "AUTH_DEV_TEST_PHONE")
	_ = v.BindEnv("auth.dev_test_otp", "AUTH_DEV_TEST_OTP")
	_ = v.BindEnv("auth.dev_test_password", "AUTH_DEV_TEST_PASSWORD")
	_ = v.BindEnv("queue.enabled", "QUEUE_ENABLED")
	_ = v.BindEnv("queue.push_async", "QUEUE_PUSH_ASYNC")
	_ = v.BindEnv("queue.rabbitmq.url", "RABBITMQ_URL")
	_ = v.BindEnv("queue.rabbitmq.queue", "RABBITMQ_QUEUE")
	_ = v.BindEnv("queue.rabbitmq.prefetch", "RABBITMQ_PREFETCH")
	_ = v.BindEnv("queue.rabbitmq.dlx", "RABBITMQ_DLX")
	_ = v.BindEnv("queue.rabbitmq.dlq", "RABBITMQ_DLQ")
	_ = v.BindEnv("queue.rabbitmq.max_retries", "RABBITMQ_MAX_RETRIES")
	_ = v.BindEnv("queue.rabbitmq.handler_timeout_seconds", "RABBITMQ_HANDLER_TIMEOUT_SECONDS")
	_ = v.BindEnv("queue.rabbitmq.publisher_confirm", "RABBITMQ_PUBLISHER_CONFIRM")
	_ = v.BindEnv("queue.pubsub.channel", "QUEUE_PUBSUB_CHANNEL")
	_ = v.BindEnv("elasticsearch.url", "ELASTICSEARCH_URL")
	_ = v.BindEnv("scheduler.enabled", "SCHEDULER_ENABLED")
	_ = v.BindEnv("scheduler.hourly_notify.enabled", "SCHEDULER_HOURLY_NOTIFY_ENABLED")
	_ = v.BindEnv("realtime.public_ws_host", "REALTIME_PUBLIC_WS_HOST")
	_ = v.BindEnv("sse.enabled", "SSE_ENABLED")
	_ = v.BindEnv("sse.provider", "SSE_PROVIDER")
	_ = v.BindEnv("sse.max_prompt_bytes", "SSE_MAX_PROMPT_BYTES")
	_ = v.BindEnv("sse.max_tokens", "SSE_MAX_TOKENS")
	_ = v.BindEnv("sse.keepalive_seconds", "SSE_KEEPALIVE_SECONDS")
	_ = v.BindEnv("sse.request_timeout_seconds", "SSE_REQUEST_TIMEOUT_SECONDS")
	_ = v.BindEnv("sse.rate_limit_per_user_per_minute", "SSE_RATE_LIMIT_PER_USER_PER_MINUTE")
	_ = v.BindEnv("sse.conversation_ttl_seconds", "SSE_CONVERSATION_TTL_SECONDS")
	_ = v.BindEnv("sse.max_turns", "SSE_MAX_TURNS")
	_ = v.BindEnv("sse.openai.base_url", "SSE_OPENAI_BASE_URL")
	_ = v.BindEnv("sse.openai.model", "SSE_OPENAI_MODEL")
	_ = v.BindEnv("sse.openai.api_key", "SSE_OPENAI_API_KEY")
	_ = v.BindEnv("cs_agent.enabled", "CS_AGENT_ENABLED")
	_ = v.BindEnv("cs_agent.provider", "CS_AGENT_PROVIDER")
	_ = v.BindEnv("cs_agent.chunk_delay_ms", "CS_AGENT_CHUNK_DELAY_MS")
	_ = v.BindEnv("cs_agent.model", "CS_AGENT_MODEL")
	_ = v.BindEnv("rag.enabled", "RAG_ENABLED")
	_ = v.BindEnv("rag.embedding_base_url", "RAG_EMBEDDING_BASE_URL")
	_ = v.BindEnv("rag.embedding_api_key", "RAG_EMBEDDING_API_KEY")
	_ = v.BindEnv("rag.embedding_model", "RAG_EMBEDDING_MODEL")
	_ = v.BindEnv("rag.index_name", "RAG_INDEX_NAME")
	_ = v.BindEnv("rag.kb_dir", "RAG_KB_DIR")
	_ = v.BindEnv("rag.chunk_size", "RAG_CHUNK_SIZE")
	_ = v.BindEnv("rag.chunk_overlap", "RAG_CHUNK_OVERLAP")
	_ = v.BindEnv("rag.top_k", "RAG_TOP_K")
	_ = v.BindEnv("rag.reindex_interval_seconds", "RAG_REINDEX_INTERVAL_SECONDS")
	_ = v.BindEnv("community.ask_everyone_invite_user_ids", "COMMUNITY_ASK_EVERYONE_INVITE_USER_IDS")
	_ = v.BindEnv("third_party.wechat_app_id", "WECHAT_APP_ID")
	_ = v.BindEnv("third_party.wechat_app_secret", "WECHAT_APP_SECRET")
	_ = v.BindEnv("third_party.wechat_mch_id", "WECHAT_MCH_ID")
	_ = v.BindEnv("third_party.wechat_mch_api_key", "WECHAT_MCH_API_KEY")
	_ = v.BindEnv("third_party.wechat_mch_notify_url", "WECHAT_MCH_NOTIFY_URL")
	_ = v.BindEnv("third_party.alipay_app_id", "ALIPAY_APP_ID")
	_ = v.BindEnv("third_party.alipay_private_key", "ALIPAY_PRIVATE_KEY")
	_ = v.BindEnv("third_party.alipay_public_key", "ALIPAY_PUBLIC_KEY")
	_ = v.BindEnv("third_party.alipay_notify_url", "ALIPAY_NOTIFY_URL")
	_ = v.BindEnv("third_party.wechat_pay_endpoint", "WECHAT_PAY_ENDPOINT")
	_ = v.BindEnv("third_party.alipay_gateway", "ALIPAY_GATEWAY")
	_ = v.BindEnv("third_party.huawei_iap.app_id", "HUAWEI_IAP_APP_ID")
	_ = v.BindEnv("third_party.huawei_iap.issuer_id", "HUAWEI_IAP_ISSUER_ID")
	_ = v.BindEnv("third_party.huawei_iap.key_id", "HUAWEI_IAP_KEY_ID")
	_ = v.BindEnv("third_party.huawei_iap.private_key_pem", "HUAWEI_IAP_PRIVATE_KEY_PEM")
	_ = v.BindEnv("third_party.huawei_iap.subscription_root_url", "HUAWEI_IAP_SUBSCRIPTION_ROOT_URL")
	_ = v.BindEnv("third_party.apple_iap.shared_secret", "APPLE_IAP_SHARED_SECRET")
	_ = v.BindEnv("third_party.apple_iap.bundle_id", "APPLE_IAP_BUNDLE_ID")
	_ = v.BindEnv("third_party.huawei_client_id", "HUAWEI_CLIENT_ID")
	_ = v.BindEnv("third_party.huawei_client_secret", "HUAWEI_CLIENT_SECRET")
	_ = v.BindEnv("third_party.huawei_redirect_uri", "HUAWEI_REDIRECT_URI")
	_ = v.BindEnv("third_party.jpush_app_key", "JPUSH_APP_KEY")
	_ = v.BindEnv("third_party.jpush_master_secret", "JPUSH_MASTER_SECRET")
	_ = v.BindEnv("third_party.jpush_apns_production", "JPUSH_APNS_PRODUCTION")
	_ = v.BindEnv("third_party.rongcloud_app_key", "RONGCLOUD_APP_KEY")
	_ = v.BindEnv("third_party.rongcloud_app_secret", "RONGCLOUD_APP_SECRET")
	_ = v.BindEnv("third_party.rongcloud_api_base_url", "RONGCLOUD_API_BASE_URL")

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("解析配置失败: %w", err)
	}

	// supabase.env / .env / .env.local 作为团队常量与本地覆盖默认值
	if err := applySupabaseDefaults(configPath, &cfg); err != nil {
		return nil, err
	}
	serviceRoleSource, err := applyLocalEnvDefaults(configPath, &cfg)
	if err != nil {
		return nil, err
	}
	cfg.serviceRoleSource = serviceRoleSource
	// 第三方密钥（融云等）只从本机 .env.local（不入库）补，避免 secret 进 git。
	if err := applyLocalThirdPartyDefaults(configPath, &cfg); err != nil {
		return nil, err
	}

	if cfg.JWT.Secret == "" {
		return nil, fmt.Errorf("jwt.secret 不能为空")
	}
	if cfg.Database.ConnMaxLifetimeMinutes <= 0 {
		cfg.Database.ConnMaxLifetimeMinutes = 30
	}
	if cfg.GRPC.Port <= 0 {
		cfg.GRPC.Port = 9090
	}
	// 未显式配置时默认启用（dev/lan 试验）；可用 GRPC_ENABLED=false 关闭。
	if !v.IsSet("grpc.enabled") && os.Getenv("GRPC_ENABLED") == "" {
		cfg.GRPC.Enabled = true
	}
	if cfg.Realtime.WsPath == "" {
		cfg.Realtime.WsPath = "/realtime/v1/connect"
	}
	if cfg.Realtime.TicketTTLSeconds <= 0 {
		cfg.Realtime.TicketTTLSeconds = 120
	}
	if cfg.Realtime.MaxConnectionsPerUser <= 0 {
		cfg.Realtime.MaxConnectionsPerUser = 3
	}
	if cfg.Realtime.EventRetention <= 0 {
		cfg.Realtime.EventRetention = 200
	}
	if strings.TrimSpace(cfg.Queue.RabbitMQ.URL) == "" {
		cfg.Queue.RabbitMQ.URL = "amqp://guest:guest@localhost:5672/"
	}
	if strings.TrimSpace(cfg.Queue.RabbitMQ.Queue) == "" {
		cfg.Queue.RabbitMQ.Queue = "my_go_study.tasks"
	}
	if cfg.Queue.RabbitMQ.Prefetch <= 0 {
		cfg.Queue.RabbitMQ.Prefetch = 10
	}
	if strings.TrimSpace(cfg.Queue.PubSub.Channel) == "" {
		cfg.Queue.PubSub.Channel = "realtime:fanout"
	}
	if strings.TrimSpace(cfg.Scheduler.Timezone) == "" {
		cfg.Scheduler.Timezone = "Asia/Shanghai"
	}
	if strings.TrimSpace(cfg.Scheduler.HourlyNotify.Cron) == "" {
		cfg.Scheduler.HourlyNotify.Cron = "0 10-19 * * *"
	}
	if cfg.Scheduler.HourlyNotify.ExpiresMinutes <= 0 {
		cfg.Scheduler.HourlyNotify.ExpiresMinutes = 120
	}
	if cfg.Scheduler.HourlyNotify.TitleTemplate == "" {
		cfg.Scheduler.HourlyNotify.TitleTemplate = "整点提醒"
	}
	if cfg.Scheduler.HourlyNotify.BodyTemplate == "" {
		cfg.Scheduler.HourlyNotify.BodyTemplate = "现在是 {{hour}}:00，{{message}}"
	}
	if cfg.Scheduler.HourlyNotify.DefaultMessage == "" {
		cfg.Scheduler.HourlyNotify.DefaultMessage = "别错过重要消息"
	}
	if cfg.Scheduler.HourlyNotify.Action.Type == "" {
		cfg.Scheduler.HourlyNotify.Action.Type = "deeplink"
	}
	if cfg.Scheduler.HourlyNotify.Action.Route == "" {
		cfg.Scheduler.HourlyNotify.Action.Route = "/home"
	}
	applySSEDefaults(&cfg)
	cfg.AppEnv = strings.TrimSpace(env)
	applySchemaPolicy(&cfg)
	applyAuthWhitelistEnv(&cfg.Auth, cfg.AppEnv)
	applyCommunityEnv(&cfg.Community)
	applyShortVideoEnv(&cfg.ShortVideo)

	if err := validateSecrets(&cfg); err != nil {
		return nil, err
	}

	return &cfg, nil
}

// applySchemaPolicy 收口「谁能建表」：正式环境与 lan 一律关掉启动期 DDL，
// 不看 yaml——否则改个 APP_ENV 就漏建表路径（parity-p0-1）。
func applySchemaPolicy(cfg *Config) {
	if dir := strings.TrimSpace(cfg.Database.MigrationsDir); dir != "" {
		cfg.Database.MigrationsDir = dir
	} else {
		cfg.Database.MigrationsDir = "migrations"
	}
	if NoDDLAppEnv(cfg.AppEnv) {
		cfg.Database.AutoMigrate = false
	}
}

func applySSEDefaults(cfg *Config) {
	// 未配置时默认启用 mock（与 Spec 一期一致）
	if !cfg.SSE.Enabled && cfg.SSE.Provider == "" && cfg.SSE.MaxPromptBytes == 0 {
		cfg.SSE.Enabled = true
	}
	if strings.TrimSpace(cfg.SSE.Provider) == "" {
		cfg.SSE.Provider = SSEProviderMock
	}
	if cfg.SSE.MaxPromptBytes <= 0 {
		cfg.SSE.MaxPromptBytes = 8192
	}
	if cfg.SSE.MaxTokens <= 0 {
		cfg.SSE.MaxTokens = 2048
	}
	if cfg.SSE.KeepaliveSeconds <= 0 {
		cfg.SSE.KeepaliveSeconds = 15
	}
	if cfg.SSE.RequestTimeoutSeconds <= 0 {
		cfg.SSE.RequestTimeoutSeconds = 120
	}
	if cfg.SSE.RateLimitPerUserPerMinute <= 0 {
		cfg.SSE.RateLimitPerUserPerMinute = 20
	}
	if cfg.SSE.ConversationTTLSeconds <= 0 {
		cfg.SSE.ConversationTTLSeconds = 1800
	}
	if cfg.SSE.MaxTurns <= 0 {
		cfg.SSE.MaxTurns = 10
	}
	if cfg.SSE.MaxInflight <= 0 {
		cfg.SSE.MaxInflight = 32
	}
	if cfg.SSE.MaxInflightPerUser <= 0 {
		cfg.SSE.MaxInflightPerUser = 1
	}
	if cfg.SSE.GateWaitMillis <= 0 {
		cfg.SSE.GateWaitMillis = 200
	}
	if strings.TrimSpace(cfg.SSE.OpenAI.BaseURL) == "" {
		cfg.SSE.OpenAI.BaseURL = "https://api.openai.com/v1"
	}
	if strings.TrimSpace(cfg.SSE.OpenAI.Model) == "" {
		cfg.SSE.OpenAI.Model = "gpt-4o-mini"
	}
	if key := strings.TrimSpace(os.Getenv("SSE_OPENAI_API_KEY")); key != "" {
		cfg.SSE.OpenAI.APIKey = key
	}
}

// ResolveConfigDir 定位 configs 目录（支持从子目录或 IDE 非根目录启动）。
func ResolveConfigDir() string {
	const name = "configs"
	if wd, err := os.Getwd(); err == nil {
		dir := wd
		for {
			candidate := filepath.Join(dir, name)
			if info, err := os.Stat(candidate); err == nil && info.IsDir() {
				return candidate
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	return name
}

// applySupabaseDefaults 从 configs/supabase.env 填充仍为空的 Supabase 配置。
func applySupabaseDefaults(configPath string, cfg *Config) error {
	path := filepath.Join(configPath, "supabase.env")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil
	}

	sv := viper.New()
	sv.SetConfigFile(path)
	sv.SetConfigType("env")
	if err := sv.ReadInConfig(); err != nil {
		return fmt.Errorf("读取 supabase.env 失败: %w", err)
	}
	if cfg.Supabase.URL == "" {
		cfg.Supabase.URL = sv.GetString("SUPABASE_URL")
	}
	if cfg.Supabase.AnonKey == "" {
		cfg.Supabase.AnonKey = sv.GetString("SUPABASE_ANON_KEY")
	}
	return nil
}

// applyLocalEnvDefaults 从 .env / .env.local 补 service_role（先读到的赢）。
// 返回该值的来源文件名，供 prod 校验「service_role 只允许来自 OS env 或 .env.local」。
func applyLocalEnvDefaults(configPath string, cfg *Config) (serviceRoleSource string, err error) {
	root := filepath.Dir(configPath)
	for _, name := range []string{".env", ".env.local"} {
		path := filepath.Join(root, name)
		if _, err := os.Stat(path); os.IsNotExist(err) {
			continue
		}
		sv := viper.New()
		sv.SetConfigFile(path)
		sv.SetConfigType("env")
		if err := sv.ReadInConfig(); err != nil {
			return "", fmt.Errorf("读取 %s 失败: %w", name, err)
		}
		if cfg.Supabase.ServiceRoleKey == "" {
			cfg.Supabase.ServiceRoleKey = sv.GetString("SUPABASE_SERVICE_ROLE_KEY")
			if cfg.Supabase.ServiceRoleKey != "" {
				serviceRoleSource = name
			}
		}
	}
	return serviceRoleSource, nil
}

// applyLocalThirdPartyDefaults 从 .env.local（不入库）补第三方密钥。
//
// 为什么要单独一个函数：入库的 .env 是团队常量，AppSecret / MasterSecret 这类值一旦
// 进 git 就等于泄露；而 viper 的 BindEnv 只认进程环境变量，读不到 .env.local。
// 所以这里只认 .env.local，且**只在字段为空时填**——OS env 优先级最高。
func applyLocalThirdPartyDefaults(configPath string, cfg *Config) error {
	path := filepath.Join(filepath.Dir(configPath), ".env.local")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return nil
	}
	sv := viper.New()
	sv.SetConfigFile(path)
	sv.SetConfigType("env")
	if err := sv.ReadInConfig(); err != nil {
		return fmt.Errorf("读取 .env.local 失败: %w", err)
	}
	if strings.TrimSpace(cfg.ThirdParty.RongCloudAppKey) == "" {
		cfg.ThirdParty.RongCloudAppKey = strings.TrimSpace(sv.GetString("RONGCLOUD_APP_KEY"))
	}
	if strings.TrimSpace(cfg.ThirdParty.RongCloudAppSecret) == "" {
		cfg.ThirdParty.RongCloudAppSecret = strings.TrimSpace(sv.GetString("RONGCLOUD_APP_SECRET"))
	}
	if strings.TrimSpace(cfg.ThirdParty.RongCloudAPIBaseURL) == "" {
		cfg.ThirdParty.RongCloudAPIBaseURL = strings.TrimSpace(sv.GetString("RONGCLOUD_API_BASE_URL"))
	}
	return nil
}

// applyAuthWhitelistEnv 用逗号分隔的环境变量覆盖 session 白名单（便于生产注入）。
// 仅在非 prod APP_ENV + 已配测试 OTP 时，把测试号邮箱并入白名单（多端联调）。
func applyAuthWhitelistEnv(auth *AuthConfig, appEnv string) {
	if raw := strings.TrimSpace(os.Getenv("AUTH_SESSION_WHITELIST_USER_IDS")); raw != "" {
		auth.SessionWhitelistUserIDs = splitCommaTrimmed(raw)
	}
	if raw := strings.TrimSpace(os.Getenv("AUTH_SESSION_WHITELIST_EMAILS")); raw != "" {
		auth.SessionWhitelistEmails = splitCommaTrimmed(raw)
	}
	if !auth.DevBypassEnabled(appEnv) {
		return
	}
	for _, phone := range auth.DevTestPhones() {
		email := phone + "@dev.test.local"
		found := false
		for _, item := range auth.SessionWhitelistEmails {
			if strings.EqualFold(strings.TrimSpace(item), email) {
				found = true
				break
			}
		}
		if !found {
			auth.SessionWhitelistEmails = append(auth.SessionWhitelistEmails, email)
		}
	}
}

func applyCommunityEnv(c *CommunityConfig) {
	if raw := strings.TrimSpace(os.Getenv("COMMUNITY_ASK_EVERYONE_INVITE_USER_IDS")); raw != "" {
		c.AskEveryoneInviteUserIDs = splitCommaTrimmed(raw)
	}
}

func applyShortVideoEnv(c *ShortVideoConfig) {
	if raw := strings.TrimSpace(os.Getenv("SHORT_VIDEO_REVIEW_MODE")); raw != "" {
		c.ReviewMode = raw
	}
}

func splitCommaTrimmed(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// DSN 生成 PostgreSQL 连接字符串。
func (d DatabaseConfig) DSN() string {
	return fmt.Sprintf(
		"host=%s port=%d user=%s password=%s dbname=%s sslmode=%s TimeZone=Asia/Shanghai",
		d.Host, d.Port, d.User, d.Password, d.DBName, d.SSLMode,
	)
}

// ConnMaxLifetime 返回连接最大生命周期。
func (d DatabaseConfig) ConnMaxLifetime() time.Duration {
	return time.Duration(d.ConnMaxLifetimeMinutes) * time.Minute
}

// JWTExpire 返回 access token 过期时长。
// 优先级：expire_minutes > expire_hours（旧配置）> 默认 30 分钟。
func (j JWTConfig) JWTExpire() time.Duration {
	if j.ExpireMinutes > 0 {
		return time.Duration(j.ExpireMinutes) * time.Minute
	}
	if j.ExpireHours > 0 {
		return time.Duration(j.ExpireHours) * time.Hour
	}
	return 30 * time.Minute
}
