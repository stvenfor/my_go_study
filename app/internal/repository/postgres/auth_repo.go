// auth_repo.go 认证域 Postgres 仓储实现（用户、refresh/邮箱 token、登录审计）。
package postgres

import (
	"context"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"model/entity"
	domainrepo "model/repository"
)

// AuthRepository 认证域仓储；同时实现 UserRepository / AuthTokenRepository / AuthAuditRepository。
type AuthRepository struct {
	db *gorm.DB
}

// NewAuthRepository 创建认证仓储。
func NewAuthRepository(db *gorm.DB) *AuthRepository {
	return &AuthRepository{db: db}
}

var (
	_ domainrepo.UserRepository      = (*AuthRepository)(nil)
	_ domainrepo.AuthTokenRepository = (*AuthRepository)(nil)
	_ domainrepo.AuthAuditRepository = (*AuthRepository)(nil)
)

// ---------- UserRepository ----------

// FindByID 按主键查用户；不存在返回 (nil, nil)。
func (r *AuthRepository) FindByID(ctx context.Context, userID string) (*entity.User, error) {
	var user entity.User
	err := r.db.WithContext(ctx).Where("user_id = ?", strings.TrimSpace(userID)).First(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &user, nil
}

// FindOpenByEmail 按邮箱查未软删用户（大小写不敏感）；不存在返回 (nil, nil)。
func (r *AuthRepository) FindOpenByEmail(ctx context.Context, email string) (*entity.User, error) {
	var user entity.User
	err := r.db.WithContext(ctx).
		Where("lower(email) = ? AND deleted_at IS NULL", strings.ToLower(strings.TrimSpace(email))).
		First(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &user, nil
}

// FindOpenByPhone 按手机号查未软删用户；不存在返回 (nil, nil)。
func (r *AuthRepository) FindOpenByPhone(ctx context.Context, phone string) (*entity.User, error) {
	var user entity.User
	err := r.db.WithContext(ctx).
		Where("phone = ? AND deleted_at IS NULL", strings.TrimSpace(phone)).
		First(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &user, nil
}

// Create 插入用户；唯一约束冲突映射为 ErrDuplicateUser。
func (r *AuthRepository) Create(ctx context.Context, user *entity.User) error {
	err := r.db.WithContext(ctx).Create(user).Error
	if isUniqueViolation(err) {
		return domainrepo.ErrDuplicateUser
	}
	return err
}

// UpdateLoginState 写回登录失败计数、状态、锁定时间与最后登录时间。
func (r *AuthRepository) UpdateLoginState(ctx context.Context, user *entity.User) error {
	locked := any(gorm.Expr("NULL"))
	if user.LockedUntil != nil {
		locked = *user.LockedUntil
	}
	last := any(gorm.Expr("NULL"))
	if user.LastLoginAt != nil {
		last = *user.LastLoginAt
	}
	return r.db.WithContext(ctx).Model(&entity.User{}).Where("user_id = ?", user.UserID).Updates(map[string]any{
		"status":             user.Status,
		"failed_login_count": user.FailedLoginCount,
		"locked_until":       locked,
		"last_login_at":      last,
		"updated_at":         time.Now().UTC(),
	}).Error
}

// UpdateFields 局部更新用户字段。
func (r *AuthRepository) UpdateFields(ctx context.Context, userID string, fields map[string]any) error {
	if len(fields) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).Model(&entity.User{}).Where("user_id = ?", userID).Updates(fields).Error
}

// Deactivate 软删账号并自增 token_version。
func (r *AuthRepository) Deactivate(ctx context.Context, userID string, at time.Time) (bool, error) {
	res := r.db.WithContext(ctx).Model(&entity.User{}).
		Where("user_id = ? AND deleted_at IS NULL", userID).
		Updates(map[string]any{
			"deleted_at":    at,
			"updated_at":    at,
			"token_version": gorm.Expr("token_version + 1"),
		})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// IncrementTokenVersion 自增账号 token 版本（改密等场景作废旧 access token）。
func (r *AuthRepository) IncrementTokenVersion(ctx context.Context, userID string) error {
	return r.db.WithContext(ctx).Model(&entity.User{}).
		Where("user_id = ?", userID).
		UpdateColumn("token_version", gorm.Expr("token_version + 1")).Error
}

// ---------- AuthTokenRepository ----------

// CreateRefresh 保存 refresh token。
func (r *AuthRepository) CreateRefresh(ctx context.Context, token *entity.AuthRefreshToken) error {
	return r.db.WithContext(ctx).Create(token).Error
}

// GetRefresh 按 hash 查 refresh token；不存在返回 (nil, nil)。
func (r *AuthRepository) GetRefresh(ctx context.Context, tokenHash string) (*entity.AuthRefreshToken, error) {
	var row entity.AuthRefreshToken
	err := r.db.WithContext(ctx).Where("token_hash = ?", tokenHash).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// RotateRefresh 事务内轮换：旧 token 标记吊销、插入同 family 新 token。
func (r *AuthRepository) RotateRefresh(ctx context.Context, oldHash string, next *entity.AuthRefreshToken) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row entity.AuthRefreshToken
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("token_hash = ?", oldHash).First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return domainrepo.ErrRefreshNotFound
		}
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		if row.RevokedAt != nil {
			// 复用检测：吊销整个 family。
			q := tx.Model(&entity.AuthRefreshToken{}).Where("revoked_at IS NULL")
			if row.FamilyID != "" {
				q = q.Where("family_id = ?", row.FamilyID)
			} else {
				q = q.Where("id = ?", row.ID)
			}
			if err := q.Update("revoked_at", now).Error; err != nil {
				return err
			}
			return domainrepo.ErrRefreshReused
		}
		if now.After(row.ExpiresAt) {
			if err := tx.Delete(&entity.AuthRefreshToken{}, row.ID).Error; err != nil {
				return err
			}
			return domainrepo.ErrRefreshNotFound
		}
		if err := tx.Model(&entity.AuthRefreshToken{}).Where("id = ?", row.ID).
			Updates(map[string]any{
				"revoked_at":       now,
				"replaced_by_hash": next.TokenHash,
			}).Error; err != nil {
			return err
		}
		return tx.Create(next).Error
	})
}

