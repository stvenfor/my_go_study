# my_go_study Agent 开发指南

本文件只管**怎么和 Agent 协作改这个仓库**。仓库是什么、怎么跑、架构如何，见根目录 [README.md](./README.md) 与 [docs/README.md](./docs/README.md)。

### Ponytail

写代码默认走 **Ponytail**（最短可用解）：规则见 [`.cursor/rules/ponytail.mdc`](./.cursor/rules/ponytail.mdc)（`alwaysApply`）。与 Cursor hooks 二选一；本仓库用 rule，不开项目级 hooks（要 `/ponytail lite|full|ultra|off` 再装 hooks 并删掉该 rule）。

### Agent 编排（`.harness`）

多角色 / 多会话任务默认走编排层，**不要**跳过 Brief 与验证直接自称完成：

| 入口 | 路径 |
|------|------|
| 编排总览 | [`.harness/README.md`](./.harness/README.md) |
| 角色合同 | [`.harness/agents/`](./.harness/agents/)（conductor → planner → executor → reviewer） |
| 当前指针 | [`.harness/changes/current.md`](./.harness/changes/current.md) |
| 硬规则 | [`.harness/rules/`](./.harness/rules/) |
| **大型任务三槽流程** | [`.harness/rules/three-slot-orchestration.md`](./.harness/rules/three-slot-orchestration.md)（≤3 agent / 2 实现 + 1 bug / 逐片验收 / 不换 agent / 不绕依赖） |
| 双仓编码 Playbook | [`docs/guides/coding-playbook-dual-repo.md`](./docs/guides/coding-playbook-dual-repo.md)（8 步 / 提示词 / 坑） |

新任务未指定角色时，先读 **conductor**；人批 Brief 与 commit/push。

#### 开新模块一键提示词

规划（先不写码）：

```text
结合双仓（本仓 + ../../my_ai_project）设计 <模块>：
1) CONTEXT 术语草案（含 Avoid） 2) 表/API/权限口径 3) Flutter 对标页与模块边界
4) Program/Epic/Slice backlog；标假实现边界。先方案与 Brief 草稿，等我批再落地。
流程见 docs/guides/coding-playbook-dual-repo.md。
```

执行（Brief 已批）：

```text
执行 plans/slices/<id>.md；只改白名单；Go：定向 go test + go -C app build ./cmd/api（或 go build all）；
Flutter：dart analyze 触及包 + 对标 Brief。写 acceptance-record（存 docs/archive/acceptance/，Partial 可）。
commit/push 等我指令。
```

---

## 一、Agent 修改规范

1. 在本仓库根目录执行 `go` / `make`；Flutter 改动进 `../../my_ai_project` 并读它的 AGENTS。
2. 新增 HTTP 能力走**垂直切片**：`app/internal/<domain>/{service,repository,router}.go`，路由由
   `router.Setup` 遍历 `shared.Registrable` 挂载（见 [docs/architecture/overview.md](./docs/architecture/overview.md) §5）。
3. 新增 gRPC：改 `app/api/proto/**` → `make proto` → `app/internal/delivery/grpc` 实现 → `app/cmd/api` 注册；
   Flutter stubs 在 `my_ai_project/commons/network`（proto 仍以本仓库为源）。
4. 认证错误：HTTP 走 `UserHandler.handleUsecaseError`；gRPC 返回合适的 `status` 码。
5. 业务请求必须用会话里的 `userID` 过滤数据，禁止信任客户端传的 `user_id`。
6. 表结构与 DDL 归发布流程：改 `migrations/*.up.sql`，不要新增启动期 `AutoMigrate`（见 §二.3）。
7. 客服 Agent 与小石头 SSE **分路由**；异步任务走 RabbitMQ，勿再引入 Asynq。
8. service_role 仅 `.env.local`；推送前 `make check-secrets`。
9. 改完必跑：`go build all`、相关 `go test ./...`、`./scripts/check-module-boundaries.sh`、
   `./scripts/check-layer-deps.sh`、`./scripts/check-docs.sh`。

### 何时必须停下来问人

- 要改 `.env` / `configs/*.env` 里的真实密钥、要 `git commit` / `push`、要动 `go.work` 或依赖版本。
- 要引入新依赖、新中间件、新数据库表。
- 需要越过模块边界（`model` / `common` 反向依赖 `app`）。

---

## 二、几条容易踩的硬约束

1. **模块边界不可反向**：`model` / `common` 不得 import `app` 或 `core`；`app/core` 之间也不得循环。
2. **多模块**：workspace 根无 `go.mod`，用 `go -C <模块>` 或 `go build all`；`go build ./...` 已失效。
3. **启动期 DDL 只允许 dev**：`AutoMigrate` 受 `database.auto_migrate` 闸门控制，dev 以外环境一律 false，
   DDL 由 `migrations/*.up.sql` 承担；`schemaboot` 在 `auto_migrate=false` 时只校验版本，落后即拒绝启动。
4. **勿盲跑逐模块 `go mod tidy`**：某模块「缺依赖」时它会去拉最新版（曾把 viper 1.19→1.21、gorm 1.25.12→1.31.2）。
   要加依赖就在该模块 `go.mod` 里显式写 pinned 版本再 tidy；升级依赖必须单独一次改动 + 全量 `make test`。
5. **文档只进 `docs/`**，并按 [README.md](./README.md) §3 的规则带 front matter 与相对链接；完结材料进 `docs/archive/`。
