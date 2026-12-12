---
status: active
owner: backend
last-reviewed: 2026-12-12
supersedes: -
---

# 架构

先看 [overview.md](./overview.md)（分层、垂直切片、请求生命周期、已知风险），再按主题深读。

## 索引

| 文档 | 主题 |
|------|------|
| [overview.md](./overview.md) | **本轮深度梳理**：模块边界、分层、装配顺序、路由挂载、数据层、实时链路、认证、可观测、风险清单 |
| [learning-guide.md](./learning-guide.md) | 架构学习导读：分层取舍、三条竖切时序、代价 |
| [project-detail.md](./project-detail.md) | 项目整体说明（定位、能力矩阵、演进史） |
| [local-auth-postgres.md](./local-auth-postgres.md) | 认证后端双 provider（local / Supabase）、本地表与导入 |
| [supabase-integration.md](./supabase-integration.md) | Supabase Auth + PostgREST + RLS 集成方式 |
| [realtime-websocket.md](./realtime-websocket.md) | WebSocket 协议、ticket、补拉、presence |
| [sse-streaming.md](./sse-streaming.md) | SSE 流式（AI 小石头），与 Realtime 分离 |
| [message-queue.md](./message-queue.md) | RabbitMQ + Redis Pub/Sub、DLX 重试、worker 分工 |
| [elasticsearch-transactions.md](./elasticsearch-transactions.md) | 交易全文索引、别名与版本切换 |
| [module-parity-go-flutter.md](./module-parity-go-flutter.md) | Go 模块与 Flutter 模块对齐口径 |
| [deep-dive/](./deep-dive/) | 19 篇逐层精读（含具体文件行号） |
| [diagrams/](./diagrams/) | 架构图（excalidraw / html）与认证时序 xml |

## 一眼看懂分层

```text
app/cmd/{api,worker,scheduler}     进程入口：只做 config → bootstrap → serve
app/internal/bootstrap/            装配层：依赖构造与按开关裁剪（非 main 里堆 800 行）
app/internal/delivery/             HTTP / gRPC / WS / worker 入站适配
app/internal/<domain>/             垂直切片：service + repository + router（每域一个 Registrable）
app/internal/repository/           横切仓储适配（postgres / redis / es / queue / supabase / llm）
app/internal/shared/               跨域共用装配片段（SessionAuthChain、Registrable）
model/{entity,repository,provider} 领域实体、仓储接口、端口
common/  core/                     通用底座 / 外部系统驱动
```

依赖方向单向：`delivery → domain(service) → model 接口 → repository → core → 外部系统`；
`model` 与 `common` 是叶子，不得反向 import `app` / `core`。
机检：`./scripts/check-module-boundaries.sh`、`./scripts/check-layer-deps.sh`。
