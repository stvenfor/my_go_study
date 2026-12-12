// local_auth_usecase.go 本机 Postgres Auth：注册 / 登录 / refresh 轮换 / 登出 / 注销，
// 以及邮箱验证与找回密码。
//
// 依赖全部收敛到 model/repository 中的仓储接口，Usecase 不再直接持有 *gorm.DB。
package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"app/internal/shared"
	"common/config"
	jwtmanager "common/jwt"
	"common/metrics"
	"common/tracing"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"model/entity"
	domainrepo "model/repository"
)

const refreshTokenTTL = 30 * 24 * time.Hour

// SessionAuth 登录注册契约（local / supabase 共用，响应形状对齐 Flutter）。
type SessionAuth interface {
	Register(ctx context.Context, input RegisterInput) (*SupabaseAuthOutput, error)
	Login(ctx context.Context, input LoginInput) (*SupabaseAuthOutput, error)
	RefreshToken(ctx context.Context, refreshToken string) (*SupabaseAuthOutput, error)
	Logout(ctx context.Context, accessToken string) error
}

// PhoneOTPAuth 手机号 OTP（local / supabase）。
type PhoneOTPAuth interface {
	SendPhoneOTP(ctx context.Context, phone string) error
	VerifyPhoneOTP(ctx context.Context, phone, otp string) (*SupabaseAuthOutput, error)
}

// EmailVerificationAuth 邮箱验证。
type EmailVerificationAuth interface {
	SendEmailVerification(ctx context.Context, userID string) error
	VerifyEmail(ctx context.Context, token string) error
}

// PasswordResetAuth 找回密码。
type PasswordResetAuth interface {
	RequestPasswordReset(ctx context.Context, email string) error
	ResetPassword(ctx context.Context, token, newPassword string) error
}

// LocalAuthUsecase 本机 Postgres Auth（UUID + JWT + refresh 表）。
type LocalAuthUsecase struct {
	users  domainrepo.UserRepository
	tokens domainrepo.AuthTokenRepository
	audits domainrepo.AuthAuditRepository
	jwt    *jwtmanager.Manager
	auth   config.AuthConfig
	appEnv string
	rate   AuthRateLimiter
	mailer EmailSender
}

// LocalAuthOption 可选依赖。
type LocalAuthOption func(*LocalAuthUsecase)

// WithRateLimiter 注入认证限流器。
func WithRateLimiter(limiter AuthRateLimiter) LocalAuthOption {
	return func(u *LocalAuthUsecase) { u.rate = limiter }
}

// WithAuditRepository 注入登录审计仓储。
func WithAuditRepository(repo domainrepo.AuthAuditRepository) LocalAuthOption {
	return func(u *LocalAuthUsecase) { u.audits = repo }
}

// WithEmailSender 注入邮件发送器。
func WithEmailSender(sender EmailSender) LocalAuthOption {
	return func(u *LocalAuthUsecase) { u.mailer = sender }
}

// NewLocalAuthUsecase 创建本地认证用例。
func NewLocalAuthUsecase(
	users domainrepo.UserRepository,
	tokens domainrepo.AuthTokenRepository,
	jwtMgr *jwtmanager.Manager,
	authCfg config.AuthConfig,
	appEnv string,
	opts ...LocalAuthOption,
) *LocalAuthUsecase {
	u := &LocalAuthUsecase{
		users:  users,
		tokens: tokens,
		jwt:    jwtMgr,
		auth:   authCfg,
		appEnv: appEnv,
	}
	for _, opt := range opts {
		opt(u)
	}
	return u
}

