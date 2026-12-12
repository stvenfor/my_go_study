// auth_repo_integration_test.go 认证仓储的 Postgres 集成测试。
//
// 默认跳过；设置 AUTH_IT_DATABASE_URL 后运行：
//
//	AUTH_IT_DATABASE_URL='host=localhost user=postgres password=postgres dbname=test port=5432 sslmode=disable' \
//	  go test ./internal/repository/postgres -run TestAuthRepositoryIntegration -v
package postgres

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	gormpostgres "gorm.io/driver/postgres"
	"gorm.io/gorm"
	"model/entity"
	domainrepo "model/repository"
)

func TestAuthRepositoryIntegration(t *testing.T) {
	dsn := os.Getenv("AUTH_IT_DATABASE_URL")
	if dsn == "" {
		t.Skip("未设置 AUTH_IT_DATABASE_URL，跳过 Postgres 集成测试")
	}
	db, err := gorm.Open(gormpostgres.New(gormpostgres.Config{DSN: dsn}), &gorm.Config{})
	if err != nil {
		t.Fatalf("连接数据库失败: %v", err)
	}
	if err := db.AutoMigrate(&entity.User{}, &entity.AuthRefreshToken{}, &entity.AuthEmailToken{}); err != nil {
		t.Fatalf("建表失败: %v", err)
	}
	repo := NewAuthRepository(db)
	ctx := context.Background()
	suffix := time.Now().UnixNano()

	// 1) 邮箱唯一约束：大小写不同也命中同一索引。
	u1 := &entity.User{
		UserID: fmt.Sprintf("it-u1-%d", suffix), UserName: "it1",
		Email: fmt.Sprintf("it-%d@example.com", suffix), PasswordHash: "x", Status: entity.UserStatusActive,
	}
	if err := repo.Create(ctx, u1); err != nil {
		t.Fatalf("首次创建失败: %v", err)
	}
	t.Cleanup(func() { db.Unscoped().Where("user_id = ?", u1.UserID).Delete(&entity.User{}) })

	u2 := &entity.User{
		UserID: fmt.Sprintf("it-u2-%d", suffix), UserName: "it2",
		Email: fmt.Sprintf("IT-%d@Example.com", suffix), PasswordHash: "x", Status: entity.UserStatusActive,
	}
	if err := repo.Create(ctx, u2); !errors.Is(err, domainrepo.ErrDuplicateUser) {
		t.Fatalf("want ErrDuplicateUser, got %v", err)
	}

	// 2) refresh 轮换 + 复用检测。
	old := &entity.AuthRefreshToken{
		UserID: u1.UserID, TokenHash: fmt.Sprintf("old-%d", suffix), FamilyID: fmt.Sprintf("fam-%d", suffix),
		DeviceID: "device-a", ExpiresAt: time.Now().Add(time.Hour),
	}
	if err := repo.CreateRefresh(ctx, old); err != nil {
		t.Fatalf("创建 refresh 失败: %v", err)
	}
	t.Cleanup(func() { db.Where("user_id = ?", u1.UserID).Delete(&entity.AuthRefreshToken{}) })

	next := &entity.AuthRefreshToken{
		UserID: u1.UserID, TokenHash: fmt.Sprintf("next-%d", suffix), FamilyID: old.FamilyID,
		DeviceID: "device-a", ExpiresAt: time.Now().Add(time.Hour),
	}
	if err := repo.RotateRefresh(ctx, old.TokenHash, next); err != nil {
		t.Fatalf("轮换失败: %v", err)
	}
	if err := repo.RotateRefresh(ctx, old.TokenHash, &entity.AuthRefreshToken{
		UserID: u1.UserID, TokenHash: fmt.Sprintf("next2-%d", suffix), FamilyID: old.FamilyID,
		DeviceID: "device-a", ExpiresAt: time.Now().Add(time.Hour),
	}); !errors.Is(err, domainrepo.ErrRefreshReused) {
		t.Fatalf("want ErrRefreshReused, got %v", err)
	}
	var revoked []entity.AuthRefreshToken
	if err := db.Where("family_id = ? AND revoked_at IS NOT NULL", old.FamilyID).
		Find(&revoked).Error; err != nil {
		t.Fatalf("查询吊销状态失败: %v", err)
	}
	if len(revoked) == 0 {
		t.Fatal("复用检测未吊销 family")
	}

	// 3) 邮箱 token 只能消费一次。
	tokenHash := fmt.Sprintf("email-%d", suffix)
	if err := repo.CreateEmailToken(ctx, &entity.AuthEmailToken{
		UserID: u1.UserID, TokenHash: tokenHash, Purpose: entity.EmailTokenPurposeVerifyEmail,
		ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("创建邮箱 token 失败: %v", err)
	}
	t.Cleanup(func() { db.Where("token_hash = ?", tokenHash).Delete(&entity.AuthEmailToken{}) })
	if _, err := repo.ConsumeEmailToken(ctx, tokenHash, entity.EmailTokenPurposeVerifyEmail, time.Now()); err != nil {
		t.Fatalf("首次消费失败: %v", err)
	}
	if _, err := repo.ConsumeEmailToken(ctx, tokenHash, entity.EmailTokenPurposeVerifyEmail, time.Now()); !errors.Is(err, domainrepo.ErrEmailTokenNotFound) {
		t.Fatalf("want ErrEmailTokenNotFound, got %v", err)
	}
}
