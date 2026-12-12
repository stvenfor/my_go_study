// =============================================================================
// main.go — 应用唯一入口（make run → go -C app run ./cmd/api）
//
// 职责只剩三段：加载配置 → 连接 PG/Redis + 启动期建表 → 装配并运行（见 assembly.go）。
// 具体依赖怎么组装看 assembly*.go，进程生命周期看 serve.go。
// 启动顺序与分层见 docs/architecture/overview.md §4
// =============================================================================
package main

import (
	"fmt"
	"os"

	"common/config"
	jwtmanager "common/jwt"
	"common/logger"
	"common/metrics"
	"core/database"
	"go.uber.org/zap"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "启动失败: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	env := os.Getenv("APP_ENV")
	if env == "" {
		env = "dev"
	}

	cfg, err := config.Load(config.ResolveConfigDir(), env)
	if err != nil {
		return err
	}

	log, err := logger.Init(cfg.Log)
	if err != nil {
		return err
	}
	defer logger.Sync()

	if findings := cfg.SecretFindings(); len(findings) > 0 {
		// lab 环境放行但必须可见：部署前照单改掉（校验入口 common/config/secrets.go）。
		log.Warn("密钥体检：存在联调可用、生产必改的配置",
			zap.Strings("findings", findings),
			zap.String("app_env", cfg.AppEnv),
			zap.String("inventory", "docs/startup-guide.md#密钥"),
		)
	}

	if !cfg.Supabase.Enabled() && !cfg.Auth.IsLocalProvider() {
		log.Warn("Supabase 未启用：请检查 configs/supabase.env，或设置 auth.provider=local")
	}

	db, err := database.NewPostgres(cfg.Database)
	if err != nil {
		return err
	}

	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	defer sqlDB.Close()

	// 连接池指标：等连接时长才是「池子不够」的直接证据（goroutine 数看不出来）。
	metrics.Registry.MustRegister(metrics.NewDBPoolCollector(sqlDB))

	if err := bootSchema(cfg, db, log); err != nil {
		return err
	}

	redisClient, err := database.NewRedis(cfg.Redis)
	if err != nil {
		return err
	}
	defer func() {
		if err := redisClient.Close(); err != nil {
			log.Warn("关闭 Redis 失败", zap.Error(err))
		}
	}()

	rt, err := assemble(cfg, log, db, redisClient, jwtmanager.NewManager(cfg.JWT))
	if err != nil {
		return err
	}
	defer rt.close()

	return rt.serve()
}
