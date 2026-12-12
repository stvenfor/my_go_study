-- 蓝牙设备域：绑定关系 + 遥测上报。
--
-- 为什么表名不带 wys_ 前缀：wys_ 是「业务内容表」的命名口径，本域两张表是
-- 与 event_outbox / search_outbox 同类的接入侧基建表（由设备上报写入、按
-- SN 查询），故与它们保持一致用不带前缀的裸名。
--
-- 唯一键选择：user_devices 用 (user_id, device_sn) 按用户维度唯一，不用全局唯一。
--   - 同一块硬件会被换绑（转让 / 二次配网 / 售后换机），全局唯一会让「新账号绑定
--     不上」变成死锁，需要人工改库；
--   - 遥测按 device_sn 归集，但读路径（固件 / 列表）一律再带上会话 user_id 过滤，
--     因此跨账号同 SN 不会造成越权读取。
CREATE TABLE IF NOT EXISTS user_devices (
    id               BIGSERIAL    PRIMARY KEY,
    user_id          TEXT         NOT NULL,
    device_sn        TEXT         NOT NULL,
    name             TEXT         NOT NULL DEFAULT '',
    firmware_version TEXT         NOT NULL DEFAULT '',
    -- 从未上报过遥测的绑定记录保持 NULL，客户端据此显示「未上线」而不是 1970。
    last_seen_at     TIMESTAMPTZ,
    created_at       TIMESTAMPTZ  NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ  NOT NULL DEFAULT now(),
    CONSTRAINT user_devices_user_sn_uniq UNIQUE (user_id, device_sn)
);

-- 绑定 upsert 走 (user_id, device_sn) 唯一索引；这条服务于「按 SN 反查归属」
-- （遥测落库后核对 SN 是否属于当前用户、排障时定位设备）。
CREATE INDEX IF NOT EXISTS idx_user_devices_sn
    ON user_devices (device_sn);

COMMENT ON TABLE user_devices IS '用户蓝牙设备绑定（按 user_id + device_sn 唯一，支持换绑）';

CREATE TABLE IF NOT EXISTS device_telemetry (
    id            BIGSERIAL         PRIMARY KEY,
    device_sn     TEXT              NOT NULL,
    metric        TEXT              NOT NULL,
    value         DOUBLE PRECISION  NOT NULL,
    -- 设备侧采样时间（客户端时钟），与 created_at（服务端落库时间）分开存：
    -- 断网补传时两者可能差几小时，排障要看得出是「补传」还是「实时」。
    recorded_at   TIMESTAMPTZ       NOT NULL,
    -- 幂等键：设备板端每条上报生成一次，重试保持不变。
    client_msg_id TEXT              NOT NULL,
    created_at    TIMESTAMPTZ       NOT NULL DEFAULT now(),
    CONSTRAINT device_telemetry_sn_msg_uniq UNIQUE (device_sn, client_msg_id)
);

-- 上报走 ON CONFLICT (device_sn, client_msg_id) DO NOTHING，冲突即幂等命中。
-- 查询索引按 (device_sn, recorded_at DESC)：取某设备最近一段曲线是唯一读法。
CREATE INDEX IF NOT EXISTS idx_device_telemetry_sn_time
    ON device_telemetry (device_sn, recorded_at DESC);

COMMENT ON TABLE device_telemetry IS '设备遥测点（(device_sn, client_msg_id) 唯一保证重传幂等）';
