---
status: active
owner: backend
last-reviewed: 2026-12-12
supersedes: -
---

# 消息队列（RabbitMQ + Redis Pub/Sub）

本文档说明 `my_go_study` 已接入的异步任务队列与多实例 WebSocket 广播方案。

## 架构

```text
Flutter → HTTP POST /realtime/push
              ↓
         Go BFF (cmd/api) ──Publish──► RabbitMQ
              │                              ↓
              │ Subscribe              cmd/worker
              ▼                              ↓
         Redis Pub/Sub ◄──── Publish ── 写 realtime:events + Publish
              ↓
    各 BFF 实例本地 WS Hub → Flutter WebSocket
```

- **RabbitMQ**：任务队列（入队 / 消费）；定时广播由 worker 内 ticker 整点触发。
  - 按任务类型前缀可拆独立队列（`realtime` / `broadcast` / `payment` / `sms`），各自 prefetch、重试上限与 DLQ。
  - 需要「DB 提交即必达」的事件走 **事务 outbox**（`event_outbox` + worker relay），不直接 publish。
- **Redis Pub/Sub**：多实例 BFF 间 WS 广播；离线用户仍靠 `realtime:events` + `/realtime/sync` 补拉。
- **Redis（幂等）**：`mq:dedup:{type}:{task_id}` 保证同一任务只执行一次。

## 配置

`configs/config.yaml`（基础）：

```yaml
queue:
  enabled: false
  rabbitmq:
    url: amqp://guest:guest@localhost:5672/
    queue: my_go_study.tasks
    prefetch: 10
    dlx: my_go_study.tasks.dlx          # 留空则按 <queue>.dlx 派生
    dlq: my_go_study.tasks.dlq          # 留空则按 <queue>.dlq 派生
    max_retries: 3                      # 单条最多尝试次数（含首次），超限进死信
    handler_timeout_seconds: 30         # 单条处理超时，防一条卡死整个 prefetch 窗口
    publisher_confirm: true             # 发布等 broker 落盘确认（吞吐略降，换入队失败可见）
  pubsub:
    channel: realtime:fanout
  dedup_ttl_hours: 24                   # 消费幂等键 mq:dedup:* 的 TTL
  retry_delay_seconds: 0                # 0=立即重投；>0 走 TTL+DLX 延迟队列，指数退避
  # 按任务类型前缀拆独立队列；留空=单队列模式
  routing:
    realtime:  { queue: my_go_study.tasks.realtime,  prefetch: 10, max_retries: 3 }
    broadcast: { queue: my_go_study.tasks.broadcast, prefetch: 2,  max_retries: 3 }
    payment:   { queue: my_go_study.tasks.payment,   prefetch: 2,  max_retries: 5 }
    sms:       { queue: my_go_study.tasks.sms,       prefetch: 4,  max_retries: 5 }
```

`configs/config.yaml` 里 `routing` 默认整段注释掉（单队列，升级前部署零改动）。
每个队列各自一套 DLX/DLQ（`<队列名>.dlx` / `<队列名>.dlq`）与独立消费循环：
某一类打满 prefetch 不会挤占其它类型。未列出的前缀继续回落 `rabbitmq.queue`。

`configs/config.dev.yaml` 默认 `queue.enabled: true`。

环境变量：

| 变量 | 说明 |
|------|------|
| `QUEUE_ENABLED` | `true` / `false` |
| `RABBITMQ_URL` | AMQP URL（默认 `amqp://guest:guest@localhost:5672/`） |
| `RABBITMQ_QUEUE` | 队列名（默认 `my_go_study.tasks`） |
| `RABBITMQ_PREFETCH` | Worker QoS prefetch |
| `RABBITMQ_DLX` / `RABBITMQ_DLQ` | 死信交换机 / 死信队列名 |
| `RABBITMQ_MAX_RETRIES` | 重试上限（<=0 回落 3） |
| `RABBITMQ_HANDLER_TIMEOUT_SECONDS` | 单条超时（<=0 回落 30s） |
| `RABBITMQ_PUBLISHER_CONFIRM` | 关闭发布确认（默认开） |
| `QUEUE_PUBSUB_CHANNEL` | Pub/Sub 频道名 |
| `QUEUE_DEDUP_TTL_HOURS` | 消费幂等键 TTL（默认 24） |
| `QUEUE_RETRY_DELAY_SECONDS` | 失败延迟重投基数（默认 0） |
| `EMAIL_SMTP_HOST` / `EMAIL_SMTP_PORT` / `EMAIL_USERNAME` / `EMAIL_PASSWORD` / `EMAIL_FROM` | 认证邮件 SMTP（留空则 worker 只打日志） |

