-- 认证链路加固（P0/P1/P2）：
--   1) users 邮箱唯一（partial unique，软删后允许重新注册）
--   2) refresh token family / device 绑定 / 吊销标记（轮换 + 复用检测）
--   3) 邮箱验证 & 找回密码一次性 token
--   4) 登录审计表
--   5) 账号级 token 版本（改密/注销后一次性作废旧 access token）

ALTER TABLE users ADD COLUMN IF NOT EXISTS token_version INTEGER NOT NULL DEFAULT 0;

-- 只约束未软删的行；lower(email) 兜底应用层大小写归一化。
-- 若历史数据已有重复邮箱，这里会给出明确报错而不是让唯一索引创建失败。
DO $$
DECLARE dup_groups INTEGER;
BEGIN
    SELECT count(*) INTO dup_groups FROM (
        SELECT lower(email)
        FROM users
        WHERE deleted_at IS NULL
        GROUP BY 1
        HAVING count(*) > 1
    ) t;
    IF dup_groups > 0 THEN
        RAISE EXCEPTION 'users 存在 % 组重复邮箱，请先清理重复账号后再执行认证加固迁移', dup_groups;
    END IF;
END $$;

CREATE UNIQUE INDEX IF NOT EXISTS ux_users_email_lower_open
    ON users (lower(email))
    WHERE deleted_at IS NULL;

ALTER TABLE auth_refresh_tokens
    ADD COLUMN IF NOT EXISTS family_id VARCHAR(64),
    ADD COLUMN IF NOT EXISTS device_id VARCHAR(128) NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS revoked_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS replaced_by_hash VARCHAR(64);

CREATE INDEX IF NOT EXISTS ix_auth_refresh_tokens_user_device
    ON auth_refresh_tokens (user_id, device_id);
CREATE INDEX IF NOT EXISTS ix_auth_refresh_tokens_family
    ON auth_refresh_tokens (family_id);

CREATE TABLE IF NOT EXISTS auth_email_tokens (
    id          BIGSERIAL PRIMARY KEY,
    user_id     VARCHAR(64) NOT NULL,
    token_hash  VARCHAR(64) NOT NULL UNIQUE,
    purpose     VARCHAR(32) NOT NULL,
    expires_at  TIMESTAMPTZ NOT NULL,
    consumed_at TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS ix_auth_email_tokens_user_purpose
    ON auth_email_tokens (user_id, purpose);

CREATE TABLE IF NOT EXISTS auth_login_audits (
    id         BIGSERIAL PRIMARY KEY,
    user_id    VARCHAR(64) NOT NULL DEFAULT '',
    email      VARCHAR(255) NOT NULL DEFAULT '',
    ip         VARCHAR(64) NOT NULL DEFAULT '',
    user_agent VARCHAR(512) NOT NULL DEFAULT '',
    device_id  VARCHAR(128) NOT NULL DEFAULT '',
    result     VARCHAR(16) NOT NULL,
    reason     VARCHAR(64) NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS ix_auth_login_audits_user_created
    ON auth_login_audits (user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS ix_auth_login_audits_email_created
    ON auth_login_audits (email, created_at DESC);