// Register 注册并直接签发会话。
func (u *LocalAuthUsecase) Register(ctx context.Context, input RegisterInput) (out *SupabaseAuthOutput, err error) {
	ctx, span := tracing.Start(ctx, "auth.register", tracing.String("auth.provider", "local"))
	defer func() { tracing.End(span, err) }()

	email := strings.ToLower(strings.TrimSpace(input.Email))
	if email == "" || !strings.Contains(email, "@") || input.Password == "" {
		return nil, ErrInvalidParams
	}
	if err := ValidatePassword(input.Password); err != nil {
		return nil, err
	}
	if err := u.checkRate(ctx, "register:ip", auditMetaFromContext(ctx).IP, 5, time.Minute); err != nil {
		u.recordAudit(ctx, "", email, AuditResultFailure, AuditReasonRateLimited)
		return nil, err
	}

	hash, err := HashPassword(input.Password)
	if err != nil {
		return nil, fmt.Errorf("密码哈希失败: %w", err)
	}

	user := newLocalUser(email, registerUserName(input.Username, email), "", hash)
	if err := u.users.Create(ctx, &user); err != nil {
		if errors.Is(err, domainrepo.ErrDuplicateUser) {
			return nil, ErrUserExists
		}
		return nil, fmt.Errorf("创建用户失败: %w", err)
	}

	// 验证邮件为 best-effort：发送失败不阻塞注册后的正常使用。
	u.sendEmailToken(ctx, &user, entity.EmailTokenPurposeVerifyEmail)
	u.recordAudit(ctx, user.UserID, email, AuditResultSuccess, AuditReasonRegistered)

	return u.issueTokens(ctx, &user, input.DeviceID, "local")
}

// Login 邮箱密码登录。
func (u *LocalAuthUsecase) Login(ctx context.Context, input LoginInput) (out *SupabaseAuthOutput, err error) {
	ctx, span := tracing.Start(ctx, "auth.login", tracing.String("auth.provider", "local"))
	defer func() { tracing.End(span, err) }()

	email := strings.ToLower(strings.TrimSpace(input.Username))
	if email == "" || input.Password == "" {
		return nil, ErrInvalidParams
	}
	if !strings.Contains(email, "@") {
		return nil, ErrInvalidCredentials
	}
	meta := auditMetaFromContext(ctx)
	if err := u.checkRate(ctx, "login:ip", meta.IP, 10, time.Minute); err != nil {
		u.recordAudit(ctx, "", email, AuditResultFailure, AuditReasonRateLimited)
		return nil, err
	}
	if err := u.checkRate(ctx, "login:acct", email, 5, time.Minute); err != nil {
		u.recordAudit(ctx, "", email, AuditResultFailure, AuditReasonRateLimited)
		return nil, err
	}

	user, err := u.users.FindOpenByEmail(ctx, email)
	if err != nil {
		return nil, fmt.Errorf("查询用户失败: %w", err)
	}
	if user == nil {
		u.recordAudit(ctx, "", email, AuditResultFailure, AuditReasonUnknownAccount)
		return nil, ErrAccountNotRegistered
	}

	now := time.Now().UTC()
	if err := loginBlockReason(user, now); err != nil {
		reason := AuditReasonAccountLocked
		if errors.Is(err, ErrAccountDisabled) {
			reason = AuditReasonAccountDisabled
		}
		u.recordAudit(ctx, user.UserID, email, AuditResultFailure, reason)
		return nil, err
	}
	if bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(input.Password)) != nil {
		applyFailedLogin(user, now)
		if saveErr := u.users.UpdateLoginState(ctx, user); saveErr != nil {
			return nil, saveErr
		}
		u.recordAudit(ctx, user.UserID, email, AuditResultFailure, AuditReasonInvalidPassword)
		return nil, ErrInvalidCredentials
	}

	// 历史 bcrypt cost 较低：登录成功后惰性升级到当前 cost。
	if PasswordNeedsRehash(user.PasswordHash) {
		if newHash, hashErr := HashPassword(input.Password); hashErr == nil {
			if updErr := u.users.UpdateFields(ctx, user.UserID, map[string]any{
				"password_hash": newHash,
				"updated_at":    now,
			}); updErr == nil {
				user.PasswordHash = newHash
			}
		}
	}

	applySuccessfulLogin(user, now)
	if err := u.users.UpdateLoginState(ctx, user); err != nil {
		return nil, err
	}
	u.recordAudit(ctx, user.UserID, email, AuditResultSuccess, "")
	return u.issueTokens(ctx, user, input.DeviceID, "local")
}

