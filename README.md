# my_go_study

面向 Flutter 客户端（`my_ai_project`）的 **Go BFF**：Gin + gRPC + GORM + PostgreSQL + Redis + RabbitMQ + Elasticsearch，`go.work` 五模块（`app` / `common` / `core` / `model` / `thunder`）。

**本文是仓库唯一入口**。所有启动、架构、业务域、运维细节都从下面的文档地图进入。

---

## 1. 五分钟上手

> 所有 `go` / `make` 都在**本仓库根目录**执行。

```bash
cp .env.example .env                       # DB / Redis / JWT 等本地默认值
cp configs/supabase.env.example configs/supabase.env
cp .env.local.example .env.local           # SUPABASE_SERVICE_ROLE_KEY（不入库）

make deps-up                               # PostgreSQL + Redis（首次）
make run                                   # HTTP :8080 + gRPC :9090（同进程）
make run-worker                            # queue.enabled=true 时另开终端

curl http://127.0.0.1:8080/health          # {"status":"ok"}
```

局域网 / Docker 整栈（Flutter 真机联调）：

```bash
cp .env.lan.example .env.lan
make lan-up        # 8080 + 9090 + PG/Redis/RabbitMQ/ES + Worker + Prometheus/Grafana
make lan-down
```

细节见 [docs/ops/startup-guide.md](docs/ops/startup-guide.md) 与 [docs/ops/dual-end-lan-startup.md](docs/ops/dual-end-lan-startup.md)。

---

## 2. 目录结构

```text
app/          module app —— 唯一可执行模块（cmd/api、cmd/worker、cmd/scheduler、internal/*）
common/       module common —— 配置 / 日志 / JWT / 指标（零项目内依赖）
core/         module core —— 外部系统驱动（Postgres、Redis、RabbitMQ、Supabase、JPush、融云）
model/        module model —— 实体 + 仓储接口 + 端口定义（零外部依赖）
thunder/      本地三方库（Gin SDK，由 go.work replace 引入，不进 workspace）

docs/         文档（唯一文档根；结构见 §3）
plans/        计划：program / epic / slice（未完成的排期）
openspec/     变更提案（spec-driven，CHANGELOG 式）
.harness/     Agent 编排合同（角色 / 规则 / 当前指针）
migrations/   SQL 迁移（生产唯一 DDL 来源）
scripts/      校验与联调脚本（含 check-docs / check-module-boundaries / check-layer-deps）
```

依赖方向单向：`app → {common, core, model}`、`core → {common, model}`。机检：`./scripts/check-module-boundaries.sh`、`./scripts/check-layer-deps.sh`。

---

## 3. 文档地图

| 想知道什么 | 去哪 |
|------------|------|
| 全部文档索引 | [docs/README.md](docs/README.md) |
| **架构总览（本轮梳理）** | [docs/architecture/overview.md](docs/architecture/overview.md) |
| 分层 / 模块边界 | [docs/architecture/README.md](docs/architecture/README.md) |
| 业务域 → 代码 → 文档对照 | [docs/domains/README.md](docs/domains/README.md) |
| 上手导读 / 联调 playbook | [docs/guides/README.md](docs/guides/README.md) |
| 启动、部署、运维、排障 | [docs/ops/README.md](docs/ops/README.md) |
| 原理、审计、假实现清单 | [docs/reference/README.md](docs/reference/README.md) |
| 架构决策记录（ADR） | [docs/adr/](docs/adr/) |
| 历史验收 / 简化报告 / 已完结 spec | [docs/archive/README.md](docs/archive/README.md) |
| Agent 协作规则（写代码前读） | [AGENTS.md](AGENTS.md) |
| 未完成排期 | [plans/](plans/) |
| 变更提案 | [openspec/README.md](openspec/README.md) |

文档规则（机检 `./scripts/check-docs.sh`）：

1. **唯一文档根是 `docs/`**；不要在根目录或业务目录新建 md（`AGENTS.md` / `README.md` 除外）。
2. 每篇在用文档带 front matter 四行：`status` / `owner` / `last-reviewed` / `supersedes`。
3. 引用用相对于当前文件的路径，**禁止裸文件名**（`README.md` / `spec.md` 这类重名文件必须带目录）。
4. 完结的验收、计划、spec 一律进 `docs/archive/`，不再维护。

---

## 4. 常用命令

```bash
make run / run-worker / run-scheduler   # 三个进程；queue.enabled 时拆开跑
make test                                # 单元测试
make proto                               # api/proto → Go stubs
make lan-up / lan-down                   # Docker 整栈
make check-secrets                       # 密钥入库检查（推送前必跑）
./scripts/check-docs.sh                  # 文档治理机检
./scripts/check-module-boundaries.sh     # 模块边界机检
./scripts/check-layer-deps.sh            # 分层依赖机检
```

---

## 5. 全局约束

1. 两套 Token 勿混用：Flutter 业务走 access token + Redis session；遗留 `/api/v1/user/list` 走 Go 自建 JWT。
2. `SUPABASE_SERVICE_ROLE_KEY` 仅 `.env.local`；推送前 `make check-secrets`。
3. `HTTP :8080` 与 `gRPC :9090` 勿混端口；gRPC 鉴权走 metadata。
4. 新建业务表一律 `wys_` 前缀；生产 DDL 只走 `migrations/*.up.sql`（见 [docs/ops/migration-workflow.md](docs/ops/migration-workflow.md)）。
5. 多模块：workspace 根无 `go.mod`，用 `go -C <模块>` 或 `go build all`；`go build ./...` 已失效。
6. 勿盲跑逐模块 `go mod tidy`（会拉最新版）；依赖必须 pin 版本。
7. 两仓库独立 git，分别 push。
