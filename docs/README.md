---
status: active
owner: backend
last-reviewed: 2026-12-12
supersedes: -
---

# 文档索引

`docs/` 是**唯一文档根**。根目录只放本索引，所有文档按「读者要解决的问题」分六层：

| 层 | 目录 | 回答什么问题 |
|----|------|--------------|
| 架构 | [architecture/](architecture/README.md) | 系统怎么分层、模块边界在哪、数据怎么流 |
| 业务域 | [domains/](domains/README.md) | 某个域有哪些表 / 接口 / 口径 |
| 指南 | [guides/](guides/README.md) | 新人怎么读代码、怎么双仓联调 |
| 运维 | [ops/](ops/README.md) | 怎么起、怎么发版、怎么排障 |
| 参考 | [reference/](reference/README.md) | 原理笔记、审计结论、假实现清单 |
| 归档 | [archive/](archive/README.md) | 已完结的验收 / 简化报告 / spec / 分析 |

另有 [adr/](adr/)：架构决策记录（ADR-0001 ~ ADR-0021，编号只增不改）。
文档规则与机检见 [../README.md](../README.md) §3，检查脚本 `./scripts/check-docs.sh`。

---

## 一眼看懂这套系统

```text
Flutter（my_ai_project）
   │  HTTP :8080（登录 / 业务 / SSE）   gRPC :9090（数据分析）
   ▼
my_go_study（Gin BFF，同进程双端口）
   ├─ Auth：local Postgres 或 Supabase（GoTrue）
   ├─ Session：Redis（单设备登录 + 白名单豁免）
   ├─ 业务数据：本地 PostgreSQL（GORM）／Supabase PostgREST + RLS
   ├─ 异步：RabbitMQ（worker 消费）+ Redis Pub/Sub（WS 扇出）
   ├─ 搜索：Elasticsearch（交易全文，可选）
   └─ 可观测：/metrics → Prometheus / Grafana / Alertmanager
```

更细的分层、依赖方向、请求生命周期 → [architecture/overview.md](architecture/overview.md)。

---

## 按场景找文档

**我要跑起来**

1. [ops/startup-guide.md](ops/startup-guide.md) — 环境、配置、Makefile、Docker
2. [ops/dual-end-lan-startup.md](ops/dual-end-lan-startup.md) — Go + Flutter 两端启动清单
3. [ops/lan-backend-host.md](ops/lan-backend-host.md) — 本机 Mac 当局域网 BFF
4. [guides/lan-ops-abc-beginner.md](guides/lan-ops-abc-beginner.md) — Docker 联调 A/B/C 与排障

**我要改代码**

1. [architecture/overview.md](architecture/overview.md) — 分层 / 垂直切片 / 装配顺序
2. [architecture/learning-guide.md](architecture/learning-guide.md) — 架构学习导读（含取舍与代价）
3. [domains/README.md](domains/README.md) — 域 → 代码 → 文档对照表
4. [guides/coding-playbook-dual-repo.md](guides/coding-playbook-dual-repo.md) — 双仓 8 步编码流程

**我在排查线上问题**

- 可观测：[ops/observability-lan.md](ops/observability-lan.md)
- 迁移与 schema 漂移：[ops/migration-workflow.md](ops/migration-workflow.md)
- 假实现 / 降级路径：[reference/placeholder-inventory.md](reference/placeholder-inventory.md)
- 金额口径：[reference/money-unit-audit.md](reference/money-unit-audit.md)

**我要理解某条链路**

| 链路 | 文档 |
|------|------|
| 认证与会话 | [architecture/local-auth-postgres.md](architecture/local-auth-postgres.md) · [guides/auth-beginner-walkthrough.md](guides/auth-beginner-walkthrough.md) |
| 实时 WebSocket | [architecture/realtime-websocket.md](architecture/realtime-websocket.md) · [guides/realtime-beginner-walkthrough.md](guides/realtime-beginner-walkthrough.md) |
| SSE / AI 小石头 | [architecture/sse-streaming.md](architecture/sse-streaming.md) |
| 客服 Agent | [domains/cs-agent-eino.md](domains/cs-agent-eino.md) |
| 消息队列 | [architecture/message-queue.md](architecture/message-queue.md) |
| 交易全文检索 | [architecture/elasticsearch-transactions.md](architecture/elasticsearch-transactions.md) |
| gRPC 数据分析 | [guides/gin-http-vs-grpc.md](guides/gin-http-vs-grpc.md) · [guides/analytics-flutter-trial.md](guides/analytics-flutter-trial.md) |
| Supabase 集成 | [architecture/supabase-integration.md](architecture/supabase-integration.md) |
| 双端模块对齐 | [architecture/module-parity-go-flutter.md](architecture/module-parity-go-flutter.md) |
| 整体项目说明 | [architecture/project-detail.md](architecture/project-detail.md) |

**我想看完整代码地图**

- [architecture/deep-dive/](architecture/deep-dive/) — 19 篇逐层精读（工程结构、配置、启动、路由、认证、各业务域、数据层、可观测）

---

## 历史材料（不再维护）

- 验收记录 34 篇：[archive/acceptance/](archive/acceptance/)
- 双端简化报告（R1 期 24 篇 / R2 期 27 篇）：[archive/simplify-r1/](archive/simplify-r1/) · [archive/simplify-r2/](archive/simplify-r2/)
- 已落地 spec（8 个特性）：[archive/specs/](archive/specs/)
- 调试记录 / 设计稿 / 差距分析：[archive/README.md](archive/README.md)
