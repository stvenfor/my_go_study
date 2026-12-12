// config.go 负责加载应用配置：Load 是唯一入口，按序合并 yaml → 环境变量 →
// supabase.env / .env.local，并做 schema 策略、密钥体检与默认值填充。
//
// 具体配置项按域拆在 config_{db,http,auth,queue,stream,biz}.go，本文件只留
// Config 聚合结构与加载流程。
package config

import (
	"errors"
	"fmt"
	"github.com/spf13/viper"
	"log"
	"os"
	"path/filepath"
	"strings"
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