## 可靠性（重试上限 / 死信 / 确认）

### 有界重试

消费失败**不**用 `Nack(requeue=true)` 计数——实测 RabbitMQ 3.13 在 requeue 重投的消息上既不带 `x-delivery-count` 也不带 `x-death`（`x-death` 只在真正死信时写入），靠 broker 计数会无限重投。改成**应用侧重投**：失败后往同一队列再投一条带 `x-retry-count = 上次值+1` 的新消息，然后 Ack 原消息；`x-retry-count` 达到 `max_retries` 时 `Nack(requeue=false)` → 死信。

- 计数读取顺序：`x-retry-count` → `x-delivery-count` → `x-death.count`（兼容旧消息与人工投递）。
- 计数拿不到且 `redelivered=true` → 直接进死信，宁可牺牲一次重试也不无限循环。
- 重投本身失败 → `Nack(requeue=true)` 保住原消息，绝不 Ack（不丢任务）。
- 所有 `Ack`/`Nack` 的 error 都会记日志（原先被丢弃）。

死信消息可在 DLQ 里查到完整取证：`x-retry-count`、`x-death[{reason:"rejected",count,queue}]`、`x-first-death-*`。

### DLX / DLQ 拓扑与 406 兼容

`core/queue` 启动时声明 `dlx`(direct) + `dlq` + 绑定 + 带 `x-dead-letter-*` 的业务队列，且用**独立临时 channel** 声明（406 会关掉 channel）。

队列参数不可变：若已存在**无 args** 的旧队列，声明会 `PRECONDITION_FAILED (406)`。此时进程**不退出**，改用无 args 沿用旧队列并记
`Warn("task queue args mismatch (406) …", status=degraded)`，代价是死信不生效（`dlq_wired=false`，启动日志可见）。
在维护窗口执行下面脚本重建即恢复：

```bash
bash scripts/rabbitmq-ensure-dlq.sh status            # 看队列/交换机现状
APP_ENV=dev bash scripts/rabbitmq-ensure-dlq.sh recreate --yes   # 删旧队列+DLQ，下次启动自动带 args 重建
bash scripts/rabbitmq-ensure-dlq.sh rename            # 生产零丢失方案：RABBITMQ_QUEUE 切 <queue>.v2
```

`recreate` 只在 `APP_ENV=dev|lan|test` 放行，且必须显式 `--yes`（DLQ 里已有死信会一起没，先 `rabbitmqctl export_definitions`）。

### 单条超时与优雅退出

- 每条消息独立 goroutine（并发度受 prefetch 限制），`Dispatch` 拿到 `context.WithTimeout(context.WithoutCancel(ctx), handler_timeout)`：一条卡死只占自己那份 prefetch，关机 cancel 也不会传染在途任务。
- SIGTERM：`cancel()` → 等消费循环退出 → `consumer.Wait()` 排在途任务收尾 → 关连接。未在途的消息由 broker 重投，不丢。

### 发布确认与失败可见

`publisher_confirm=true` 时 `Channel.Confirm` + 每次发布读一条确认（发布与读确认在同一把锁内串行，保证读到的就是自己那条）。broker nack / confirm channel 关闭 / 等待超时都会返回 error，调用方（`/realtime/push`、广播入队、scheduler-trigger CLI）据此返回 500 或非 0 退出，**不返回「已入队」假象**。

