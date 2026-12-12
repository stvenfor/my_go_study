---
status: active
owner: backend
last-reviewed: 2026-12-12
supersedes: -
---

# 运维

启动、部署、迁移、观测、排障。

| 文档 | 用途 |
|------|------|
| [startup-guide.md](startup-guide.md) | 环境依赖、配置加载顺序、Makefile、Docker、密钥体检 |
| [dual-end-lan-startup.md](dual-end-lan-startup.md) | Go + Flutter 两端启动配置清单（真机联调） |
| [lan-backend-host.md](lan-backend-host.md) | 本机 Mac 当局域网 BFF，`make lan-up` 与 IP 同步 |
| [observability-lan.md](observability-lan.md) | Prometheus / Grafana / Alertmanager / 飞书告警 |
| [migration-workflow.md](migration-workflow.md) | SQL 迁移流程、`schema_migrations` 版本闸门、常见坑 |
| [unified-comments-backfill-runbook.md](unified-comments-backfill-runbook.md) | 评论回填运维手册（分阶段、可中断） |

## 发布前检查

```bash
make check-secrets                     # 密钥入库检查（service_role 真值 = 硬失败）
./scripts/check-docs.sh                # 文档链接 / front matter
./scripts/check-module-boundaries.sh   # 模块边界
./scripts/check-layer-deps.sh          # 分层依赖
go build all && make test
```

生产约束：`database.auto_migrate=false`（启动期零 DDL），DDL 只走 `make migrate-up`；
启动时 `schemaboot` 校验 `schema_migrations` 版本，落后即拒绝启动。
