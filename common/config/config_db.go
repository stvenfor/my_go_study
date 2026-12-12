// config_db.go —— 数据层配置：PostgreSQL / Redis / Elasticsearch。
//
// 拆自 config.go（2026-12）：按域分文件便于定位，Load 门面仍在 config.go。
package config

import (
	"fmt"
	"strings"
	"time"
)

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
// Enabled 是否配置了 ES。
func (e ElasticsearchConfig) Enabled() bool {
	return strings.TrimSpace(e.URL) != ""
}

// BaseURL 去掉尾斜杠。
// BaseURL 去掉尾斜杠。
func (e ElasticsearchConfig) BaseURL() string {
	return strings.TrimRight(strings.TrimSpace(e.URL), "/")
}

// IndexPrefixOrDefault 索引前缀 / 别名，默认 transactions。
// IndexPrefixOrDefault 索引前缀 / 别名，默认 transactions。
func (e ElasticsearchConfig) IndexPrefixOrDefault() string {
	if p := strings.TrimSpace(e.IndexPrefix); p != "" {
		return p
	}
	return "transactions"
}

// Timeout 单次请求超时，默认 5s。
// Timeout 单次请求超时，默认 5s。
func (e ElasticsearchConfig) Timeout() time.Duration {
	if e.TimeoutSeconds > 0 {
		return time.Duration(e.TimeoutSeconds) * time.Second
	}
	return 5 * time.Second
}

// CommunityConfig 社区动态。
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
// DSN 生成 PostgreSQL 连接字符串。
func (d DatabaseConfig) DSN() string {
	return fmt.Sprintf(
		"host=%s port=%d user=%s password=%s dbname=%s sslmode=%s TimeZone=Asia/Shanghai",
		d.Host, d.Port, d.User, d.Password, d.DBName, d.SSLMode,
	)
}

// ConnMaxLifetime 返回连接最大生命周期。
// ConnMaxLifetime 返回连接最大生命周期。
func (d DatabaseConfig) ConnMaxLifetime() time.Duration {
	return time.Duration(d.ConnMaxLifetimeMinutes) * time.Minute
}

// JWTExpire 返回 access token 过期时长。
// 优先级：expire_minutes > expire_hours（旧配置）> 默认 30 分钟。