### 断线自动重连（P0-1）

`core/queue/conn.go` 统一管理连接生命周期：

- `conn.NotifyClose` 收到关闭（broker 重启、网络闪断、channel 被 406 关掉）→ 守护 goroutine 置空引用并**指数退避重连**（1s → 2s → 4s … 封顶 30s），成功后按 `setup` 回调**重新声明全部队列拓扑、重开 publisher confirm、重设 Qos**。
- 发布路径等新 channel（`waitChannel(ctx)`，上界是调用方 ctx）：断线期间不假装成功，也不无限堆积；单次发布遇到「channel 已关闭」会触发重建并**重试一次**。publisher nack 属于 broker 明确拒收，不原地重试。
- 消费路径在投递通道关闭后等重连并**重新订阅**，无需重启进程。
- broker 以空库重启时队列会一起消失，重连时重新声明保证不会静默投递到不存在的队列。
- `Close()` 先关 `done` 再等守护 goroutine 退出，避免「刚 dial 成功又泄漏一根连接」。

> 仍属进程内重建：如果 broker 地址/凭据变了，还是得重启进程（改配置）。

### 消费幂等（P0-3）

队列是 at-least-once：重投、outbox relay 重发、手动重放都会让同一 `task_id` 到达多次。worker 在 `Dispatch` 入口做 `SETNX mq:dedup:{type}:{task_id}`（TTL `queue.dedup_ttl_hours`，默认 24h）：

| 情况 | 行为 |
|------|------|
| 首次抢占成功 | 执行业务；成功后**保留**键（TTL 内继续挡重复） |
| 键已存在 | 记 `mq_consume_total{result="duplicate"}` + Info 日志，直接 ACK，**不执行业务** |
| 业务失败 | **先删键再上抛**，让重投能真正重跑（否则第二次会被自己挡成永久丢失） |
| Redis 不可用 | fail-open 继续执行 + `degraded_path_total{name="mq_dedup_unavailable"}`，不把任务链卡进死信 |

### 事务 outbox（P0-2）

「DB 已提交、MQ 发布失败」会永久丢事件（典型：支付已核销但用户收不到通知）。`app/internal/outbox` 提供通用事务 outbox：

```text
业务事务 ──写 event_outbox(pending)──► COMMIT
                                        │
                    worker relay（2s 一轮）│ 认领 pending（FOR UPDATE SKIP LOCKED）
                                        ▼
                              publish 到 MQ（task_id = outbox-<id>）
                                        │
                    成功→done ／ 失败→pending(指数退避) ／ 超 8 次→dead
```

- 写入侧 `outbox.Writer.Enqueue(ctx, events...)` 走 `txdb.DB(ctx, db)`：调用方用 `txdb.Begin` 包住业务写，事件随业务一起提交/回滚。
- `task_id` 由 outbox 主键派生（`outbox-<id>`）：relay 在「发布成功、标记 done 前」崩溃重发时，消费侧幂等键会吃掉重复。
- 首批接入：**支付核销成功 → `realtime:push_notify`「支付成功」**（`payment/settle.go`，与流水置 paid、业务发货同事务）。
- relay 只在 worker 进程跑（单点认领，`SKIP LOCKED` 保证多实例也安全）。API 只写 outbox，所以 **worker 必须在线才有通知**。

### 延迟重投与延迟消息（P1-6）

`queue.retry_delay_seconds > 0` 时，消费失败不再立刻回到队头，而是投到 `<queue>.delay.<档位>s`（`x-message-ttl` + 死信回业务队列），第 n 次重试延迟 `retry_delay * 2^(n-1)`（档位 5s/15s/30s/1m/2m/5m/10m/15m/30m/1h/6h/24h）。0 = 保持历史行为（立即重投）。

`Client.EnqueueDelayed(ctx, env, delay)` 也开放给业务：投递延迟任务（支付超时、提醒）不用自己建队列。延迟队列按档位建、声明走临时 channel（406 只会关掉临时 channel）。

### 死信指标与告警