// RefreshToken 轮换 refresh token；检测到复用会吊销整个 token family。
func (u *LocalAuthUsecase) RefreshToken(ctx context.Context, refreshToken string) (out *SupabaseAuthOutput, err error) {
	ctx, span := tracing.Start(ctx, "auth.refresh", tracing.String("auth.provider", "local"))
	defer func() { tracing.End(span, err) }()

	refreshToken = strings.TrimSpace(refreshToken)
	if refreshToken == "" {
		return nil, ErrInvalidCredentials
	}
	if err := u.checkRate(ctx, "refresh:ip", auditMetaFromContext(ctx).IP, 30, time.Minute); err != nil {
		return nil, err
	}

	hash := hashToken(refreshToken)
	row, err := u.tokens.GetRefresh(ctx, hash)
	if err != nil {
		return nil, fmt.Errorf("查询 refresh token 失败: %w", err)
	}
	if row == nil {
		metrics.AuthRefreshTotal.WithLabelValues("local", "failure").Inc()
		return nil, ErrInvalidCredentials
	}
	if row.RevokedAt != nil {
		// 已吊销 token 再次使用：判定为复用，吊销整个 family。
		_ = u.tokens.RevokeFamily(ctx, row.FamilyID, time.Now().UTC())
		u.recordAudit(ctx, row.UserID, "", AuditResultFailure, AuditReasonRefreshReused)
		metrics.AuthRefreshTotal.WithLabelValues("local", "reused").Inc()
		return nil, ErrInvalidCredentials
	}
	if time.Now().After(row.ExpiresAt) {
		_ = u.tokens.DeleteRefreshByHash(ctx, hash)
		metrics.AuthRefreshTotal.WithLabelValues("local", "failure").Inc()
		return nil, ErrInvalidCredentials
	}

	user, err := u.users.FindByID(ctx, row.UserID)
	if err != nil {
		return nil, fmt.Errorf("查询用户失败: %w", err)
	}
	if user == nil || user.DeletedAt != nil {
		_ = u.tokens.DeleteRefreshByHash(ctx, hash)
		return nil, ErrAccountNotRegistered
	}
	if user.Status == entity.UserStatusDisabled {
		_ = u.tokens.DeleteRefreshByUser(ctx, user.UserID)
		return nil, ErrAccountDisabled
	}

	rawRefresh, err := randomToken(32)
	if err != nil {
		return nil, err
	}
	next := &entity.AuthRefreshToken{
		UserID:    user.UserID,
		TokenHash: hashToken(rawRefresh),
		FamilyID:  row.FamilyID,
		DeviceID:  row.DeviceID,
		ExpiresAt: time.Now().UTC().Add(refreshTokenTTL),
	}
	if err := u.tokens.RotateRefresh(ctx, hash, next); err != nil {
		if errors.Is(err, domainrepo.ErrRefreshReused) {
			u.recordAudit(ctx, user.UserID, user.Email, AuditResultFailure, AuditReasonRefreshReused)
			metrics.AuthRefreshTotal.WithLabelValues("local", "reused").Inc()
			return nil, ErrInvalidCredentials
		}
		metrics.AuthRefreshTotal.WithLabelValues("local", "failure").Inc()
		return nil, ErrInvalidCredentials
	}

	access, err := u.jwt.GenerateUUIDWithSession(user.UserID, user.Email, user.UserName, row.DeviceID, user.TokenVersion)
	if err != nil {
		return nil, err
	}
	metrics.AuthRefreshTotal.WithLabelValues("local", "success").Inc()
	return sessionOutput(user, access, rawRefresh), nil
}

