---
status: archived
owner: backend
last-reviewed: 2026-12-12
supersedes: -
---

# 点赞 L0 验收记录（2026-11-18）

状态：**Partial**。两域 PostgreSQL 并发正确性已验证；HTTP 负载、锁等待和生产容量结论未取得。

## 范围与环境

- 业务：社区动态 `wys_posts`/`wys_post_likes`，短视频 `wys_short_videos`/`wys_short_video_likes`。
- PostgreSQL 16 Alpine 一次性容器，随机本机端口，专用空库 `like_l0_it`；测试结束容器自动删除。每域建立自己的两张表，测试结束删除。
- 并发用例使用新建内容：24 个相同用户请求分别测试重复点赞、重复取消、点赞取消交错；24 个不同用户同时点赞同一热点内容。社区动态的 `comment_count=2`，每阶段同时核对 `heat = like_count*2 + comment_count`。

## 已执行验证

| 验证 | 结果 |
| --- | --- |
| `go -C app test ./internal/short_video ./internal/community -run 'Like|ShortVideo|Community' -count=1` | 两包通过 |
| `go -C app test -tags=integration ./internal/short_video ./internal/community -run '^$' -count=1` | 两包集成用例编译通过；无用例执行 |
| 临时 PG16 + `LIKE_IT_DSN=.../like_l0_it`，执行 `go -C app test -tags=integration ./internal/short_video ./internal/community -run '^TestLikePostgresConcurrent$' -count=1 -v` | 两包各 4 个并发子场景全部 PASS；明细数、`like_count` 和社区动态 `heat` 断言通过 |
| `bash -n scripts/like-baseline.sh`、`./scripts/check-brief.sh plans/slices/like-l0-community-short-video-baseline.md`、`git diff --check` | 全部通过 |

## HTTP 容量复跑步骤

在隔离 API 中准备至少 3 条**尚未被测试用户点赞**的社区动态、3 条短视频，以及 `LIKE_REQUESTS` 个不同的测试用户。将每个用户的 `token,session_id,device_id` 写在仓库外的 CSV（例如 `/tmp/like-auth.csv`），不要提交凭据。独立运行社区热点、社区分散、短视频热点、短视频分散；脚本会依次执行四种负载，热点使用第一个 ID，分散使用其余 ID。

```bash
LIKE_ALLOW_WRITE=1 \
LIKE_BASE_URL=http://127.0.0.1:8080 \
LIKE_AUTH_FILE=/tmp/like-auth.csv \
LIKE_COMMUNITY_IDS=post1,post2,post3 \
LIKE_VIDEO_IDS=video1,video2,video3 \
LIKE_REQUESTS=200 LIKE_CONCURRENCY=20 \
./scripts/like-baseline.sh
```

脚本输出每域、每负载形状的完成 RPS、P95/P99、非 2xx 错误率和状态码。记录 API/PG 实例规格、内容数、测试用户数、并发数及多组负载。压测期间另采样 PostgreSQL `pg_stat_activity` 中 `wait_event_type='Lock'` 的连接数，并结合 `pg_stat_statements` 或数据库监控记录点赞更新的耗时；不能把一次性测试的完成 RPS 当作稳定容量。

同一组 ID/账号已被脚本点赞后，再次运行主要测到重复请求；下一轮写入容量测试需准备新内容，或先用相同账号取消点赞。采样锁等待时可用以下只读 SQL，分别看两张内容表关联的更新：

```sql
SELECT wait_event_type, wait_event, count(*)
FROM pg_stat_activity
WHERE datname = current_database()
  AND pid <> pg_backend_pid()
  AND (query ILIKE '%wys_posts%' OR query ILIKE '%wys_short_videos%')
GROUP BY wait_event_type, wait_event;
```

## 未完成与判断

- 本轮没有隔离 API 和足量独立账号/测试内容，因此未运行 HTTP 负载脚本，也没有 P95/P99、错误率或锁等待数据。L0 的容量验收保持 Partial。
- 当前证据只支持“两域在上述并发正确性场景下无计数漂移”，不支持声称 Redis 限流、读缓存或异步写入已必要。L1/L2/L3 的实施决策等待上述负载结果。
- `short_video` 演示种子会直接设置非零 `like_count`，未同步创建点赞明细（`app/internal/short_video/repo_seed.go`）；审计既有演示数据时需与新建空内容区分。此次测试只对新建内容断言明细与计数一致，未修改种子逻辑。

## 最终复核

`check-brief`、脚本语法、`git diff --check` 均通过。HTTP 负载与锁等待仍待隔离环境实测，不勾 Full Accept。未运行全量测试或构建；本 Slice 仅新增测试、脚本与文档，未修改生产 Go 代码。
