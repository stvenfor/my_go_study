// config_biz.go —— 业务开关：商城拆分模式、邮件通道。
//
// 拆自 config.go（2026-12）：按域分文件便于定位，Load 门面仍在 config.go。
package config

import (
	"fmt"
	"strings"
	"time"
)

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
// UseRemoteCatalog 商品读路径是否走远程 catalog。
func (c MallSplitConfig) UseRemoteCatalog() bool {
	return c.NormalizedMode() != MallSplitMonolith
}

// UseRemoteOrder 订单写路径是否走远程 order 服务。
// UseRemoteOrder 订单写路径是否走远程 order 服务。
func (c MallSplitConfig) UseRemoteOrder() bool {
	return c.NormalizedMode() == MallSplitFull
}

// Timeout 单次 RPC 超时，默认 800ms：下单链路宁可快速失败，也不吃长尾。
// Timeout 单次 RPC 超时，默认 800ms：下单链路宁可快速失败，也不吃长尾。
func (c MallSplitConfig) Timeout() time.Duration {
	if c.TimeoutMS > 0 {
		return time.Duration(c.TimeoutMS) * time.Millisecond
	}
	return 800 * time.Millisecond
}

// ReserveTTL 库存预留有效期，默认 15 分钟（与订单支付超时对齐）。
// ReserveTTL 库存预留有效期，默认 15 分钟（与订单支付超时对齐）。
func (c MallSplitConfig) ReserveTTL() time.Duration {
	if c.ReserveTTLSecs > 0 {
		return time.Duration(c.ReserveTTLSecs) * time.Second
	}
	return 15 * time.Minute
}

// SMTPAddr 返回 host:port（port<=0 取 587，即 submission 端口）。
// SMTPAddr 返回 host:port（port<=0 取 587，即 submission 端口）。
func (e EmailConfig) SMTPAddr() string {
	port := e.SMTPPort
	if port <= 0 {
		port = 587
	}
	return fmt.Sprintf("%s:%d", strings.TrimSpace(e.SMTPHost), port)
}

// FromAddr 返回发件人；未配 from 时用 username。
// FromAddr 返回发件人；未配 from 时用 username。
func (e EmailConfig) FromAddr() string {
	if f := strings.TrimSpace(e.From); f != "" {
		return f
	}
	return strings.TrimSpace(e.Username)
}

// SchedulerConfig 定时任务调度配置。