// Logout 只吊销当前设备的 refresh token；access token 由短 TTL 自然过期。
func (u *LocalAuthUsecase) Logout(ctx context.Context, accessToken string) error {
	claims, err := u.jwt.ParseUUID(accessToken)
	if err != nil {
		return nil
	}
	if deviceID := strings.TrimSpace(claims.DeviceID); deviceID != "" {
		return u.tokens.DeleteRefreshByDevice(ctx, claims.Subject, deviceID)
	}
	// 兼容未携带 did 的历史 token。
	return u.tokens.DeleteRefreshByUser(ctx, claims.Subject)
}

// Deactivate 注销当前账号：软删 + 撤销 refresh token + 自增 token 版本。
func (u *LocalAuthUsecase) Deactivate(ctx context.Context, userID string) error {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return ErrInvalidParams
	}
	ok, err := u.users.Deactivate(ctx, userID, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("注销用户失败: %w", err)
	}
	if !ok {
		return ErrAccountNotRegistered
	}
	if err := u.tokens.DeleteRefreshByUser(ctx, userID); err != nil {
		return fmt.Errorf("撤销 refresh token 失败: %w", err)
	}
	return nil
}

// AllowsRequest 已登录请求在账号注销或停用时拒绝。锁定不打断已有会话。
func (u *LocalAuthUsecase) AllowsRequest(ctx context.Context, userID string) error {
	return u.AllowsRequestVersion(ctx, userID, -1)
}

// AllowsRequestVersion 在账号状态之外校验 token 版本；-1 表示不校验。
func (u *LocalAuthUsecase) AllowsRequestVersion(ctx context.Context, userID string, tokenVersion int32) error {
	userID = strings.TrimSpace(userID)
	user, err := u.users.FindByID(ctx, userID)
	if err != nil {
		return err
	}
	if user == nil || user.DeletedAt != nil {
		return ErrAccountNotRegistered
	}
	if user.Status == entity.UserStatusDisabled {
		return ErrAccountDisabled
	}
	if tokenVersion >= 0 && tokenVersion != user.TokenVersion {
		return shared.ErrTokenRevoked
	}
	return nil
}

// AllowsVerifiedRequest 敏感接口要求真实邮箱已验证（第三方/测试占位邮箱豁免）。
func (u *LocalAuthUsecase) AllowsVerifiedRequest(ctx context.Context, userID string) error {
	user, err := u.users.FindByID(ctx, strings.TrimSpace(userID))
	if err != nil {
		return err
	}
	if user == nil || user.DeletedAt != nil {
		return ErrAccountNotRegistered
	}
	if user.EmailVerifiedAt != nil || isPlaceholderEmail(user.Email) {
		return nil
	}
	return shared.ErrEmailNotVerified
}

// SendPhoneOTP 发送短信验证码（当前仅测试号 dev bypass）。
func (u *LocalAuthUsecase) SendPhoneOTP(ctx context.Context, phone string) error {
	if !u.auth.DevBypassEnabled(u.appEnv) || !u.auth.IsDevTestPhone(phone) {
		return ErrPhoneLoginNotAvailable
	}
	if err := u.checkRate(ctx, "otp:send", normalizeKey(phone), 3, time.Minute); err != nil {
		return err
	}
	return nil
}

