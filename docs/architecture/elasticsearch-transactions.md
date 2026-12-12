---
status: active
owner: backend
last-reviewed: 2026-12-12
supersedes: -
---

# Elasticsearch 交易全文索引

开发/联调用单节点 ES 给 `transactions` 做 note/category/type 全文检索。不索引其它业务表。

## 启用

| 环境 | 配置 |
|------|------|
| `make lan-up` | compose 默认拉起 `elasticsearch`；app `ELASTICSEARCH_URL=http://elasticsearch:9200` |
| 本机 `make run` | 先起 ES（或只起 compose 里的 es），再设 `ELASTICSEARCH_URL=http://127.0.0.1:9200` |
| 关闭 | 不设 / 空 `ELASTICSEARCH_URL`（搜索 API 返回 503；CRUD 不受影响） |

```yaml
elasticsearch:
  url: ""                  # 空 = 关闭
  username: ""             # 可选 Basic Auth（ES 8 默认关 security 时留空）
  password: ""
  index_prefix: "transactions"
  timeout_seconds: 5
```

## 索引与金额口径

- 物理索引 `<index_prefix>_v1`，对外只认**别名** `<index_prefix>`；应用读写都走别名。
- mapping 变更时：`transaction.TransactionsIndexVersion + 1` → 跑全量 reindex → 切换别名，
  调用方无需改 URL。`EnsureIndex` 只在别名不存在时建索引，已存在则跳过（不覆盖 mapping）。
- **旧索引自动升级**：P0 之前物理索引名就是 `transactions`（与别名同名，ES 不允许重名）。
  启动检测到该旧索引时会自动 `_reindex` 到 `transactions_v1` → 删旧索引 → 挂别名；
  reindex 有失败则中止且不删旧索引（数据量大时改用下面的全量 reindex 脚本）。
- 字段：

| 字段 | 类型 | 说明 |
|------|------|------|
| `id` | long | 交易主键 |
| `user_id` | keyword | 会话过滤；不参与全文 |
| `type` | keyword | income/expense |
| `category` | keyword + `text`/`ngram` 子字段 | 过滤用 keyword，搜索用子字段 |
| `note` | text + `keyword`/`ngram` 子字段 | 主搜索字段 |
| `amount` | **scaled_float(scaling_factor=100)** | 与 DB 金额精确到分 |
| `date` | date (`strict_date\|\|yyyy-MM-dd`) | 账目日期 |
| `created_at` / `updated_at` | date | 审计字段 |
| `deleted` | boolean | 预留软删标记，当前恒 false |

- 金额唯一口径：DB `transactions.amount DECIMAL(12,2) NOT NULL DEFAULT 0.00`
  （迁移 `20261211120000_transaction_amount_decimal`），`amount_fen`（整数分）保留双写但不再是唯一真相源。
- 中文分析：standard 分词器把 CJK 切单字，`match` 可命中；另建 `ngram(2-3)` 子字段补片段召回，
  **无需安装 IK 插件**（stock ES 直接可用）。后续要更准可换 IK，只改 mapping 并升版本。

## 写路径（outbox，至少一次）

Postgres 写路径（`app/internal/transaction/repo_postgres.go`）：

1. Create / Update / Delete 与 `search_outbox` 插入在**同一个事务**里提交；
2. API 进程内的 `OutboxRelay`（每 2s）用 `FOR UPDATE SKIP LOCKED` 认领一批，
   NDJSON `_bulk` 推 ES；
3. 成功 → `done`；失败 → `pending` + 指数退避（1s→2s→…封顶 5min），
   超过 8 次 → `dead` 留人工；
4. ES 文档按主键覆盖写，重复投递幂等；delete 事件对不存在文档视为成功。

Supabase 仓储（PostgREST，无本地事务）仍走**同步 best-effort**：失败只打日志
+ `es_transaction_index_failures_total`，HTTP 仍 2xx。

排障 SQL：

