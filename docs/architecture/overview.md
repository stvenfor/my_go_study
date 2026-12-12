---
status: active
owner: backend
last-reviewed: 2026-12-12
supersedes: -
---

# 架构总览

本文是 2026-12 对后端做的一次深度梳理结果：**先讲运行形态与依赖方向，再讲装配与请求生命周期，
最后是数据层、实时链路、可观测，以及仍然存在的风险与整改项**。细节文档在文末索引。

---

## 1. 运行形态：三个进程，一个镜像

| 进程 | 入口 | 职责 | 何时需要 |
|------|------|------|----------|
| API | `app/cmd/api` | HTTP(:8080) + gRPC(:9090) + WS；入站适配与业务用例 | 始终 |
| Worker | `app/cmd/worker` | 消费 RabbitMQ（Push / SMS / 邮件等异步任务） | `queue.enabled=true` |
| Scheduler | `app/cmd/scheduler` | 定时任务（整点通知、RAG 周期重建等 ticker） | 需要定时投递时 |

**拆分动机**：早期 worker 既消费队列又跑 ticker，多副本时定时任务会被放大 N 倍；
现在 ticker 只在 scheduler 里跑一次，worker 只消费，扩缩容语义才成立。

## 2. 模块与依赖方向

`go.work` 五个模块，依赖单向、机器可检：

```text
app  ──▶ common
 │  ──▶ core ──▶ common
 │  ──▶ model
 └──────────────▶ model（app 直接依赖）
thunder（本地三方库，replace 引入，不进 workspace）
```

- `model`：实体（`entity/`）、仓储接口（`repository/`）、端口（`provider/`）。零外部依赖，是契约层。
- `common`：配置、日志、JWT、指标。零项目内依赖。
- `core`：外部系统驱动（Postgres、Redis、RabbitMQ、Supabase、JPush、融云）。
- `app`：唯一的可执行模块，含所有业务域与入站适配。

机检：`./scripts/check-module-boundaries.sh`（反向依赖 / 表所有权）、`./scripts/check-layer-deps.sh`（分层）。

## 3. 分层

```text
app/cmd/{api,worker,scheduler}   进程入口（只做 config → bootstrap → serve）
app/internal/bootstrap/          装配层：依赖构造、按开关裁剪、生命周期
app/internal/delivery/           入站适配：http(handler/controller/middleware/dto)、grpc、ws、worker
app/internal/<domain>/           垂直切片：service(+repository+router)，每域实现 shared.Registrable
app/internal/repository/         横切仓储：postgres / redis / es / queue / supabase / llm
app/internal/shared/             跨域装配片段：SessionAuthChain、Registrable
app/internal/{schemaboot,txdb,outbox}  启动 DDL 闸门 / 事务包装 / 事务性 outbox
model/ common/ core/             见上一节
```

**一条业务请求的路径**：

```text
gin middleware（CORS → Prometheus → RequestLogger → InflightLimitByPrefix → SessionAuthChain）
  → <domain>.Router 注册的 handler
  → <domain>.Service（业务规则、事务边界）
  → model/repository 接口
  → app/internal/repository/* 或 core/*（PG / Redis / ES / 外部 API）
  → 响应（ResultModel 或直出 JSON，Flutter 侧两种都有消费方）
```

**为什么要垂直切片**：早期是 `controller → usecase → repository` 三层横切，一个业务改动要在 4 个目录来回跳，
且 `usecase` 包膨胀到 49 个文件、跨域互相 import。切片后每个域自带 service + router，
路由由域自己挂载，域之间只能通过显式接口协作（如 `community.PushNotifier`）。

## 4. 启动与装配

**当前形态**（`app/cmd/api`，按职责拆为 6 个文件）：

