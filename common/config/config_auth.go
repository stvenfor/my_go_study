// config_auth.go —— 认证与身份配置：JWT、Auth provider、Supabase、
// 以及 APP_ENV 判定与开发期测试账号辅助函数。
//
// 拆自 config.go（2026-12）：按域分文件便于定位，Load 门面仍在 config.go。
package config

import (
	"os"
	"strings"
	"time"
)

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
// IssuerOrDefault 返回 iss；未配置时用稳定默认值。
func (j JWTConfig) IssuerOrDefault() string {
	if v := strings.TrimSpace(j.Issuer); v != "" {
		return v
	}
	return "wys-api"
}

// AudienceOrDefault 返回 aud；未配置时用稳定默认值。
// AudienceOrDefault 返回 aud；未配置时用稳定默认值。
func (j JWTConfig) AudienceOrDefault() string {
	if v := strings.TrimSpace(j.Audience); v != "" {
		return v
	}
	return "wys-client"
}

// KeyIDOrDefault 返回当前签名密钥的 kid。
// KeyIDOrDefault 返回当前签名密钥的 kid。
func (j JWTConfig) KeyIDOrDefault() string {
	if v := strings.TrimSpace(j.KeyID); v != "" {
		return v
	}
	return "v1"
}

// AuthProviderLocal / AuthProviderSupabase 认证后端切换（见 docs/architecture/local-auth-postgres.md）。
// AuthProviderLocal / AuthProviderSupabase 认证后端切换（见 docs/architecture/local-auth-postgres.md）。
const (
	AuthProviderLocal    = "local"
	AuthProviderSupabase = "supabase"
)

// AuthConfig 单设备登录等认证策略配置。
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
// EmailVerifyTTL 返回邮箱 token 有效期。
func (a AuthConfig) EmailVerifyTTL() time.Duration {
	if a.EmailVerifyTTLHours <= 0 {
		return 24 * time.Hour
	}
	return time.Duration(a.EmailVerifyTTLHours) * time.Hour
}

// RequireHTTPSFor 正式环境默认 true；非正式环境 false。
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
// IsLocalProvider 是否使用本机 Auth + Postgres 业务库。
func (a AuthConfig) IsLocalProvider() bool {
	return a.ProviderName() == AuthProviderLocal
}

// SessionTTL 返回 Redis device session 有效期；0 表示永不过期（仅 logout / 互踢删除）。
// SessionTTL 返回 Redis device session 有效期；0 表示永不过期（仅 logout / 互踢删除）。
func (a AuthConfig) SessionTTL() time.Duration {
	if a.SessionTTLHours <= 0 {
		return 0
	}
	return time.Duration(a.SessionTTLHours) * time.Hour
}

// IsSessionExempt 账号是否在单设备 session 白名单（可多设备同时在线）。
// 仅认显式白名单；测试号多端见 [DevTestSessionExempt]。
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
// DevTestSessionExempt 测试 OTP 账号是否允许多端（须非 prod APP_ENV + 已配 DevTest*）。
func (a AuthConfig) DevTestSessionExempt(appEnv, email string) bool {
	if !a.DevBypassEnabled(appEnv) {
		return false
	}
	return a.IsDevTestEmail(email)
}

// IsDevTestEmail 是否为测试 OTP 账号邮箱（与 LocalAuth VerifyPhoneOTP 一致）。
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
// IsDevMode 兼容旧名：按 APP_ENV 判断是否非正式环境（勿传 server.mode）。
func IsDevMode(appEnv string) bool {
	return IsLabAppEnv(appEnv)
}

// IsDevTestPhone 是否为配置的测试手机号（仅比较数字部分）。
// DevTestPhone 支持逗号分隔多个号，例如 "13400000000,13400000001"。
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
// DevBypassEnabled 是否启用测试手机号 OTP bypass（看 APP_ENV，不看 server.mode）。
func (a AuthConfig) DevBypassEnabled(appEnv string) bool {
	return IsLabAppEnv(appEnv) &&
		len(a.DevTestPhones()) > 0 &&
		strings.TrimSpace(a.DevTestOTP) != ""
}

// DevTestDisplayName 测试号默认展示名（方便双端 IM 区分）。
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
// DevTestAvatarURL 测试号固定 http 头像（可同步融云 portraitUri）。
func DevTestAvatarURL(digits string) string {
	d := NormalizePhoneDigits(digits)
	if d == "" {
		d = "im"
	}
	return "https://picsum.photos/seed/im_" + d + "/200/200"
}

// DevTestPasswordOrDefault 返回 Admin 创建测试用户用的内部密码。
// DevTestPasswordOrDefault 返回 Admin 创建测试用户用的内部密码。
func (a AuthConfig) DevTestPasswordOrDefault() string {
	if pwd := strings.TrimSpace(a.DevTestPassword); pwd != "" {
		return pwd
	}
	return "dev-test-phone-secret"
}

// NormalizePhoneDigits 规范化手机号为大陆 11 位数字。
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
// ToE164China 格式化为 Supabase 要求的 E.164（+86 前缀）。
func ToE164China(phone string) string {
	return "+86" + NormalizePhoneDigits(phone)
}

// DevPhoneEmail 测试手机号映射邮箱（仅 dev bypass 使用）。
// DevPhoneEmail 测试手机号映射邮箱（仅 dev bypass 使用）。
func DevPhoneEmail(digits string) string {
	return NormalizePhoneDigits(digits) + "@dev.test.local"
}

// SupabaseConfig Supabase 连接配置（与 Flutter my_ai_project 共用同一 Project）。
// SupabaseConfig Supabase 连接配置（与 Flutter my_ai_project 共用同一 Project）。
type SupabaseConfig struct {
	URL            string `mapstructure:"url"`
	AnonKey        string `mapstructure:"anon_key"`
	ServiceRoleKey string `mapstructure:"service_role_key"`
}

// Enabled 是否已配置 Supabase（用于启用 profile / transactions 路由）。
// Enabled 是否已配置 Supabase（用于启用 profile / transactions 路由）。
func (s SupabaseConfig) Enabled() bool {
	return s.URL != "" && s.AnonKey != ""
}

// DBKey 返回访问 PostgREST 的 API Key（优先 service_role）。
// DBKey 返回访问 PostgREST 的 API Key（优先 service_role）。
func (s SupabaseConfig) DBKey() string {
	if s.ServiceRoleKey != "" {
		return s.ServiceRoleKey
	}
	return s.AnonKey
}

// LogConfig 日志输出配置。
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
