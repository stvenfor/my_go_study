package rongcloud

import (
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const defaultAPIBase = "https://api.rong-api.com"

// Config 融云服务端凭证（国内数据中心默认 api.rong-api.com）。
type Config struct {
	AppKey     string
	AppSecret  string
	APIBaseURL string
	HTTPClient *http.Client
}

// Configured 是否具备签发 Token 所需密钥（占位 AppKey 不算）。
func (c Config) Configured() bool {
	key := strings.TrimSpace(c.AppKey)
	secret := strings.TrimSpace(c.AppSecret)
	if key == "" || secret == "" {
		return false
	}
	return !strings.Contains(strings.ToUpper(key), "PLACEHOLDER")
}

// Client 融云 Server API 客户端。
type Client struct {
	cfg Config
}

// NewClient 创建客户端；未配置时仍可构造，调用返回 ErrNotConfigured。
func NewClient(cfg Config) *Client {
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 10 * time.Second}
	}
	httpClient := *cfg.HTTPClient
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	cfg.HTTPClient = &httpClient
	if strings.TrimSpace(cfg.APIBaseURL) == "" {
		cfg.APIBaseURL = defaultAPIBase
	}
	return &Client{cfg: cfg}
}

// ErrNotConfigured 未填 App Key / App Secret。
var ErrNotConfigured = fmt.Errorf("rongcloud not configured")

// TokenResult getToken 成功响应。
type TokenResult struct {
	Code   int    `json:"code"`
	Token  string `json:"token"`
	UserID string `json:"userId"`
}

// GetToken 注册/换取用户 Token（userId=业务 UUID）。
// portraitURI 仅传 http(s) 头像；空或 data: 等本地 URI 时不传给融云。
func (c *Client) GetToken(ctx context.Context, userID, name, portraitURI string) (TokenResult, error) {
	if c == nil || !c.cfg.Configured() {
		return TokenResult{}, ErrNotConfigured
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return TokenResult{}, fmt.Errorf("rongcloud userId empty")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = userID
	}
	form := url.Values{}
	form.Set("userId", userID)
	form.Set("name", name)
	if p := httpPortraitURI(portraitURI); p != "" {
		form.Set("portraitUri", p)
	}
	var out TokenResult
	if err := c.postForm(ctx, "/user/getToken.json", form, &out); err != nil {
		return TokenResult{}, err
	}
	if out.Code != 200 {
		return TokenResult{}, fmt.Errorf("rongcloud getToken code=%d", out.Code)
	}
	if strings.TrimSpace(out.Token) == "" {
		return TokenResult{}, fmt.Errorf("rongcloud getToken empty token")
	}
	if out.UserID != userID {
		return TokenResult{}, fmt.Errorf("rongcloud getToken userId mismatch")
	}
	return out, nil
}

// RefreshUser 更新融云侧用户昵称/头像（/user/refresh.json）。
func (c *Client) RefreshUser(ctx context.Context, userID, name, portraitURI string) error {
	if c == nil || !c.cfg.Configured() {
		return ErrNotConfigured
	}
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return fmt.Errorf("rongcloud userId empty")
	}
	form := url.Values{}
	form.Set("userId", userID)
	if n := strings.TrimSpace(name); n != "" {
		form.Set("name", n)
	}
	if p := httpPortraitURI(portraitURI); p != "" {
		form.Set("portraitUri", p)
	}
	var out struct {
		Code int `json:"code"`
	}
	if err := c.postForm(ctx, "/user/refresh.json", form, &out); err != nil {
		return err
	}
	if out.Code != 200 {
		return fmt.Errorf("rongcloud refreshUser code=%d", out.Code)
	}
	return nil
}

func httpPortraitURI(raw string) string {
	u := strings.TrimSpace(raw)
	if strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") {
		return u
	}
	return ""
}

