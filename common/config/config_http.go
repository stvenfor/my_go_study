// config_http.go —— 进程与传输配置：HTTP 服务、gRPC、日志。
//
// 拆自 config.go（2026-12）：按域分文件便于定位，Load 门面仍在 config.go。
package config

// ServerConfig HTTP 服务配置。
type ServerConfig struct {
	Host string `mapstructure:"host"`
	Port int    `mapstructure:"port"`
	Mode string `mapstructure:"mode"`
}

// GRPCConfig gRPC 服务配置（与 HTTP 同进程双端口）。
// GRPCConfig gRPC 服务配置（与 HTTP 同进程双端口）。
type GRPCConfig struct {
	Enabled bool `mapstructure:"enabled"`
	Port    int  `mapstructure:"port"`
	// InternalToken 内部服务调用凭证：带上它的请求跳过用户鉴权（catalog/order 互调）。
	// 留空 = 不启用内部放行，此时跨服务调用会被当成未登录拒绝。
	InternalToken string `mapstructure:"internal_token"`
}

// DatabaseConfig PostgreSQL 连接配置。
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
