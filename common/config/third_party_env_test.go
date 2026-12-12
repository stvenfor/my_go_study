package config

import (
	"os"
	"path/filepath"
	"testing"
)

// .env.local（不入库）应能补融云密钥，且不依赖进程环境变量。
func TestApplyLocalThirdPartyDefaultsReadsEnvLocal(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "configs")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatalf("准备 configs 目录失败: %v", err)
	}
	content := "RONGCLOUD_APP_KEY=key-from-local\n" +
		"RONGCLOUD_APP_SECRET=secret-from-local\n" +
		"RONGCLOUD_API_BASE_URL=https://example.test\n"
	if err := os.WriteFile(filepath.Join(root, ".env.local"), []byte(content), 0o600); err != nil {
		t.Fatalf("写入 .env.local 失败: %v", err)
	}

	cfg := &Config{}
	if err := applyLocalThirdPartyDefaults(configDir, cfg); err != nil {
		t.Fatalf("应成功读取 .env.local，实得 %v", err)
	}
	if cfg.ThirdParty.RongCloudAppKey != "key-from-local" {
		t.Fatalf("AppKey 未注入: %q", cfg.ThirdParty.RongCloudAppKey)
	}
	if cfg.ThirdParty.RongCloudAppSecret != "secret-from-local" {
		t.Fatalf("AppSecret 未注入: %q", cfg.ThirdParty.RongCloudAppSecret)
	}
	if cfg.ThirdParty.RongCloudAPIBaseURL != "https://example.test" {
		t.Fatalf("API Base 未注入: %q", cfg.ThirdParty.RongCloudAPIBaseURL)
	}
}

// OS env（viper 已解析进 cfg）优先：.env.local 不得覆盖已有值。
func TestApplyLocalThirdPartyDefaultsKeepsExistingValues(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "configs")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatalf("准备 configs 目录失败: %v", err)
	}
	content := "RONGCLOUD_APP_KEY=from-local\nRONGCLOUD_APP_SECRET=from-local\n"
	if err := os.WriteFile(filepath.Join(root, ".env.local"), []byte(content), 0o600); err != nil {
		t.Fatalf("写入 .env.local 失败: %v", err)
	}

	cfg := &Config{}
	cfg.ThirdParty.RongCloudAppKey = "from-os-env"
	if err := applyLocalThirdPartyDefaults(configDir, cfg); err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	if cfg.ThirdParty.RongCloudAppKey != "from-os-env" {
		t.Fatalf("OS env 应优先，实得 %q", cfg.ThirdParty.RongCloudAppKey)
	}
	if cfg.ThirdParty.RongCloudAppSecret != "from-local" {
		t.Fatalf("空字段应被 .env.local 补齐，实得 %q", cfg.ThirdParty.RongCloudAppSecret)
	}
}

// 没有 .env.local 时必须是空操作，不能因为缺文件导致启动失败。
func TestApplyLocalThirdPartyDefaultsMissingFileIsNoop(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "configs")
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatalf("准备 configs 目录失败: %v", err)
	}
	cfg := &Config{}
	if err := applyLocalThirdPartyDefaults(configDir, cfg); err != nil {
		t.Fatalf("缺文件应返回 nil，实得 %v", err)
	}
	if cfg.ThirdParty.RongCloudAppKey != "" || cfg.ThirdParty.RongCloudAppSecret != "" {
		t.Fatal("缺文件不应写入任何值")
	}
}
