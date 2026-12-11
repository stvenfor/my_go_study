-- 库存预留表：把「下单占库存」从订单事务里拆出来，支撑 order → catalog 的三段式。
--
-- 语义：
--   status 0=reserved（已占 locked_qty） 1=confirmed（已实扣 stock_qty）
--          2=released（已释放）          3=expired（超时释放）
--   (order_no, sku_id) 唯一 → 同一订单重复调用 ReserveAndQuote 不会重复占库存。
CREATE TABLE IF NOT EXISTS wys_mall_stock_reservation (
    reservation_id  BIGSERIAL PRIMARY KEY,
    order_no        VARCHAR(64)  NOT NULL,
    sku_id          BIGINT       NOT NULL,
    qty             INTEGER      NOT NULL CHECK (qty > 0),
    status          SMALLINT     NOT NULL DEFAULT 0,
    expires_at      TIMESTAMPTZ  NOT NULL,
    created_at      TIMESTAMPTZ  NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ  NOT NULL DEFAULT now(),
    CONSTRAINT wys_mall_stock_reservation_order_sku_uniq UNIQUE (order_no, sku_id)
);

-- 对账扫描：找过期未确认的预留（status=0 且 expires_at 已过）。
CREATE INDEX IF NOT EXISTS idx_mall_stock_reservation_expire
    ON wys_mall_stock_reservation (status, expires_at);

COMMENT ON TABLE wys_mall_stock_reservation IS '库存预留：下单占 locked_qty，支付确认实扣，取消/超时释放';