// VerifyPhoneOTP 校验验证码并登录/注册测试账号。
func (u *LocalAuthUsecase) VerifyPhoneOTP(ctx context.Context, phone, otp string) (*SupabaseAuthOutput, error) {
	if !u.auth.DevBypassEnabled(u.appEnv) || !u.auth.IsDevTestPhone(phone) {
		return nil, ErrPhoneLoginNotAvailable
	}
	if err := u.checkRate(ctx, "otp:verify", normalizeKey(phone), 5, time.Minute); err != nil {
		return nil, err
	}
	if strings.TrimSpace(otp) != strings.TrimSpace(u.auth.DevTestOTP) {
		return nil, ErrInvalidOTP
	}

	digits := config.NormalizePhoneDigits(phone)
	email := fmt.Sprintf("%s@dev.test.local", digits)
	user, err := u.users.FindOpenByEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	if user == nil {
		hash, herr := HashPassword(u.auth.DevTestPasswordOrDefault())
		if herr != nil {
			return nil, herr
		}
		created := newLocalUser(email, config.DevTestDisplayName(digits), digits, hash)
		created.AvatarURL = config.DevTestAvatarURL(digits)
		now := time.Now().UTC()
		created.EmailVerifiedAt = &now // 测试占位邮箱视为已验证。
		if err := u.users.Create(ctx, &created); err != nil {
			return nil, fmt.Errorf("创建测试用户失败: %w", err)
		}
		user = &created
	} else {
		// 已存在：补齐展示名/头像，便于双端 IM 区分。
		updates := map[string]any{}
		wantName := config.DevTestDisplayName(digits)
		wantAvatar := config.DevTestAvatarURL(digits)
		if strings.TrimSpace(user.UserName) == "" || user.UserName == digits || strings.HasPrefix(user.UserName, "dev-") {
			updates["user_name"] = wantName
		}
		if strings.TrimSpace(user.AvatarURL) == "" || strings.HasPrefix(user.AvatarURL, "data:") {
			updates["avatar_url"] = wantAvatar
		}
		if len(updates) > 0 {
			_ = u.users.UpdateFields(ctx, user.UserID, updates)
			if v, ok := updates["user_name"].(string); ok {
				user.UserName = v
			}
			if v, ok := updates["avatar_url"].(string); ok {
				user.AvatarURL = v
			}
		}
	}
	return u.issueTokens(ctx, user, auditMetaFromContext(ctx).DeviceID, "local")
}

// LoginOrRegisterHuawei 用华为 UnionID 找/建本地账号；有手机号则优先合并到已有手机号用户。
// email 占位 hw_{unionID}@huawei.local。
func (u *LocalAuthUsecase) LoginOrRegisterHuawei(ctx context.Context, unionID, openID, phone, nickname string) (*SupabaseAuthOutput, error) {
	unionID = strings.TrimSpace(unionID)
	if unionID == "" {
		return nil, ErrInvalidParams
	}
	digits := config.NormalizePhoneDigits(phone)
	email := fmt.Sprintf("hw_%s@huawei.local", unionID)

	user, err := u.users.FindOpenByEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	if user == nil && digits != "" {
		user, err = u.users.FindOpenByPhone(ctx, digits)
		if err != nil {
			return nil, err
		}
	}
	if user == nil {
		hash, herr := HashPassword(uuid.NewString())
		if herr != nil {
			return nil, herr
		}
		name := strings.TrimSpace(nickname)
		if name == "" {
			name = "华为用户"
		}
		if len(name) > 64 {
			name = name[:64]
		}
		created := newLocalUser(email, name, digits, hash)
		now := time.Now().UTC()
		created.EmailVerifiedAt = &now // 占位邮箱无需验证。
		if digits != "" {
			created.PhoneVerifiedAt = &now
		}
		if err := u.users.Create(ctx, &created); err != nil {
			return nil, fmt.Errorf("创建华为用户失败: %w", err)
		}
		return u.issueTokens(ctx, &created, auditMetaFromContext(ctx).DeviceID, "local")
	}

	updates := map[string]any{"updated_at": time.Now().UTC()}
	if user.Email != email && (strings.HasSuffix(user.Email, "@dev.test.local") || user.Email == "") {
		updates["email"] = email
		user.Email = email
	}
	if digits != "" && user.Phone == "" {
		updates["phone"] = digits
		user.Phone = digits
		now := time.Now().UTC()
		updates["phone_verified_at"] = now
		user.PhoneVerifiedAt = &now
	}
	if n := strings.TrimSpace(nickname); n != "" && (user.UserName == "华为用户" || user.UserName == "") {
		if len(n) > 64 {
			n = n[:64]
		}
		updates["user_name"] = n
		user.UserName = n
	}
	_ = openID // OpenID 仅联调用；账号主键用 UnionID。
	if len(updates) > 1 {
		_ = u.users.UpdateFields(ctx, user.UserID, updates)
	}
	return u.issueTokens(ctx, user, auditMetaFromContext(ctx).DeviceID, "local")
}