```text
main.go             载入配置 / 日志 / PG / Redis / 启动期建表，然后交给装配层
assembly.go         wiring 结构 + bootSchema + buildIdentity + buildEngine + buildGRPC
assembly_domains.go buildDomains（本地分支 Service、交易搜索 outbox、内容域）
assembly_realtime.go buildRealtime（Hub/推送/SSE/客服/社区+文章）+ buildNotifications（JPush/IM）
serve.go            HTTP + gRPC Listen、信号等待、按序优雅关闭
auth_wiring.go      本地认证栈工厂（buildLocalAuthStack）

启动顺序：
  1. APP_ENV → config.Load（含密钥体检、schema 策略闸门）
  2. logger.Init
  3. PostgreSQL + bootSchema（启动期唯一 DDL 入口，见下）
  4. Redis / JWT
  5. assemble()：identity → domains → realtime → notifications → engine → grpc
  6. rt.serve()：HTTP + gRPC Listen → 优雅退出

app/internal/bootstrap/ 负责启动期「非请求路径」的能力：
  Migrate(db)             启动期建表链（仅 auto_migrate=true 时执行）
  SeedIfLab(...)          演示种子统一入口（APP_ENV 非 prod 才写）
  BuildSSEProvider(...)   StreamProvider 装配（无 key 回落 mock）
  BuildCsAgentRAG(...)    客服 Agent 的 Retriever + LLM
  RunRAGReindexer(...)    KB 索引周期重建
```

`schemaboot.Boot` 是**启动期唯一的 DDL 入口**：

| 开关 | 行为 |
|------|------|
| `database.auto_migrate=true`（仅 dev/lab） | 跑 `Required`（建表链）+ `BestEffort`（各域补建表） |
| `auto_migrate=false`（prod / lan 强制） | **零 DDL**，只比对 `schema_migrations` 与 `migrations/*.up.sql` 版本，落后即拒绝启动 |

`auto_migrate` 不看 yaml：`common/config.applySchemaPolicy` 对 `prod/production/lan` 强制置 false，
否则「改一个环境变量就重新打开建表路径」。

## 5. 路由与鉴权

- 每域一个 `Router`，实现 `shared.Registrable{Register(*gin.Engine)}`；`router.Setup` 只遍历 `DomainRouters`。
- 受保护路由统一用 `shared.SessionAuthChain(auth, accountGate)` 拼中间件，禁止裸挂 handler。
- 两套 Token **互不通用**：
  - 业务：access token + Redis session（`X-Session-ID` + `X-Device-ID`），单设备登录，白名单可多设备；
  - 遗留：Go 自建 JWT，仅 `/api/v1/user/list`、`/profile`。
- 路由级 bulkhead：`middleware.InflightLimitByPrefix` 对重接口限在途并发，超限 503 + `Retry-After`；
  各域可声明自己的容量（见 §9 整改项 R6）。
- `/metrics` 只认 TCP 对端地址（loopback 放行 + `METRICS_ALLOW_CIDRS`），不信任 `X-Forwarded-For`。

## 6. 数据层

| 存储 | 用途 | 访问方式 |
|------|------|----------|
| PostgreSQL（本地） | 用户、交易、商品、订单、社区、短视频…（`wys_` 前缀） | GORM；事务用 `app/internal/txdb` |
| Postgres 迁移 | **生产唯一 DDL**：`migrations/*.up.sql` | `make migrate-up`；`schema_migrations` 记录版本 |
| Redis | session、WS ticket、Pub/Sub 扇出、限流 | `app/internal/repository/redis` |
| Supabase | Auth（GoTrue）+ PostgREST + RLS（可选后端） | `core/supabase`、`app/internal/repository/supabase` |
| Elasticsearch | 交易全文检索（可选） | `app/internal/repository/es`；别名 + 版本切换 |
| RabbitMQ | 异步任务与 outbox relay | `core/queue`；DLX 重试 |

**一致性要点**：

1. 金额一律以「分」为整数存储与计算，元只在展示层出现（见 [../reference/money-unit-audit.md](../reference/money-unit-audit.md)）。
2. 跨表写用 `txdb` 显式事务；需要「本地写入 → 异步投递」同事务的，写 `search_outbox` 由 relay 投递。
3. 表有唯一所有者：订单包不得 JOIN 商品表，商品包不得回调订单域（机检见 `check-module-boundaries.sh`）。

## 7. 实时与异步

```text
Flutter ──POST /api/v1/realtime/ws-ticket──▶ Redis（一次性 ticket）
        ──WS /realtime/v1/connect──────▶ WS Hub（首帧 auth + ticket）
                                             │
业务写库 ──▶ PushToUser ──▶ Redis Pub/Sub ──▶ 各实例 Hub ──▶ 客户端
          └─▶ RabbitMQ（queue.enabled）──▶ Worker ──▶ JPush / SMS
```