```sql
SELECT status, count(*) FROM search_outbox GROUP BY status;
SELECT id, aggregate, entity_id, op, attempts, next_attempt_at, last_error
FROM search_outbox WHERE status <> 'done' ORDER BY id DESC LIMIT 50;
-- 重放 dead：
UPDATE search_outbox SET status='pending', attempts=0, next_attempt_at=now() WHERE id = ...;
-- 定期清理已投递事件（建议 cron 每天一次）：
DELETE FROM search_outbox WHERE status='done' AND updated_at < now() - interval '7 days';
```

## 搜索 API

### 新接口（推荐，统一信封）

```http
GET /api/v1/search/transactions?q=午饭&type=expense&category=餐饮&from=2026-09-01&to=2026-09-30&size=20&sort=date_desc&cursor=...
Authorization: Bearer <access>
X-Session-ID: ...
X-Device-ID: ...
```

| 参数 | 说明 |
|------|------|
| `q` | 全文关键词（note/category/type），空 = 仅按过滤列 |
| `type` / `category` | 精确过滤 |
| `from` / `to` | 日期区间（YYYY-MM-DD，含边界） |
| `size` | 1..100，默认 20 |
| `sort` | `date_desc`(默认) / `date_asc` / `amount_desc` / `amount_asc` |
| `cursor` | 上一页 `next_cursor`（search_after，不透明） |

响应：

```json
{
  "code": 0,
  "message": "success",
  "data": {
    "items": [{
      "id": 8, "user_id": "uuid", "type": "expense", "category": "餐饮",
      "amount": 12.5, "date": "2026-09-28", "note": "午饭",
      "highlight": { "note": ["<em>午饭</em>"], "category": ["<em>餐饮</em>"] }
    }],
    "total": 42,
    "took_ms": 7,
    "next_cursor": "WzE3MzU2MDMyMDAwMDAsMl0",
    "degraded": false
  }
}
```

- **越权防护**：`user_id` 只取会话身份，query 上传 `user_id` 一律忽略。
- `highlight` 是唯一允许的标记：只有 `<em>…</em>`，客户端必须按分段渲染，**不得**当 HTML 执行。
- `degraded=true`：ES 超时或 total 非精确，前端提示「结果可能不完整」。
- 错误：400/10001 参数非法（sort 白名单、日期格式、cursor）；401 未登录；
  503「搜索暂不可用」（ES 未配置/不可用）；502 ES 异常。

### 旧接口（保留兼容）

```http
GET /api/v1/transactions/search?q=午饭&limit=20
```

裸 body `{ "items": [...] }`，无过滤/游标/高亮，Flutter legacy 在用，勿删。

## 全量 reindex

```bash
./scripts/reindex_transactions_es.sh
# 等价：./scripts/load-env.sh go -C app run ./cmd/es-reindex
```

- 幂等：按主键 500 条一批 `_bulk` 覆盖写，可反复执行；
- `amount` 以 `amount_fen` 为准还原（未回填的库回落 amount 列）；
- 已删除的历史文档不会被覆盖清除——mapping/清洁重建时删物理索引后重跑。

## 指标

| 指标 | 说明 |
|------|------|
| `es_transaction_index_failures_total` | 同步 best-effort 写 ES 失败（Supabase 路径） |
| `es_transaction_search_total{result}` | 搜索请求结果：ok/degraded/unavailable/error |
| `es_outbox_relay_total{result}` | outbox 投递：processed/failed/dead |

## 人证（lan-up）

1. 登录后 `POST /api/v1/transactions`（带 note）
2. `GET /api/v1/search/transactions?q=<note片段>` 命中，且 `highlight.note` 含 `<em>`
3. 带 `cursor` 再请求一页，结果不重复
4. 停掉 ES 容器后再 Create：应仍 201；`GET /api/v1/search/transactions` 返回 503
5. 重启 ES 后等 relay 一轮，搜索恢复命中（outbox 保证不丢）