// DeleteRefreshByHash 删除指定 refresh token。
func (r *AuthRepository) DeleteRefreshByHash(ctx context.Context, tokenHash string) error {
	return r.db.WithContext(ctx).Where("token_hash = ?", tokenHash).Delete(&entity.AuthRefreshToken{}).Error
}

// DeleteRefreshByUser 删除用户全部 refresh token。
func (r *AuthRepository) DeleteRefreshByUser(ctx context.Context, userID string) error {
	return r.db.WithContext(ctx).Where("user_id = ?", userID).Delete(&entity.AuthRefreshToken{}).Error
}

// DeleteRefreshByDevice 删除用户在指定设备上的 refresh token。
func (r *AuthRepository) DeleteRefreshByDevice(ctx context.Context, userID, deviceID string) error {
	return r.db.WithContext(ctx).
		Where("user_id = ? AND device_id = ?", userID, deviceID).
		Delete(&entity.AuthRefreshToken{}).Error
}

// RevokeFamily 吊销整个 token family。
func (r *AuthRepository) RevokeFamily(ctx context.Context, familyID string, at time.Time) error {
	if strings.TrimSpace(familyID) == "" {
		return nil
	}
	return r.db.WithContext(ctx).Model(&entity.AuthRefreshToken{}).
		Where("family_id = ? AND revoked_at IS NULL", familyID).
		Update("revoked_at", at).Error
}

// CreateEmailToken 保存邮箱验证/找回密码 token。
func (r *AuthRepository) CreateEmailToken(ctx context.Context, token *entity.AuthEmailToken) error {
	return r.db.WithContext(ctx).Create(token).Error
}

// ConsumeEmailToken 事务内原子消费邮箱 token。
func (r *AuthRepository) ConsumeEmailToken(ctx context.Context, tokenHash, purpose string, at time.Time) (*entity.AuthEmailToken, error) {
	var consumed *entity.AuthEmailToken
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row entity.AuthEmailToken
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("token_hash = ?", tokenHash).First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return domainrepo.ErrEmailTokenNotFound
		}
		if err != nil {
			return err
		}
		if row.Purpose != purpose || row.ConsumedAt != nil || at.After(row.ExpiresAt) {
			return domainrepo.ErrEmailTokenNotFound
		}
		if err := tx.Model(&entity.AuthEmailToken{}).Where("id = ?", row.ID).
			Update("consumed_at", at).Error; err != nil {
			return err
		}
		consumed = &row
		return nil
	})
	if err != nil {
		return nil, err
	}
	return consumed, nil
}

// InvalidateEmailTokens 作废用户某用途的未消费 token。
func (r *AuthRepository) InvalidateEmailTokens(ctx context.Context, userID, purpose string, at time.Time) error {
	return r.db.WithContext(ctx).Model(&entity.AuthEmailToken{}).
		Where("user_id = ? AND purpose = ? AND consumed_at IS NULL", userID, purpose).
		Update("consumed_at", at).Error
}

// ---------- AuthAuditRepository ----------

// WriteLoginAudit 写入登录审计。
func (r *AuthRepository) WriteLoginAudit(ctx context.Context, audit entity.AuthLoginAudit) error {
	return r.db.WithContext(ctx).Create(&audit).Error
}

// isUniqueViolation 兼容未开启 gorm TranslateError 的情况（Postgres SQLSTATE 23505）。
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "23505") ||
		strings.Contains(msg, "duplicate key value violates unique constraint") ||
		strings.Contains(msg, "unique constraint")
}