// CreateGroup 创建群组并把成员加入。
func (c *Client) CreateGroup(ctx context.Context, groupID, groupName string, memberIDs []string) error {
	if c == nil || !c.cfg.Configured() {
		return ErrNotConfigured
	}
	form := url.Values{}
	form.Set("groupId", strings.TrimSpace(groupID))
	form.Set("groupName", strings.TrimSpace(groupName))
	for _, id := range memberIDs {
		id = strings.TrimSpace(id)
		if id != "" {
			form.Add("userId", id)
		}
	}
	var out struct {
		Code int `json:"code"`
	}
	if err := c.postForm(ctx, "/group/create.json", form, &out); err != nil {
		return err
	}
	if out.Code != 200 {
		return fmt.Errorf("rongcloud createGroup code=%d", out.Code)
	}
	return nil
}

// JoinGroup 拉用户入群。
func (c *Client) JoinGroup(ctx context.Context, groupID string, memberIDs []string) error {
	if c == nil || !c.cfg.Configured() {
		return ErrNotConfigured
	}
	form := url.Values{}
	form.Set("groupId", strings.TrimSpace(groupID))
	for _, id := range memberIDs {
		id = strings.TrimSpace(id)
		if id != "" {
			form.Add("userId", id)
		}
	}
	var out struct {
		Code int `json:"code"`
	}
	if err := c.postForm(ctx, "/group/join.json", form, &out); err != nil {
		return err
	}
	if out.Code != 200 {
		return fmt.Errorf("rongcloud joinGroup code=%d", out.Code)
	}
	return nil
}

// QuitGroup 用户退群。
func (c *Client) QuitGroup(ctx context.Context, groupID string, memberIDs []string) error {
	if c == nil || !c.cfg.Configured() {
		return ErrNotConfigured
	}
	form := url.Values{}
	form.Set("groupId", strings.TrimSpace(groupID))
	for _, id := range memberIDs {
		id = strings.TrimSpace(id)
		if id != "" {
			form.Add("userId", id)
		}
	}
	var out struct {
		Code int `json:"code"`
	}
	if err := c.postForm(ctx, "/group/quit.json", form, &out); err != nil {
		return err
	}
	if out.Code != 200 {
		return fmt.Errorf("rongcloud quitGroup code=%d", out.Code)
	}
	return nil
}

// DismissGroup 解散群。
func (c *Client) DismissGroup(ctx context.Context, groupID, operatorUserID string) error {
	if c == nil || !c.cfg.Configured() {
		return ErrNotConfigured
	}
	form := url.Values{}
	form.Set("groupId", strings.TrimSpace(groupID))
	form.Set("userId", strings.TrimSpace(operatorUserID))
	var out struct {
		Code int `json:"code"`
	}
	if err := c.postForm(ctx, "/group/dismiss.json", form, &out); err != nil {
		return err
	}
	if out.Code != 200 {
		return fmt.Errorf("rongcloud dismissGroup code=%d", out.Code)
	}
	return nil
}

func (c *Client) postForm(ctx context.Context, path string, form url.Values, dest any) error {
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	nonce := hex.EncodeToString(random[:])
	ts := strconv.FormatInt(time.Now().UnixMilli(), 10)
	sig := sha1Hex(c.cfg.AppSecret + nonce + ts)

	endpoint := strings.TrimRight(c.cfg.APIBaseURL, "/") + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("rongcloud invalid endpoint")
	}
	if req.URL.Scheme != "https" || req.URL.User != nil {
		return fmt.Errorf("rongcloud endpoint requires HTTPS without URL credentials")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("App-Key", strings.TrimSpace(c.cfg.AppKey))
	req.Header.Set("Nonce", nonce)
	req.Header.Set("Timestamp", ts)
	req.Header.Set("Signature", sig)

	resp, err := c.cfg.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("rongcloud request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("rongcloud http %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("rongcloud response read failed")
	}
	if dest == nil {
		return nil
	}
	if err := json.Unmarshal(body, dest); err != nil {
		return fmt.Errorf("rongcloud invalid response")
	}
	return nil
}

func sha1Hex(s string) string {
	sum := sha1.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}
