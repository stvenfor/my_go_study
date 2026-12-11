-- 20261211121000_search_outbox.up.sql
--
-- 搜索索引 outbox：写路径在**同一个数据库事务**里落一条事件，relay 异步批量推 ES。
--
-- 解决的问题（P1）：
--   旧实现 Create/Update/Delete 提交后再同步写 ES，进程崩溃/ES 超时会永久丢索引，
--   只能靠人工 reindex。outbox 保证「PG 提交 ⇔ 事件落库」原子，投递至少一次；
--   ES 文档写入按主键幂等，重复投递安全。
--
-- 状态机：pending → processing → done
--                        ↘（失败）pending（指数退避）→ … → dead（超次数，留人工）
-- 只服务交易搜索（aggregate='transaction'），其它聚合可复用同表。

CREATE TABLE IF NOT EXISTS search_outbox (
    id              bigserial   PRIMARY KEY,
    aggregate       text        NOT NULL,
    entity_id       bigint      NOT NULL,
    user_id         text        NOT NULL DEFAULT '',
    op              text        NOT NULL CHECK (op IN ('index', 'delete')),
    -- payload 是建索引时的文档快照（jsonb），delete 事件为 NULL。
    payload         jsonb,
    status          text        NOT NULL DEFAULT 'pending'
                                CHECK (status IN ('pending', 'processing', 'done', 'dead')),
    attempts        integer     NOT NULL DEFAULT 0,
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    last_error      text,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);

-- relay 扫描：status + next_attempt_at 排序取批。
CREATE INDEX IF NOT EXISTS idx_search_outbox_pending
    ON search_outbox (status, next_attempt_at, id);

-- 排障 / 按实体查历史事件。
CREATE INDEX IF NOT EXISTS idx_search_outbox_entity
    ON search_outbox (aggregate, entity_id);

COMMENT ON TABLE search_outbox IS
    '搜索索引异步投递 outbox（至少一次；relay 批量推 ES，按主键幂等）。';
