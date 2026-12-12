// local_auth_hardening_test.go 认证加固的单元测试（不依赖 Postgres/Redis）。
package auth

import (
	"app/internal/shared"
	"common/config"
	jwtmanager "common/jwt"
	"context"
	"errors"
	"golang.org/x/crypto/bcrypt"
	"model/entity"
	domainrepo "model/repository"
	"sync"
	"testing"
	"time"
)

// ---------- fakes ----------

type fakeUserRepo struct {
	mu          sync.Mutex
	users       map[string]*entity.User
	byEmail     map[string]string
	createErr   error
	updates     []map[string]any
	lastState   *entity.User
	deactivated []string
	versionBump []string
}

func newFakeUserRepo(users ...*entity.User) *fakeUserRepo {
	r := &fakeUserRepo{users: map[string]*entity.User{}, byEmail: map[string]string{}}
	for _, u := range users {
		r.users[u.UserID] = u
		r.byEmail[u.Email] = u.UserID
	}
	return r
}

func (r *fakeUserRepo) FindByID(_ context.Context, userID string) (*entity.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.users[userID], nil
}

func (r *fakeUserRepo) FindOpenByEmail(_ context.Context, email string) (*entity.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if id, ok := r.byEmail[email]; ok {
		return r.users[id], nil
	}
	return nil, nil
}

func (r *fakeUserRepo) FindOpenByPhone(_ context.Context, phone string) (*entity.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, u := range r.users {
		if u.Phone == phone {
			return u, nil
		}
	}
	return nil, nil
}

func (r *fakeUserRepo) Create(_ context.Context, user *entity.User) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.createErr != nil {
		return r.createErr
	}
	if _, exists := r.byEmail[user.Email]; exists {
		return domainrepo.ErrDuplicateUser
	}
	r.users[user.UserID] = user
	r.byEmail[user.Email] = user.UserID
	return nil
}

func (r *fakeUserRepo) UpdateLoginState(_ context.Context, user *entity.User) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastState = user
	return nil
}

func (r *fakeUserRepo) UpdateFields(_ context.Context, _ string, fields map[string]any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.updates = append(r.updates, fields)
	return nil
}

func (r *fakeUserRepo) Deactivate(_ context.Context, userID string, _ time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deactivated = append(r.deactivated, userID)
	return true, nil
}

func (r *fakeUserRepo) IncrementTokenVersion(_ context.Context, userID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.versionBump = append(r.versionBump, userID)
	return nil
}

type fakeTokenRepo struct {
	mu          sync.Mutex
	refresh     map[string]*entity.AuthRefreshToken
	created     []*entity.AuthRefreshToken
	rotated     []*entity.AuthRefreshToken
	delHash     []string
	delUser     []string
	delDevice   [][2]string
	revoked     []string
	emailTokens map[string]*entity.AuthEmailToken
	consumed    []string
	invalidated []string
}

func newFakeTokenRepo() *fakeTokenRepo {
	return &fakeTokenRepo{refresh: map[string]*entity.AuthRefreshToken{}, emailTokens: map[string]*entity.AuthEmailToken{}}
}

func (r *fakeTokenRepo) CreateRefresh(_ context.Context, token *entity.AuthRefreshToken) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.created = append(r.created, token)
	r.refresh[token.TokenHash] = token
	return nil
}

func (r *fakeTokenRepo) GetRefresh(_ context.Context, hash string) (*entity.AuthRefreshToken, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.refresh[hash], nil
}

func (r *fakeTokenRepo) RotateRefresh(_ context.Context, oldHash string, next *entity.AuthRefreshToken) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.refresh[oldHash]; !ok {
		r.revoked = append(r.revoked, next.FamilyID)
		return domainrepo.ErrRefreshReused
	}
	r.rotated = append(r.rotated, next)
	delete(r.refresh, oldHash)
	r.refresh[next.TokenHash] = next
	return nil
}

func (r *fakeTokenRepo) DeleteRefreshByHash(_ context.Context, hash string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.delHash = append(r.delHash, hash)
	return nil
}

func (r *fakeTokenRepo) DeleteRefreshByUser(_ context.Context, userID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.delUser = append(r.delUser, userID)
	return nil
}

func (r *fakeTokenRepo) DeleteRefreshByDevice(_ context.Context, userID, deviceID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.delDevice = append(r.delDevice, [2]string{userID, deviceID})
	return nil
}

func (r *fakeTokenRepo) RevokeFamily(_ context.Context, familyID string, _ time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.revoked = append(r.revoked, familyID)
	return nil
}

func (r *fakeTokenRepo) CreateEmailToken(_ context.Context, token *entity.AuthEmailToken) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.emailTokens[token.TokenHash] = token
	return nil
}

func (r *fakeTokenRepo) ConsumeEmailToken(_ context.Context, hash, purpose string, at time.Time) (*entity.AuthEmailToken, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	row := r.emailTokens[hash]
	if row == nil || row.Purpose != purpose || row.ConsumedAt != nil || at.After(row.ExpiresAt) {
		return nil, domainrepo.ErrEmailTokenNotFound
	}
	now := at
	row.ConsumedAt = &now
	r.consumed = append(r.consumed, hash)
	return row, nil
}

