// auth_repository.go 认证域仓储契约（Usecase 只依赖接口，不直接拿 *gorm.DB）。
package repository

import (
	"context"
	"errors"
	"time"

	"model/entity"
)

var (
	// ErrDuplicateUser 唯一约束冲突（邮箱等）。
	ErrDuplicateUser = errors.New("duplicate user")
	// ErrRefreshNotFound refresh token 不存在。
	ErrRefreshNotFound = errors.New("refresh token not found")
	// ErrRefreshReused 已吊销的 refresh token 被再次使用（复用攻击）。
	ErrRefreshReused = errors.New("refresh token reused")
	// ErrEmailTokenNotFound 邮箱 token 不存在/已用/过期。
	ErrEmailTokenNotFound = errors.New("email token not found")
)

// UserRepository 用户账号读写。
type UserRepository interface {
	FindByID(ctx context.Context, userID string) (*entity.User, error)
	FindOpenByEmail(ctx context.Context, email string) (*entity.User, error)
	FindOpenByPhone(ctx context.Context, phone string) (*entity.User, error)
	Create(ctx context.Context, user *entity.User) error
	UpdateLoginState(ctx context.Context, user *entity.User) error
	UpdateFields(ctx context.Context, userID string, fields map[string]any) error
	// Deactivate 软删账号并自增 token_version；返回是否命中未删行。
	Deactivate(ctx context.Context, userID string, at time.Time) (bool, error)
	IncrementTokenVersion(ctx context.Context, userID string) error
}

// AuthTokenRepository refresh token 与邮箱 token。
type AuthTokenRepository interface {
	CreateRefresh(ctx context.Context, token *entity.AuthRefreshToken) error
	GetRefresh(ctx context.Context, tokenHash string) (*entity.AuthRefreshToken, error)
	// RotateRefresh 在事务内 SELECT ... FOR UPDATE 旧 token：
	// 已吊销 → 吊销整个 family 并返回 ErrRefreshReused；过期/不存在 → ErrRefreshNotFound。
	RotateRefresh(ctx context.Context, oldHash string, next *entity.AuthRefreshToken) error
	DeleteRefreshByHash(ctx context.Context, tokenHash string) error
	DeleteRefreshByUser(ctx context.Context, userID string) error
	DeleteRefreshByDevice(ctx context.Context, userID, deviceID string) error
	RevokeFamily(ctx context.Context, familyID string, at time.Time) error

	CreateEmailToken(ctx context.Context, token *entity.AuthEmailToken) error
	// ConsumeEmailToken 原子消费：已消费/过期/用途不符返回 ErrEmailTokenNotFound。
	ConsumeEmailToken(ctx context.Context, tokenHash, purpose string, at time.Time) (*entity.AuthEmailToken, error)
	InvalidateEmailTokens(ctx context.Context, userID, purpose string, at time.Time) error
}

// AuthAuditRepository 登录审计落库。
type AuthAuditRepository interface {
	WriteLoginAudit(ctx context.Context, audit entity.AuthLoginAudit) error
}
