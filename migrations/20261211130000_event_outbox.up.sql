-- 20261211130000_event_outbox.up.sql
--
-- 通用事务 outbox：业务事务与「要发到 MQ 的事件」原子落库，relay 异步投递。
--
-- 解决的问题（P0）：
--   旧实现先提交 DB、再直接 publish MQ，中间崩溃/断开/confirm 失败就永久丢事件
--   （例如支付已核销但用户永远收不到通知）。outbox 让「DB 提交 ⇔ 事件落库」原子，
--   投递至少一次；消费侧按 task_id 幂等去重。
--
-- 状态机：pending → processing → done
--                        ↘（失败）pending（指数退避）→ … → dead（超次数，留人工）
--
-- 与 search_outbox 的区别：search_outbox 面向 ES 文档（entity_id/op/payload 快照），
-- 本表面向消息（event_type=任务类型，payload=MQ 信封 payload 原文），投递目标是 RabbitMQ。

CREATE TABLE IF NOT EXISTS event_outbox (
    id              bigserial   PRIMARY KEY,
    -- aggregate 业务聚合名（payment / community / auth…），用于排障与按域重放。
    aggregate       text        NOT NULL,
    -- event_type 与队列信封 type 一致（如 realtime:push_notify），relay 直接按它路由。
    event_type      text        NOT NULL,
    payload         jsonb       NOT NULL DEFAULT '{}'::jsonb,
    status          text        NOT NULL DEFAULT 'pending'
                                CHECK (status IN ('pending', 'processing', 'done', 'dead')),
    attempts        integer     NOT NULL DEFAULT 0,
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    last_error      text,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now()
);

-- relay 扫描：status + next_attempt_at 排序取批。
CREATE INDEX IF NOT EXISTS idx_event_outbox_pending
    ON event_outbox (status, next_attempt_at, id);

-- 排障 / 按聚合查历史事件。
CREATE INDEX IF NOT EXISTS idx_event_outbox_aggregate
    ON event_outbox (aggregate, event_type);

COMMENT ON TABLE event_outbox IS
    '通用消息 outbox（至少一次；relay 投递到 RabbitMQ，消费侧按 task_id 幂等）。';