// LoginOrRegisterWechat 用微信 openid 找/建本地账号（email 占位 wx_{openid}@wechat.local）。
func (u *LocalAuthUsecase) LoginOrRegisterWechat(ctx context.Context, openID, nickname, avatarURL string) (*SupabaseAuthOutput, error) {
	openID = strings.TrimSpace(openID)
	if openID == "" {
		return nil, ErrInvalidParams
	}
	email := fmt.Sprintf("wx_%s@wechat.local", openID)
	user, err := u.users.FindOpenByEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	if user == nil {
		hash, herr := HashPassword(uuid.NewString())
		if herr != nil {
			return nil, herr
		}
		name := strings.TrimSpace(nickname)
		if name == "" {
			name = "微信用户"
		}
		if len(name) > 64 {
			name = name[:64]
		}
		created := newLocalUser(email, name, "", hash)
		created.AvatarURL = strings.TrimSpace(avatarURL)
		now := time.Now().UTC()
		created.EmailVerifiedAt = &now // 占位邮箱无需验证。
		if err := u.users.Create(ctx, &created); err != nil {
			return nil, fmt.Errorf("创建微信用户失败: %w", err)
		}
		user = &created
	} else {
		updates := map[string]any{"updated_at": time.Now().UTC()}
		if n := strings.TrimSpace(nickname); n != "" && user.UserName == "微信用户" {
			if len(n) > 64 {
				n = n[:64]
			}
			updates["user_name"] = n
			user.UserName = n
		}
		if a := strings.TrimSpace(avatarURL); a != "" && user.AvatarURL == "" {
			updates["avatar_url"] = a
			user.AvatarURL = a
		}
		if len(updates) > 1 {
			_ = u.users.UpdateFields(ctx, user.UserID, updates)
		}
	}
	return u.issueTokens(ctx, user, auditMetaFromContext(ctx).DeviceID, "local")
}

// SendEmailVerification 重新签发验证邮件。
func (u *LocalAuthUsecase) SendEmailVerification(ctx context.Context, userID string) error {
	user, err := u.users.FindByID(ctx, strings.TrimSpace(userID))
	if err != nil {
		return err
	}
	if user == nil || user.DeletedAt != nil {
		return ErrAccountNotRegistered
	}
	if user.EmailVerifiedAt != nil || isPlaceholderEmail(user.Email) {
		return nil
	}
	if err := u.checkRate(ctx, "email:verify:send", user.UserID, 3, time.Hour); err != nil {
		return err
	}
	u.sendEmailToken(ctx, user, entity.EmailTokenPurposeVerifyEmail)
	return nil
}

// VerifyEmail 消费验证 token 并写入 email_verified_at。
func (u *LocalAuthUsecase) VerifyEmail(ctx context.Context, token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return shared.ErrTokenInvalid
	}
	now := time.Now().UTC()
	row, err := u.tokens.ConsumeEmailToken(ctx, hashToken(token), entity.EmailTokenPurposeVerifyEmail, now)
	if err != nil {
		if errors.Is(err, domainrepo.ErrEmailTokenNotFound) {
			return shared.ErrTokenInvalid
		}
		return fmt.Errorf("读取邮箱验证 token 失败: %w", err)
	}
	if err := u.users.UpdateFields(ctx, row.UserID, map[string]any{
		"email_verified_at": now,
		"updated_at":        now,
	}); err != nil {
		return fmt.Errorf("更新邮箱验证状态失败: %w", err)
	}
	return nil
}

