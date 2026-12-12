// config_stream.go —— 流式与内容配置：Realtime / SSE / 客服 Agent / RAG /
// 社区 / 短视频。
//
// 拆自 config.go（2026-12）：按域分文件便于定位，Load 门面仍在 config.go。
package config

import (
	"fmt"
	"os"
	"strings"
	"time"
)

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
// EnabledOrDefault 是否启用 RAG（还需 Elasticsearch 可用，装配处再校验）。
func (c RAGConfig) EnabledOrDefault() bool {
	return c.Enabled
}

// EmbeddingModelOrDefault 默认 text-embedding-3-small（1536 维）。
// EmbeddingModelOrDefault 默认 text-embedding-3-small（1536 维）。
func (c RAGConfig) EmbeddingModelOrDefault() string {
	if m := strings.TrimSpace(c.EmbeddingModel); m != "" {
		return m
	}
	return "text-embedding-3-small"
}

// IndexNameOrDefault 向量索引名。
// IndexNameOrDefault 向量索引名。
func (c RAGConfig) IndexNameOrDefault() string {
	if n := strings.TrimSpace(c.IndexName); n != "" {
		return n
	}
	return "rag_chunks"
}

// KBDirOrDefault KB 文档目录。
// KBDirOrDefault KB 文档目录。
func (c RAGConfig) KBDirOrDefault() string {
	if d := strings.TrimSpace(c.KBDir); d != "" {
		return d
	}
	return "data/cs-kb"
}

// ChunkSizeOrDefault 切块大小（字符）。
// ChunkSizeOrDefault 切块大小（字符）。
func (c RAGConfig) ChunkSizeOrDefault() int {
	if c.ChunkSize > 0 {
		return c.ChunkSize
	}
	return 800
}

// ChunkOverlapOrDefault 切块重叠（字符）。
// ChunkOverlapOrDefault 切块重叠（字符）。
func (c RAGConfig) ChunkOverlapOrDefault() int {
	if c.ChunkOverlap > 0 {
		return c.ChunkOverlap
	}
	return 100
}

// TopKOrDefault 检索召回数。
// TopKOrDefault 检索召回数。
func (c RAGConfig) TopKOrDefault() int {
	if c.TopK > 0 {
		return c.TopK
	}
	return 4
}

// ReindexIntervalOrDefault 周期重建间隔；<=0 表示关闭。
// ReindexIntervalOrDefault 周期重建间隔；<=0 表示关闭。
func (c RAGConfig) ReindexIntervalOrDefault() time.Duration {
	if c.ReindexIntervalSeconds <= 0 {
		return 0
	}
	return time.Duration(c.ReindexIntervalSeconds) * time.Second
}

// ChunkDelay 吐字间隔；测试可配 0。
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
// KeepaliveOrDefault SSE 注释心跳。
func (c CsAgentConfig) KeepaliveOrDefault() time.Duration {
	if c.KeepaliveSeconds <= 0 {
		return 15 * time.Second
	}
	return time.Duration(c.KeepaliveSeconds) * time.Second
}

// RequestTimeout 单次对话超时。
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
// CommunityConfig 社区动态。
type CommunityConfig struct {
	AskEveryoneInviteUserIDs []string `mapstructure:"ask_everyone_invite_user_ids"`
}

// 小视频审核模式。
// 小视频审核模式。
const (
	// ShortVideoReviewRejectUntilManual 默认：入库后一直是 reviewing，只有人工放行才对外可见。
	ShortVideoReviewRejectUntilManual = "reject_until_manual"
	// ShortVideoReviewAutoAllowLocalOnly 演示模式：读取即放行，仅在 APP_ENV 非正式时生效。
	ShortVideoReviewAutoAllowLocalOnly = "auto_allow_local_only"
)

// ShortVideoConfig 小视频。
// ShortVideoConfig 小视频。
type ShortVideoConfig struct {
	ReviewMode string `mapstructure:"review_mode"`
}