func (r *fakeTokenRepo) InvalidateEmailTokens(_ context.Context, userID, purpose string, _ time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.invalidated = append(r.invalidated, userID+":"+purpose)
	return nil
}

func testJWTManager() *jwtmanager.Manager {
	return jwtmanager.NewManager(config.JWTConfig{Secret: "unit-test-secret", ExpireMinutes: 30})
}

func newTestAuth(users *fakeUserRepo, tokens *fakeTokenRepo, opts ...LocalAuthOption) *LocalAuthUsecase {
	return NewLocalAuthUsecase(users, tokens, testJWTManager(), config.AuthConfig{}, "dev", opts...)
}

// ---------- tests ----------

func TestRegisterDuplicateMapsToUserExists(t *testing.T) {
	repo := newFakeUserRepo()
	repo.createErr = domainrepo.ErrDuplicateUser
	uc := newTestAuth(repo, newFakeTokenRepo())

	_, err := uc.Register(context.Background(), RegisterInput{
		Username: "alice", Email: "Alice@Example.com", Password: "StrongPass123",
	})
	if !errors.Is(err, ErrUserExists) {
		t.Fatalf("want ErrUserExists, got %v", err)
	}
}

func TestRegisterRejectsWeakPassword(t *testing.T) {
	uc := newTestAuth(newFakeUserRepo(), newFakeTokenRepo())
	_, err := uc.Register(context.Background(), RegisterInput{
		Username: "alice", Email: "alice@example.com", Password: "12345678",
	})
	if !errors.Is(err, shared.ErrWeakPassword) {
		t.Fatalf("want shared.ErrWeakPassword, got %v", err)
	}
}

func TestRegisterRateLimited(t *testing.T) {
	limiter := NewMemoryAuthRateLimiter()
	uc := newTestAuth(newFakeUserRepo(), newFakeTokenRepo(), WithRateLimiter(limiter))
	ctx := WithAuditMeta(context.Background(), AuditMeta{IP: "10.0.0.1"})

	if err := uc.checkRate(ctx, "register:ip", "10.0.0.1", 1, time.Minute); err != nil {
		t.Fatalf("first should pass: %v", err)
	}
	if err := uc.checkRate(ctx, "register:ip", "10.0.0.1", 1, time.Minute); !errors.Is(err, shared.ErrAuthRateLimited) {
		t.Fatalf("second should be limited, got %v", err)
	}
}

func TestRefreshRotationSuccess(t *testing.T) {
	user := &entity.User{UserID: "u-1", Email: "a@b.com", UserName: "alice", Status: entity.UserStatusActive}
	users := newFakeUserRepo(user)
	tokens := newFakeTokenRepo()
	oldHash := hashToken("old-refresh")
	tokens.refresh[oldHash] = &entity.AuthRefreshToken{
		UserID: "u-1", TokenHash: oldHash, FamilyID: "fam-1", DeviceID: "device-a",
		ExpiresAt: time.Now().Add(time.Hour),
	}
	uc := newTestAuth(users, tokens)

	out, err := uc.RefreshToken(context.Background(), "old-refresh")
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if out.RefreshToken == "" || out.RefreshToken == "old-refresh" {
		t.Fatalf("refresh token not rotated: %q", out.RefreshToken)
	}
	if len(tokens.rotated) != 1 || tokens.rotated[0].FamilyID != "fam-1" || tokens.rotated[0].DeviceID != "device-a" {
		t.Fatalf("rotated=%+v", tokens.rotated)
	}
	claims, err := testJWTManager().ParseUUID(out.Token)
	if err != nil {
		t.Fatalf("parse access: %v", err)
	}
	if claims.DeviceID != "device-a" {
		t.Fatalf("did=%q", claims.DeviceID)
	}
}

func TestRefreshReuseRevokesFamily(t *testing.T) {
	now := time.Now()
	tokens := newFakeTokenRepo()
	oldHash := hashToken("reused")
	tokens.refresh[oldHash] = &entity.AuthRefreshToken{
		UserID: "u-1", TokenHash: oldHash, FamilyID: "fam-x", DeviceID: "device-a",
		ExpiresAt: time.Now().Add(time.Hour), RevokedAt: &now,
	}
	uc := newTestAuth(newFakeUserRepo(), tokens)

	if _, err := uc.RefreshToken(context.Background(), "reused"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("want ErrInvalidCredentials, got %v", err)
	}
	if len(tokens.revoked) != 1 || tokens.revoked[0] != "fam-x" {
		t.Fatalf("revoked=%v", tokens.revoked)
	}
}