// RequestPasswordReset 发起找回密码；账号不存在也返回成功，避免账号枚举。
func (u *LocalAuthUsecase) RequestPasswordReset(ctx context.Context, email string) error {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" || !strings.Contains(email, "@") {
		return ErrInvalidParams
	}
	if err := u.checkRate(ctx, "password:forgot", email, 3, 10*time.Minute); err != nil {
		return err
	}
	user, err := u.users.FindOpenByEmail(ctx, email)
	if err != nil {
		return fmt.Errorf("查询用户失败: %w", err)
	}
	if user == nil {
		metrics.AuthPasswordResetTotal.WithLabelValues("requested").Inc()
		return nil
	}
	u.sendEmailToken(ctx, user, entity.EmailTokenPurposeResetPassword)
	metrics.AuthPasswordResetTotal.WithLabelValues("requested").Inc()
	return nil
}

// ResetPassword 消费找回密码 token 并更新密码；同时作废所有会话。
func (u *LocalAuthUsecase) ResetPassword(ctx context.Context, token, newPassword string) (err error) {
	ctx, span := tracing.Start(ctx, "auth.password_reset")
	defer func() { tracing.End(span, err) }()

	token = strings.TrimSpace(token)
	if token == "" {
		return shared.ErrTokenInvalid
	}
	if err := ValidatePassword(newPassword); err != nil {
		return err
	}
	now := time.Now().UTC()
	row, err := u.tokens.ConsumeEmailToken(ctx, hashToken(token), entity.EmailTokenPurposeResetPassword, now)
	if err != nil {
		if errors.Is(err, domainrepo.ErrEmailTokenNotFound) {
			metrics.AuthPasswordResetTotal.WithLabelValues("failed").Inc()
			return shared.ErrTokenInvalid
		}
		return fmt.Errorf("读取找回密码 token 失败: %w", err)
	}
	hash, err := HashPassword(newPassword)
	if err != nil {
		return fmt.Errorf("密码哈希失败: %w", err)
	}
	if err := u.users.UpdateFields(ctx, row.UserID, map[string]any{
		"password_hash":       hash,
		"password_changed_at": now,
		"updated_at":          now,
	}); err != nil {
		return fmt.Errorf("更新密码失败: %w", err)
	}
	// 改密后旧 access token 与所有 refresh token 一并失效。
	_ = u.users.IncrementTokenVersion(ctx, row.UserID)
	_ = u.tokens.DeleteRefreshByUser(ctx, row.UserID)
	u.recordAudit(ctx, row.UserID, "", AuditResultSuccess, "password_reset")
	metrics.AuthPasswordResetTotal.WithLabelValues("completed").Inc()
	return nil
}

// issueTokens 新登录：新建 refresh token family。
func (u *LocalAuthUsecase) issueTokens(ctx context.Context, user *entity.User, deviceID, provider string) (*SupabaseAuthOutput, error) {
	if user.DeletedAt != nil || user.Status == entity.UserStatusDisabled {
		return nil, ErrAccountDisabled
	}
	device := truncate(strings.TrimSpace(deviceID), 128)
	access, err := u.jwt.GenerateUUIDWithSession(user.UserID, user.Email, user.UserName, device, user.TokenVersion)
	if err != nil {
		return nil, err
	}
	rawRefresh, err := randomToken(32)
	if err != nil {
		return nil, err
	}
	row := &entity.AuthRefreshToken{
		UserID:    user.UserID,
		TokenHash: hashToken(rawRefresh),
		FamilyID:  uuid.NewString(),
		DeviceID:  device,
		ExpiresAt: time.Now().UTC().Add(refreshTokenTTL),
	}
	if err := u.tokens.CreateRefresh(ctx, row); err != nil {
		return nil, fmt.Errorf("保存 refresh token 失败: %w", err)
	}
	metrics.AuthLoginTotal.WithLabelValues(provider, "success", "").Inc()
	return sessionOutput(user, access, rawRefresh), nil
}

