// jwt.go 提供 JWT 生成与校验能力。
package jwt

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"common/config"
	"github.com/golang-jwt/jwt/v5"
)

// Claims 自定义 JWT 载荷。
type Claims struct {
	UserID   uint   `json:"user_id"`
	Username string `json:"username"`
	jwt.RegisteredClaims
}

// Manager JWT 管理器。
type Manager struct {
	keys     map[string][]byte
	activeID string
	issuer   string
	audience string
	ttl      time.Duration
}

// NewManager 创建 JWT 管理器。
// 当前密钥用 key_id 标识签发；previous_secrets 中的旧密钥仍参与验签，支持无感轮换。
func NewManager(cfg config.JWTConfig) *Manager {
	activeID := cfg.KeyIDOrDefault()
	keys := map[string][]byte{activeID: []byte(cfg.Secret)}
	for i, old := range cfg.PreviousSecrets {
		if strings.TrimSpace(old) == "" {
			continue
		}
		keys[fmt.Sprintf("prev-%d", i+1)] = []byte(old)
	}
	return &Manager{
		keys:     keys,
		activeID: activeID,
		issuer:   cfg.IssuerOrDefault(),
		audience: cfg.AudienceOrDefault(),
		ttl:      cfg.JWTExpire(),
	}
}

// Generate 为指定用户签发 token。
func (m *Manager) Generate(userID uint, username string) (string, error) {
	now := time.Now()
	claims := Claims{
		UserID:   userID,
		Username: username,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    m.issuer,
			Audience:  jwt.ClaimStrings{m.audience},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(m.ttl)),
			NotBefore: jwt.NewNumericDate(now),
		},
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	token.Header["kid"] = m.activeID
	signed, err := token.SignedString(m.keys[m.activeID])
	if err != nil {
		return "", fmt.Errorf("签发 JWT 失败: %w", err)
	}
	return signed, nil
}

// Parse 解析并校验 token。
func (m *Manager) Parse(tokenString string) (*Claims, error) {
	token, err := jwt.ParseWithClaims(tokenString, &Claims{}, m.keyFunc,
		m.parseOptions()...,
	)
	if err != nil {
		return nil, fmt.Errorf("解析 JWT 失败: %w", err)
	}

	claims, ok := token.Claims.(*Claims)
	if !ok || !token.Valid {
		return nil, errors.New("无效 token")
	}
	return claims, nil
}

// UUIDClaims 本地 Auth 签发的 JWT（sub = 用户 UUID，对齐 Supabase 用户 id）。
type UUIDClaims struct {
	Email    string `json:"email"`
	Username string `json:"username"`
	// DeviceID 绑定签发设备；登出时只吊销该设备的 refresh token。
	DeviceID string `json:"did,omitempty"`
	// TokenVersion 账号级 token 版本；改密/注销后自增，旧 access token 立即失效。
	TokenVersion int32 `json:"tv,omitempty"`
	jwt.RegisteredClaims
}

// GenerateUUID 为 UUID 用户签发 access token（不含设备绑定，兼容旧调用）。
func (m *Manager) GenerateUUID(userID, email, username string) (string, error) {
	return m.GenerateUUIDWithSession(userID, email, username, "", 0)
}

// GenerateUUIDWithSession 签发带设备绑定与 token 版本的 access token。
func (m *Manager) GenerateUUIDWithSession(userID, email, username, deviceID string, tokenVersion int32) (string, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return "", errors.New("user id 不能为空")
	}
	now := time.Now()
	claims := UUIDClaims{
		Email:        email,
		Username:     username,
		DeviceID:     strings.TrimSpace(deviceID),
		TokenVersion: tokenVersion,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID,
			Issuer:    m.issuer,
			Audience:  jwt.ClaimStrings{m.audience},
			ID:        newJTI(),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(m.ttl)),
			NotBefore: jwt.NewNumericDate(now),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	token.Header["kid"] = m.activeID
	signed, err := token.SignedString(m.keys[m.activeID])
	if err != nil {
		return "", fmt.Errorf("签发 JWT 失败: %w", err)
	}
	return signed, nil
}

// ParseUUID 解析并校验本地 UUID access token。
func (m *Manager) ParseUUID(tokenString string) (*UUIDClaims, error) {
	token, err := jwt.ParseWithClaims(tokenString, &UUIDClaims{}, m.keyFunc,
		m.parseOptions()...,
	)
	if err != nil {
		return nil, fmt.Errorf("解析 JWT 失败: %w", err)
	}
	claims, ok := token.Claims.(*UUIDClaims)
	if !ok || !token.Valid {
		return nil, errors.New("无效 token")
	}
	if strings.TrimSpace(claims.Subject) == "" {
		return nil, errors.New("无效 token: 缺少 sub")
	}
	return claims, nil
}

// keyFunc 按 kid 选择验签密钥；无 kid 的旧 token 用当前密钥。
func (m *Manager) keyFunc(token *jwt.Token) (interface{}, error) {
	if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
		return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
	}
	if kid, ok := token.Header["kid"].(string); ok && kid != "" {
		key, exists := m.keys[kid]
		if !exists {
			return nil, fmt.Errorf("未知 kid: %s", kid)
		}
		return key, nil
	}
	return m.keys[m.activeID], nil
}

func (m *Manager) parseOptions() []jwt.ParserOption {
	opts := []jwt.ParserOption{
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
	}
	if m.issuer != "" {
		opts = append(opts, jwt.WithIssuer(m.issuer))
	}
	if m.audience != "" {
		opts = append(opts, jwt.WithAudience(m.audience))
	}
	return opts
}

func newJTI() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}