// ReviewModeOrDefault 审核模式，未配置回落 reject_until_manual。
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
// ShortVideoAutoAllowUnreviewed 是否允许「未过审即刻可见」的演示模式。
// 只在显式配置 auto_allow_local_only 且 APP_ENV 非正式时成立；正式环境永远拒绝。
func (c ShortVideoConfig) ShortVideoAutoAllowUnreviewed(appEnv string) bool {
	return c.ReviewModeOrDefault() == ShortVideoReviewAutoAllowLocalOnly && IsLabAppEnv(appEnv)
}

// ServerConfig HTTP 服务配置。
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
// TicketTTL 返回 ticket 有效期。
func (r RealtimeConfig) TicketTTL() time.Duration {
	if r.TicketTTLSeconds <= 0 {
		return 120 * time.Second
	}
	return time.Duration(r.TicketTTLSeconds) * time.Second
}

// WSURL 构建 WebSocket 连接地址（供 ticket 接口返回）。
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
// SSEProviderMock / SSEProviderOpenAICompatible Provider 开关。
const (
	SSEProviderMock             = "mock"
	SSEProviderOpenAICompatible = "openai_compatible"
)

// SSEConfig AI 小石头 HTTP SSE 生成流配置。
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
// SSEOpenAIConfig OpenAI 兼容上游（密钥优先环境变量）。
type SSEOpenAIConfig struct {
	BaseURL string `mapstructure:"base_url"`
	Model   string `mapstructure:"model"`
	APIKey  string `mapstructure:"api_key"` // 建议仅 env：SSE_OPENAI_API_KEY
}

// ProviderName 归一化 Provider。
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
// ConversationTTL 停留会话滑动 TTL。
func (s SSEConfig) ConversationTTL() time.Duration {
	if s.ConversationTTLSeconds <= 0 {
		return 30 * time.Minute
	}
	return time.Duration(s.ConversationTTLSeconds) * time.Second
}

// MaxTurnsOrDefault 上下文最大轮数。
// MaxTurnsOrDefault 上下文最大轮数。
func (s SSEConfig) MaxTurnsOrDefault() int {
	if s.MaxTurns <= 0 {
		return 10
	}
	return s.MaxTurns
}

// MaxPromptBytesOrDefault prompt 字节上限。
// MaxPromptBytesOrDefault prompt 字节上限。
func (s SSEConfig) MaxPromptBytesOrDefault() int {
	if s.MaxPromptBytes <= 0 {
		return 8192
	}
	return s.MaxPromptBytes
}

// MaxTokensOrDefault 生成 token 上限。
// MaxTokensOrDefault 生成 token 上限。
func (s SSEConfig) MaxTokensOrDefault() int {
	if s.MaxTokens <= 0 {
		return 2048
	}
	return s.MaxTokens
}

// KeepaliveOrDefault keepalive 注释帧间隔。
// KeepaliveOrDefault keepalive 注释帧间隔。
func (s SSEConfig) KeepaliveOrDefault() time.Duration {
	if s.KeepaliveSeconds <= 0 {
		return 15 * time.Second
	}
	return time.Duration(s.KeepaliveSeconds) * time.Second
}

// RequestTimeout 单次生成超时。
// RequestTimeout 单次生成超时。
func (s SSEConfig) RequestTimeout() time.Duration {
	if s.RequestTimeoutSeconds <= 0 {
		return 120 * time.Second
	}
	return time.Duration(s.RequestTimeoutSeconds) * time.Second
}

// MaxInflightOrDefault 全局在途流上限。
// MaxInflightOrDefault 全局在途流上限。
func (s SSEConfig) MaxInflightOrDefault() int {
	if s.MaxInflight <= 0 {
		return 32
	}
	return s.MaxInflight
}

// MaxInflightPerUserOrDefault 单用户在途流上限。
// MaxInflightPerUserOrDefault 单用户在途流上限。
func (s SSEConfig) MaxInflightPerUserOrDefault() int {
	if s.MaxInflightPerUser <= 0 {
		return 1
	}
	return s.MaxInflightPerUser
}

// GateWait 抢闸门最长等待时间。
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