`common/metrics.NewDepthCollector` 注册 `rabbitmq_dlq_messages{queue="…"}`（由 `cmd/api` 挂载，`/metrics` 暴露）。抓取时 `QueueInspect` 出错则**不输出该指标**——避免「broker 挂了」被误读成「死信为 0」，`absent()` 负责报警。

队列指标（P0-4）：

| 指标 | 类型 | 标签 | 说明 |
|------|------|------|------|
| `mq_publish_total` | counter | `type`, `result`(ok/error/delayed) | 入队结果 |
| `mq_consume_total` | counter | `type`, `result`(ok/retry/retry_failed/dlq/duplicate) | 消费结果 |
| `mq_consume_duration_seconds` | histogram | `type` | 单条处理耗时 |
| `mq_queue_depth` | gauge（拉取） | `queue` | 各业务队列堆积（按 routing 逐条暴露） |
| `rabbitmq_dlq_messages` | gauge（拉取） | `queue` | 死信堆积 |
| `mq_outbox_relay_total` | counter | `result`(processed/failed/dead) | 事务 outbox 投递结果 |

告警规则：

| 规则 | 表达式 | 级别 |
|------|--------|------|
| `MQDeadLettersPresent` | `rabbitmq_dlq_messages > 0`（持续 5m） | critical |
| `MQDeadLetterMetricMissing` | `absent(rabbitmq_dlq_messages)`（持续 10m） | warning |
| `MQQueueBacklog` | `mq_queue_depth > 1000`（持续 15m） | warning |
| `MQConsumeFailing` | `sum(rate(mq_consume_total{result=~"retry\|dlq"}[5m])) > 0.2`（持续 10m） | warning |
| `MQOutboxDead` | `increase(mq_outbox_relay_total{result="dead"}[10m]) > 0` | critical |

校验规则文件用 **`promtool check rules`**（`amtool check-config` 校验的是 alertmanager 自身的配置，不认 `groups:` 顶层）。

## 死信运维（runbook）

```bash
scripts/mq-dlq.sh list                        # 全部队列：messages / unacked / consumers / 死信目标
scripts/mq-dlq.sh peek --queue my_go_study.tasks.dlq --n 5   # 看前 5 条取证（requeue，不消费）
scripts/mq-dlq.sh replay --queue my_go_study.tasks.dlq --target my_go_study.tasks --n 50
scripts/mq-dlq.sh purge  --queue my_go_study.tasks.dlq --yes # 不可逆，确认是垃圾再清
```

处置顺序：

1. `list` 看哪个 DLQ 有堆积（拆队列后每个 `<queue>.dlq` 独立）。
2. `peek` 读 `x-retry-count` / `x-death[].reason` / payload，定位失败原因（常见：下游 5xx、配置缺失、payload 结构变更）。
3. 修复并发布后 `replay`：脚本用 `ack_requeue_false` 取下消息，清空 `headers`（否则 `x-retry-count` 仍是超限值，重投会立刻再次进死信）后重投业务队列；发布失败的原文会打到 stdout，按 payload 手工补。
4. 确认是脏数据/过期任务才 `purge --yes`；危险操作必须两人确认。
5. broker 侧管理 UI：`127.0.0.1:15672`（guest/guest）。

> `replay` 是「先取走再发布」，两步之间进程被杀会丢这一批——脚本已把原文打到 stdout，别把输出丢了。

## 本地运行

在 **`my_go_study/`** 目录下：

```bash
# 依赖：Postgres + Redis + RabbitMQ（Docker 或本机）
# 终端 1：API（HTTP + WS + Pub/Sub 订阅）
make run

# 终端 2：Worker（消费 RabbitMQ 任务）
make run-worker

# 验证
make test-queue-push
```

Docker Compose / `make lan-up` 已包含 `rabbitmq` 与 `worker` 服务（管理 UI：本机 `127.0.0.1:15672`，guest/guest）。

## 任务类型

