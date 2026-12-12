// auth_user.go 本地 refresh token / 邮箱令牌 / 登录审计。
package entity

import "time"

const AuthRefreshTokensTable = "auth_refresh_tokens"

// AuthRefreshToken 本地 opaque refresh token。
//
// 轮换语义：每次 refresh 都把旧行标记 revoked_at + replaced_by_hash，并插入一条同
// family_id 的新行；同一 family 里出现「已吊销 token 再次使用」即判定复用攻击，
// 整个 family 会被吊销。
type AuthRefreshToken struct {
	ID             uint       `gorm:"primaryKey" json:"id"`
	UserID         string     `gorm:"size:64;index;not null;column:user_id" json:"-"`
	TokenHash      string     `gorm:"size:64;uniqueIndex;not null" json:"-"`
	FamilyID       string     `gorm:"size:64;index;column:family_id" json:"-"`
	DeviceID       string     `gorm:"size:128;not null;default:'';column:device_id" json:"-"`
	ExpiresAt      time.Time  `gorm:"index;not null" json:"expires_at"`
	RevokedAt      *time.Time `gorm:"column:revoked_at" json:"-"`
	ReplacedByHash string     `gorm:"size:64;column:replaced_by_hash" json:"-"`
	CreatedAt      time.Time  `json:"created_at"`
}

func (AuthRefreshToken) TableName() string { return AuthRefreshTokensTable }

const AuthEmailTokensTable = "auth_email_tokens"

// 邮箱令牌用途。
const (
	EmailTokenPurposeVerifyEmail   = "verify_email"
	EmailTokenPurposeResetPassword = "reset_password"
)

// AuthEmailToken 邮箱验证 / 找回密码的一次性 token（只存 hash）。
type AuthEmailToken struct {
	ID         uint       `gorm:"primaryKey" json:"id"`
	UserID     string     `gorm:"size:64;index;not null;column:user_id" json:"-"`
	TokenHash  string     `gorm:"size:64;uniqueIndex;not null;column:token_hash" json:"-"`
	Purpose    string     `gorm:"size:32;index;not null" json:"purpose"`
	ExpiresAt  time.Time  `gorm:"not null" json:"expires_at"`
	ConsumedAt *time.Time `gorm:"column:consumed_at" json:"-"`
	CreatedAt  time.Time  `json:"created_at"`
}

func (AuthEmailToken) TableName() string { return AuthEmailTokensTable }

const AuthLoginAuditsTable = "auth_login_audits"

// AuthLoginAudit 登录/注册审计。result: success / failure。
type AuthLoginAudit struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	UserID    string    `gorm:"size:64;index;not null;default:'';column:user_id" json:"user_id"`
	Email     string    `gorm:"size:255;not null;default:''" json:"email"`
	IP        string    `gorm:"size:64;not null;default:'';column:ip" json:"ip"`
	UserAgent string    `gorm:"size:512;not null;default:'';column:user_agent" json:"user_agent"`
	DeviceID  string    `gorm:"size:128;not null;default:'';column:device_id" json:"device_id"`
	Result    string    `gorm:"size:16;not null" json:"result"`
	Reason    string    `gorm:"size:64;not null;default:''" json:"reason"`
	CreatedAt time.Time `gorm:"index" json:"created_at"`
}

func (AuthLoginAudit) TableName() string { return AuthLoginAuditsTable }