- WS 是**有状态**的：Hub 按实例内存维护连接，跨实例靠 Redis Pub/Sub 扇出。
- SSE（AI 小石头）与客服 Agent 是**独立路由**，不复用 WS；两者各有并发与超时闸门。
- 异步任务只走 RabbitMQ，不再引入第二套（历史上清掉过 Asynq）。

## 8. 可观测

| 维度 | 手段 |
|------|------|
| 请求 | `middleware.PrometheusHTTP`（QPS / 延迟 / 状态码） |
| 在途 | `http_inflight`、`sse_inflight`、`mq_inflight` |
| 拒绝 | `sse_rejected`（超全局/单用户上限）、bulkhead 503 |
| 资源 | `metrics.NewDBPoolCollector`（等连接时长是「池子不够」的直接证据） |
| 降级 | `degraded_path_total{name}`，与 [../reference/placeholder-inventory.md](../reference/placeholder-inventory.md) 条目一一对应 |
| 告警 | Prometheus → Alertmanager → 飞书 webhook（`make lan-up`，见 [../ops/observability-lan.md](../ops/observability-lan.md)） |

## 9. 已知风险与整改项

| 编号 | 问题 | 现状 |
|------|------|------|
| R1 | 启动期 DDL 与 SQL 迁移双轨，容易漂移 | **已收口**：`applySchemaPolicy` 强制 prod/lan 关 DDL，只校验版本 |
| R2 | `main.go` 968 行，装配逻辑与进程生命周期混在一起 | **部分整改**：启动期 DDL / 演示种子 / SSE·客服·RAG 构造抽到 `app/internal/bootstrap`（main 968 → 768 行）；域装配仍在 `cmd/api` |
| R3 | `common/config/config.go` 1658 行，按域堆在一个文件 | **已整改**：拆成 `config_{db,http,auth,queue,stream,biz}.go`（+ 原有 `third_party.go`），`Load` 门面留在 `config.go`（424 行） |
| R4 | `app/internal/repository/queue/push_enqueuer.go` 反向 import `app/internal/usecase` | **已整改**：移到 `app/internal/adapter/queue`，方向改为 usecase 定端口 → adapter 实现 → core/queue 提供客户端 |
| R5 | `app/internal/mall/service.go` 926 行，一个 Service 装下商品/订单/支付/退款 | **已整改**：按用例拆 `service_{product,cart,order,payment}.go`，共用同一个 `Service` 结构体（service.go 109 行） |
| R6 | bulkhead 前缀与容量硬编码在 `router.go` | **已整改**：域实现 `shared.Bulkhead` 自声明容量，`router.Setup` 汇总（冲突取小值） |
| R7 | 路由表无回归保护，新增域可能重复注册或漏挂 SessionAuth | **已整改**：`router_registry_test.go` 校验路径唯一 + 业务路由必带鉴权链（公开路由须登记白名单） |
| R8 | 文档散落在 10 个目录、多个索引互相冲突 | **已整改**：唯一入口 `README.md` + `docs/` 六层结构 + `check-docs.sh` 机检（CI 阻塞） |

**仍未解决（已知取舍）**：

- `app/internal/delivery/http/router/router.go` 仍保留 `registerXxxRoutes` 老挂载路径，与 `DomainRouters` 双轨并存。
- 部分域（auth / profile / im / realtime / assistant / analytics / push）只切了用例层，HTTP 路由仍集中在 `router.go`，尚未像 mall 那样自带 `Router`。

**本轮已完成（代码结构）**：

- `app/internal/usecase`（49 文件）已解散为垂直切片：`auth`、`profile`、`im`、`realtime`、`assistant`（SSE + 客服）、
  `analytics`、`push`（JPush + 整点通知）；`DomainError` 上提到 `app/internal/shared`。
- `app/cmd/api` 768 行拆为入口（`main.go`）/ 装配（`assembly*.go`）/ 生命周期（`serve.go`）；
  域装配按 identity → domains → realtime → notifications → engine → grpc 分阶段。
- `bootstrap.CommunityPushAdapter` 已删除，桥接器回到装配层（`cmd/api/communityPushBridge`）。

## 10. 延伸阅读

- 架构学习导读（含取舍与代价）：[learning-guide.md](learning-guide.md)
- 逐层精读 19 篇：[deep-dive/](deep-dive/)
- 决策记录：[../adr/](../adr/)
- 业务域对照：[../domains/README.md](../domains/README.md)