| 任务 | 类型常量 | 状态 |
|------|----------|------|
| Realtime Push | `realtime:push_notify` | 已实现（消费侧按 task_id 幂等） |
| 定时广播 | `scheduled:broadcast_notify` | 已实现（每小时系统通知） |
| 短信 OTP | `sms:send` | 占位（生产接入 SMS 厂商） |
| 极光注册 | `jpush:register` | 已实现（写入 `wys_push_devices`） |
| 支付查单 / 对账 | `payment:query_pending` / `payment:reconcile` | 已实现（worker ticker 入队） |
| 邮件发送 | `email:send` | 已实现（SMTP；未配 SMTP 时 worker 只打日志） |
| 互动通知扇出 | `notify:fanout` | 已实现（社区点赞/评论/关注 → 单用户推送） |

信封 JSON：`{ "type", "task_id", "payload" }`。

### 邮件异步化（P2-8）

`email:send` 载荷 `{kind, to, token}`，`kind` ∈ `verify_email` / `reset_password`。worker 侧：

- `email.smtp_host` 已配置 → `usecase.SMTPEmailSender`（`net/smtp`，端口默认 587）；
- 未配置 → `usecase.LogEmailSender`（token 打日志，本地联调可用）。

API 侧 `usecase.NewAsyncEmailSender(队列适配器)` 把发信降到「只等入队」。当前装配仍在 `cmd/api/auth_wiring.go` 用同步实现（该文件属认证加固改动、本次不改）；切换时把它换成 `NewAsyncEmailSender(repoqueue.NewEmailEnqueuer(queueClient))` 即可，接口不变。

### 互动通知扇出（P2-9）

社区 `SetLike` / `AddComment` / `FollowUser` 成功后入队 `notify:fanout`（载荷：`userIds` + 通知体 + `extra`），worker 展开成逐用户的 `realtime:push_notify`：

- 子任务 ID = `父 task_id + ":" + userId`：父任务重投/重放不会给同一用户重复入队。
- 通知是 best-effort：入队失败不影响点赞/评论/关注本身（与「问大家」的降级语义一致）。
- `queue.enabled=false` 时装配注入 nil，互动功能不受影响，只是不通知。

ES outbox → MQ 桥接（把 search_outbox 也改成走 MQ）**未做**：现有 `OutboxRelay` 直连 ES 已满足至少一次语义，加一跳只增延迟与运维面；等出现「按账号分片消费」需求再做。

## Push API 响应（异步模式）

`queue.enabled=true` 时，`POST /api/v1/realtime/push` 立即返回：

```json
{
  "data": {
    "queued": true,
    "taskId": "…",
    "delivered": -1
  }
}
```

Worker 投递完成后，客户端通过 WebSocket 实时收到，或断线后 `POST /api/v1/realtime/sync` 补拉。

## 代码入口

| 路径 | 职责 |
|------|------|
| `core/queue/conn.go` | 连接生命周期：断线检测、指数退避重连、重声明拓扑、优雅关闭 |
| `core/queue/consumer.go` | 消费循环、按路由多队列、有界重试、单条超时、重连后重订阅 |
| `core/queue/topology.go` | DLX/DLQ 声明与 406 降级（默认队列 + 每个路由队列） |
| `core/queue/retry.go` | 尝试次数读取（`x-retry-count`/`x-delivery-count`/`x-death`） |
| `core/queue/delayed.go` | 延迟消息档位、延迟队列声明（TTL + DLX） |
| `core/queue/client.go` | 入队、按类型路由、publisher confirm、延迟入队、`Depth()/DLQDepth()` |
| `core/queue/pubsub_broadcaster.go` | Redis Pub/Sub WS 扇出 |
| `app/internal/outbox/` | 事务 outbox：写入（同事务）+ relay（投递 MQ，指数退避 → dead） |
| `app/internal/repository/queue/` | 业务适配器：推送入队、outbox→MQ、notify 扇出、邮件入队 |
| `app/internal/delivery/worker/handler.go` | 消费幂等 + 按 `type` 分发业务（基建与业务分层，见 AGENTS.md 约束 10） |
| `app/cmd/worker/main.go` | Worker 进程入口（多队列消费循环、outbox relay、整点 ticker、优雅退出） |
| `scripts/rabbitmq-ensure-dlq.sh` | 死信拓扑体检 / 重建 / 改名迁移 |
| `scripts/mq-dlq.sh` | 死信 list / peek / replay / purge |
| `app/internal/realtime/push.go` | 同步/异步入队与投递 |
| `app/internal/auth/email_async.go` | 邮件 SMTP 实现 + 异步入队包装 |
| `app/internal/outbox/relay.go` | outbox 认领与投递（`SKIP LOCKED`、退避、dead） |
| `cmd/api/main.go` | 队列指标挂载（DLQ 深度、各队列深度） |