func sessionOutput(user *entity.User, access, refresh string) *SupabaseAuthOutput {
	return &SupabaseAuthOutput{
		Token:         access,
		RefreshToken:  refresh,
		UserID:        user.UserID,
		Username:      user.UserName,
		Email:         user.Email,
		Status:        user.Status,
		Phone:         user.Phone,
		AvatarURL:     user.AvatarURL,
		EmailVerified: user.EmailVerifiedAt != nil || isPlaceholderEmail(user.Email),
	}
}

// sendEmailToken 生成一次性 token 并交给邮件发送器；失败只记日志。
func (u *LocalAuthUsecase) sendEmailToken(ctx context.Context, user *entity.User, purpose string) {
	raw, err := randomToken(32)
	if err != nil {
		log.Printf("[auth-email] 生成 token 失败: %v", err)
		return
	}
	_ = u.tokens.InvalidateEmailTokens(ctx, user.UserID, purpose, time.Now().UTC())
	if err := u.tokens.CreateEmailToken(ctx, &entity.AuthEmailToken{
		UserID:    user.UserID,
		TokenHash: hashToken(raw),
		Purpose:   purpose,
		ExpiresAt: time.Now().UTC().Add(u.auth.EmailVerifyTTL()),
	}); err != nil {
		log.Printf("[auth-email] 保存 token 失败: %v", err)
		return
	}
	if u.mailer == nil {
		log.Printf("[auth-email] purpose=%s to=%s token=%s（未配置邮件服务）", purpose, user.Email, raw)
		return
	}
	var sendErr error
	switch purpose {
	case entity.EmailTokenPurposeVerifyEmail:
		sendErr = u.mailer.SendVerifyEmail(ctx, user.Email, raw)
	default:
		sendErr = u.mailer.SendPasswordResetEmail(ctx, user.Email, raw)
	}
	if sendErr != nil {
		log.Printf("[auth-email] 发送失败 purpose=%s to=%s: %v", purpose, user.Email, sendErr)
	}
}

// checkRate 固定窗口限流；未配置限流器或 Redis 故障时放行（可用性优先，审计可见）。
func (u *LocalAuthUsecase) checkRate(ctx context.Context, scope, key string, limit int64, window time.Duration) error {
	if u.rate == nil || u.auth.RateLimitDisabled {
		return nil
	}
	key = strings.TrimSpace(key)
	if key == "" {
		key = "unknown"
	}
	ok, err := u.rate.Allow(ctx, "auth:rl:"+scope+":"+key, limit, window)
	if err != nil {
		log.Printf("[auth-ratelimit] backend error scope=%s: %v", scope, err)
		return nil
	}
	if !ok {
		return shared.ErrAuthRateLimited
	}
	return nil
}

func newLocalUser(email, userName, phone, hash string) entity.User {
	now := time.Now().UTC()
	return entity.User{
		UserID:            uuid.NewString(),
		UserName:          userName,
		Email:             email,
		Phone:             phone,
		PasswordHash:      hash,
		Status:            entity.UserStatusActive,
		FailedLoginCount:  0,
		PasswordChangedAt: &now,
	}
}

func registerUserName(username, email string) string {
	name := strings.TrimSpace(username)
	if name == "" {
		name = strings.Split(email, "@")[0]
	}
	if name == "" {
		return "user"
	}
	return name
}

// isPlaceholderEmail 第三方/测试账号的占位邮箱无需真实验证。
func isPlaceholderEmail(email string) bool {
	email = strings.ToLower(strings.TrimSpace(email))
	return strings.HasSuffix(email, "@dev.test.local") ||
		strings.HasSuffix(email, "@wechat.local") ||
		strings.HasSuffix(email, "@huawei.local")
}

func normalizeKey(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