func TestLogoutOnlyRevokesCurrentDevice(t *testing.T) {
	tokens := newFakeTokenRepo()
	uc := newTestAuth(newFakeUserRepo(), tokens)
	access, err := testJWTManager().GenerateUUIDWithSession("u-1", "a@b.com", "alice", "device-a", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := uc.Logout(context.Background(), access); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if len(tokens.delDevice) != 1 || tokens.delDevice[0] != [2]string{"u-1", "device-a"} {
		t.Fatalf("delDevice=%v", tokens.delDevice)
	}
	if len(tokens.delUser) != 0 {
		t.Fatalf("must not delete all refresh tokens: %v", tokens.delUser)
	}
}

func TestResetPasswordUpdatesHashAndRevokesSessions(t *testing.T) {
	users := newFakeUserRepo(&entity.User{UserID: "u-1", Email: "a@b.com", Status: entity.UserStatusActive})
	tokens := newFakeTokenRepo()
	raw := "reset-raw-token"
	tokens.emailTokens[hashToken(raw)] = &entity.AuthEmailToken{
		UserID: "u-1", TokenHash: hashToken(raw), Purpose: entity.EmailTokenPurposeResetPassword,
		ExpiresAt: time.Now().Add(time.Hour),
	}
	uc := newTestAuth(users, tokens)

	if err := uc.ResetPassword(context.Background(), raw, "NewStrongPass123"); err != nil {
		t.Fatalf("reset: %v", err)
	}
	if len(users.updates) != 1 {
		t.Fatalf("updates=%v", users.updates)
	}
	hash, _ := users.updates[0]["password_hash"].(string)
	if bcrypt.CompareHashAndPassword([]byte(hash), []byte("NewStrongPass123")) != nil {
		t.Fatal("password hash not updated")
	}
	if len(users.versionBump) != 1 || users.versionBump[0] != "u-1" {
		t.Fatalf("version bump=%v", users.versionBump)
	}
	if len(tokens.delUser) != 1 || tokens.delUser[0] != "u-1" {
		t.Fatalf("refresh not revoked: %v", tokens.delUser)
	}
}

func TestVerifyEmailWritesTimestamp(t *testing.T) {
	users := newFakeUserRepo(&entity.User{UserID: "u-1", Email: "a@b.com", Status: entity.UserStatusActive})
	tokens := newFakeTokenRepo()
	raw := "verify-raw-token"
	tokens.emailTokens[hashToken(raw)] = &entity.AuthEmailToken{
		UserID: "u-1", TokenHash: hashToken(raw), Purpose: entity.EmailTokenPurposeVerifyEmail,
		ExpiresAt: time.Now().Add(time.Hour),
	}
	uc := newTestAuth(users, tokens)

	if err := uc.VerifyEmail(context.Background(), raw); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if len(users.updates) != 1 || users.updates[0]["email_verified_at"] == nil {
		t.Fatalf("updates=%v", users.updates)
	}
}

func TestConcurrentRegisterOnlyOneSucceeds(t *testing.T) {
	users := newFakeUserRepo()
	uc := newTestAuth(users, newFakeTokenRepo())

	var wg sync.WaitGroup
	var mu sync.Mutex
	success, duplicate := 0, 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := uc.Register(context.Background(), RegisterInput{
				Username: "alice", Email: "race@example.com", Password: "StrongPass123",
			})
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				success++
			} else if errors.Is(err, ErrUserExists) {
				duplicate++
			}
		}()
	}
	wg.Wait()
	if success != 1 || duplicate != 7 {
		t.Fatalf("success=%d duplicate=%d", success, duplicate)
	}
}

func TestConcurrentRefreshOnlyOneRotates(t *testing.T) {
	user := &entity.User{UserID: "u-1", Email: "a@b.com", UserName: "alice", Status: entity.UserStatusActive}
	tokens := newFakeTokenRepo()
	oldHash := hashToken("race-refresh")
	tokens.refresh[oldHash] = &entity.AuthRefreshToken{
		UserID: "u-1", TokenHash: oldHash, FamilyID: "fam-race", DeviceID: "device-a",
		ExpiresAt: time.Now().Add(time.Hour),
	}
	uc := newTestAuth(newFakeUserRepo(user), tokens)

	var wg sync.WaitGroup
	var mu sync.Mutex
	success, failure := 0, 0
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := uc.RefreshToken(context.Background(), "race-refresh")
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				success++
			} else {
				failure++
			}
		}()
	}
	wg.Wait()
	if success != 1 || failure != 1 {
		t.Fatalf("success=%d failure=%d", success, failure)
	}
}

func TestValidatePassword(t *testing.T) {
	cases := []struct {
		pw   string
		want bool
	}{
		{"StrongPass123", true},
		{"short1A", false},
		{"alllowercaseonly", false},
		{"1234567890123", false},
		{"Passw0rdStrong", true},
		{"1234567890", false}, // 纯数字
	}
	for _, c := range cases {
		err := ValidatePassword(c.pw)
		if (err == nil) != c.want {
			t.Fatalf("pw=%q want ok=%v got %v", c.pw, c.want, err)
		}
	}
}
