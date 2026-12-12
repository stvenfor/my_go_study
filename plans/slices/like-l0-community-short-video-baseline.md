# Slice — like-l0-community-short-video-baseline（草案，待批）

## Slice Brief
- SOURCE_MODULE: `app/internal/short_video`、`app/internal/community` 现有点赞实现
- TARGET_MODULE: 短视频与社区动态点赞正确性、容量基线
- Source entry: `POST|DELETE /api/v1/short-videos/:id/like`、`POST|DELETE /api/v1/community/posts/:id/like`；各自的 `Service.SetLike` 和 `PostgresRepository.AddLike/RemoveLike`
- Target entry: 同上；本 Slice 不改生产请求行为
- 本轮 ONLY:
  - 分别核对并验证两条链路在并发重复点赞、重复取消、点赞与取消交错后，明细和计数一致；社区动态另核对 `heat` 派生值。
  - 产出可复跑的定向压测步骤；两条链路分别覆盖单热点内容和分散内容，并分别记录环境、负载、接口延迟、错误率和 PostgreSQL 锁等待。
  - 根据证据判断 L1 Redis 限流、L2 读取缓存、L3 异步写入各自是否有必要；不设未经测量的容量结论。
- 不做:
  - 不修改 API、点赞事务、数据库结构、Flutter、Redis 写入或 RabbitMQ 路由。
  - 不把单机压测结果外推为生产容量。
- 验收:
  - 两条链路的并发与重复操作定向验证通过；每个 `(内容 ID, 用户 ID)` 最多一条明细，`like_count` 与明细数量一致；社区动态的 `heat` 与公式一致。
  - 两条链路各有压测记录，包含环境、数据量、负载形状、P95/P99、错误率和锁等待；缺少可用环境时标 Partial 并记录阻碍。
  - 两条链路各自的结论指向具体瓶颈或明确说明尚无证据支持进一步架构改造。
- 文件白名单:
  - `app/internal/short_video/*_test.go`
  - `app/internal/community/*_test.go`
  - `scripts/like-baseline.sh`（仅在现有工具不能复跑时新增）
  - `docs/archive/acceptance/2026-11-18-like-l0-community-short-video-baseline.md`
  - `plans/slices/like-l0-community-short-video-baseline.md`
- 文件黑名单:
  - `app/internal/community/`、`app/internal/short_video/` 中非测试文件
  - `app/internal/mall/`、`app/internal/payment/`、`core/queue/`
- 验证命令:
  - `go -C app test ./internal/short_video ./internal/community -run 'Like|ShortVideo|Community' -count=1`
  - `LIKE_IT_DSN=postgres://<user>:<password>@<host>:<port>/like_l0_it?sslmode=disable go -C app test -tags=integration ./internal/short_video ./internal/community -run '^TestLikePostgresConcurrent$' -count=1 -v`（专用空库）
  - `LIKE_ALLOW_WRITE=1 LIKE_BASE_URL=... LIKE_AUTH_FILE=... LIKE_COMMUNITY_IDS=id1,id2,id3 LIKE_VIDEO_IDS=id1,id2,id3 ./scripts/like-baseline.sh`（隔离 API 和测试账号；每业务至少三个未点赞的测试内容，每轮使用独立账号）
- 证据: `docs/archive/acceptance/2026-11-18-like-l0-community-short-video-baseline.md`

## 执行步骤
- [x] 加真实 PostgreSQL 并发用例：两域分别验证重复点赞、重复取消、交错操作后明细与计数；社区动态额外验证 `heat`。
- [x] 在专用空库运行集成用例，记录输出。
- [ ] 在隔离 API 上运行单热点与分散负载，记录延迟和错误率；同时采样 PostgreSQL 锁等待，标明测试账号和内容数量（缺少测试账号/隔离 API，见 Partial 验收记录）。
- [x] 写验收记录与下一阶段决策，不修改业务行为。

## Context Card — like-l0-community-short-video-baseline
- 已完成: 两域真实 PG 并发正确性测试、HTTP 负载脚本和复跑步骤
- 未做/Deferred: HTTP 容量及锁等待实测（Partial）；Redis 限流、读取缓存、异步写入
- 关键文件: `app/internal/short_video/repo_postgres.go`、`app/internal/community/repo_postgres.go`、两域的 `service_test.go`
- harness: post ok? 未运行；定向验证见 acceptance-record
- 下一 Slice 建议: 先取得隔离 API 的 HTTP 容量与锁等待数据，再按瓶颈决定 L1/L2/L3
- 已知坑: 现有两域的 `service_test.go` 不能证明 PostgreSQL 并发事务行为；需要真实数据库证据。社区动态点赞同时更新 `heat`。