### 重复投递语义（复核结论）

队列是 at-least-once，五类任务的重复投递后果：

| 任务 | 重复投递 | 去重手段 |
|------|----------|----------|
| `realtime:push_notify` | 被 `mq:dedup` 挡掉 | worker SETNX `mq:dedup:{type}:{task_id}`（24h） |
| `scheduled:broadcast_notify` | 被任务级去重 + 调度键挡掉 | `mq:dedup` + `scheduler:dedup:*` + 确定性 taskID |
| `sms:send` | 无副作用（占位，Warn 后丢弃） | — |
| `jpush:register` | 幂等 upsert | 主键覆盖（另有 `mq:dedup`） |
| `payment:query_pending` / `payment:reconcile` | 幂等（查单/对账可重跑） | 业务天然幂等 + `mq:dedup` |
| `email:send` | 会重复发信 | `mq:dedup`（SMTP 不支持去重，发送成功前崩溃仍可能重发） |
| `notify:fanout` | 子任务幂等 | `mq:dedup` + 子任务 ID = 父 ID + 用户 |


## 定时每小时系统通知

每天 **10:00–19:00**（Asia/Shanghai）每小时向**有登录 Session 的用户**（`auth:session:*`）发送 `sys.notify`：

- **在线**：WS 即时 Banner
- **离线登录**：写入 `realtime:events`，重连后 `sync` 补拉

配置（`configs/config.yaml` → `scheduler`）：

```yaml
scheduler:
  enabled: true
  timezone: Asia/Shanghai
  hourly_notify:
    enabled: true
    cron: "0 10-19 * * *"
    title_template: "整点提醒"
    body_template: "现在是 {{hour}}:00，{{message}}"
    default_message: "别错过重要消息"
    expires_minutes: 120
    action:
      type: deeplink
      route: /home
```

Worker 用分钟级 ticker 对齐 cron 小时范围（替代原 Asynq Scheduler）。

**开发环境**（`config.dev.yaml`）默认 `hourly_notify.enabled: false`，用手动触发：

```bash
make trigger-hourly-notify   # 入队 broadcast 任务
make test-scheduled-notify   # 登录 + 触发 + sync 验证
```

**消息体示例**（单用户完整 Envelope）：

```json
{
  "type": "event",
  "topic": "sys.notify",
  "seq": 12,
  "payload": {
    "name": "sys.notify.show",
    "notifyId": "660e8400-e29b-41d4-a716-446655440001",
    "title": "上午好",
    "body": "新的一天开始了，查看今日动态",
    "category": "scheduled",
    "campaignId": "hourly-20260710-10",
    "scheduleSlot": "2026-07-10T10:00:00+08:00",
    "messageType": "hourly_digest",
    "expiresAt": 1739007204000,
    "action": { "type": "deeplink", "route": "/home" }
  }
}
```

## 阶段 2 评估（未实施）

当满足以下**任一**条件时，再评估 NATS JetStream 或 Watermill 抽象层：

- BFF 实例 ≥ 3，Redis Pub/Sub 出现消息风暴或运维痛点
- 拆分为独立 Notification / IM 微服务
- 需要消息回溯、严格顺序的多消费者组

触发前保持当前 **RabbitMQ + Redis Pub/Sub** 方案即可。
