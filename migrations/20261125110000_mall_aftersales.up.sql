-- 商城逆向链路（ma-2）：发货、退货、退货政策、库存流水、退款单补列。
-- 表全部 wys_ 前缀（AGENTS.md 硬规则）；无物理外键，与既有商城表同形。
-- 真相源两份：本文件与 app/internal/repository/postgres/sql/mall_schema.sql 必须同形。

-- ---------- 1. 发货单：一单可拆多包裹，故与订单一对多 ----------
CREATE TABLE IF NOT EXISTS wys_mall_shipment (
  shipment_id      bigserial PRIMARY KEY,
  order_id         bigint NOT NULL,
  store_id         integer NOT NULL,
  status           smallint NOT NULL DEFAULT 0,
  carrier          varchar(64) NOT NULL DEFAULT '',
  tracking_no      varchar(64) NOT NULL DEFAULT '',
  -- 包裹内容快照：[{order_item_id, sku_id, product_title, qty}]。
  items_snapshot   jsonb NOT NULL DEFAULT '[]',
  shipped_at       timestamptz,
  received_at      timestamptz,
  operator_user_id varchar(64) NOT NULL,
  remark           text NOT NULL DEFAULT '',
  created_at       timestamptz NOT NULL DEFAULT now(),
  updated_at       timestamptz NOT NULL DEFAULT now(),
  deleted_at       timestamptz,
  CONSTRAINT chk_wys_mall_shipment_status CHECK (status IN (0, 1, 2, 3)),
  -- 待发货允许空单号；一旦发货（1/2）必须有承运商与运单号，否则手录等于没录。
  CONSTRAINT chk_wys_mall_shipment_tracking CHECK (
    (status = 0)
    OR (status IN (1, 2) AND char_length(btrim(carrier)) > 0 AND char_length(btrim(tracking_no)) > 0)
    OR (status = 3)
  )
);
CREATE INDEX IF NOT EXISTS ix_wys_mall_shipment_order
  ON wys_mall_shipment (order_id) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS ix_wys_mall_shipment_store
  ON wys_mall_shipment (store_id, status) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_wys_mall_shipment_tracking
  ON wys_mall_shipment (order_id, tracking_no) WHERE deleted_at IS NULL AND tracking_no <> '';
COMMENT ON TABLE wys_mall_shipment IS '发货单。后台手录；0 待发货 1 已发货 2 已签收 3 已作废';
COMMENT ON COLUMN wys_mall_shipment.items_snapshot IS '包裹行快照，不随商品改价变化';

-- ---------- 2. 退货/退款申请主单 ----------
CREATE TABLE IF NOT EXISTS wys_mall_return (
  return_id          bigserial PRIMARY KEY,
  return_no          varchar(32) NOT NULL,
  order_id           bigint NOT NULL,
  store_id           integer NOT NULL,
  buyer_user_id      varchar(64) NOT NULL,
  type               smallint NOT NULL,
  status             smallint NOT NULL DEFAULT 0,
  reason_code        varchar(64) NOT NULL DEFAULT '',
  reason_text        text NOT NULL DEFAULT '',
  evidence           jsonb NOT NULL DEFAULT '[]',
  -- 应退金额在审核时锁定；口径与订单一致：amount=应付现金，points=应扣积分。
  refund_amount      numeric(10,2) NOT NULL DEFAULT 0,
  refund_points      bigint NOT NULL DEFAULT 0,
  return_carrier     varchar(64) NOT NULL DEFAULT '',
  return_tracking_no varchar(64) NOT NULL DEFAULT '',
  returned_at        timestamptz,
  reviewer_user_id   varchar(64) NOT NULL DEFAULT '',
  reviewed_at        timestamptz,
  reject_reason      text NOT NULL DEFAULT '',
  completed_at       timestamptz,
  created_at         timestamptz NOT NULL DEFAULT now(),
  updated_at         timestamptz NOT NULL DEFAULT now(),
  deleted_at         timestamptz,
  CONSTRAINT chk_wys_mall_return_type CHECK (type IN (1, 2)),
  CONSTRAINT chk_wys_mall_return_status CHECK (status IN (0, 1, 2, 3, 4, 5, 6)),
  CONSTRAINT chk_wys_mall_return_amount CHECK (refund_amount >= 0),
  CONSTRAINT chk_wys_mall_return_points CHECK (refund_points >= 0),
  -- 退货退款（type=2）走完整链路，申请时可以不填运单；仅退款（type=1）永不该有运单。
  CONSTRAINT chk_wys_mall_return_type_tracking CHECK (
    type = 2 OR return_tracking_no = ''
  )
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_wys_mall_return_no ON wys_mall_return (return_no);
CREATE INDEX IF NOT EXISTS ix_wys_mall_return_buyer
  ON wys_mall_return (buyer_user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS ix_wys_mall_return_store
  ON wys_mall_return (store_id, status) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS ix_wys_mall_return_order
  ON wys_mall_return (order_id) WHERE deleted_at IS NULL;
COMMENT ON TABLE wys_mall_return IS '退货/退款申请单。type 1 仅退款 2 退货退款';
COMMENT ON COLUMN wys_mall_return.status IS '0 待审核 1 已同意 2 已驳回 3 买家已寄回 4 商家已收货 5 已完成 6 已撤销';

-- 同一订单行不能被两个进行中的退货单重复占用（终态 2/5/6 不占用）。
CREATE UNIQUE INDEX IF NOT EXISTS uq_wys_mall_return_active_order
  ON wys_mall_return (order_id) WHERE status IN (0, 1, 3, 4) AND deleted_at IS NULL;

-- ---------- 3. 退货行：按订单行快照拆分数量与退款额 ----------
CREATE TABLE IF NOT EXISTS wys_mall_return_item (
  return_item_id bigserial PRIMARY KEY,
  return_id      bigint NOT NULL,
  order_item_id  bigint NOT NULL,
  sku_id         bigint NOT NULL,
  product_id     bigint NOT NULL,
  kind           smallint NOT NULL,
  qty            integer NOT NULL,
  refund_amount  numeric(10,2) NOT NULL DEFAULT 0,
  refund_points  bigint NOT NULL DEFAULT 0,
  created_at     timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT chk_wys_mall_return_item_qty CHECK (qty > 0),
  CONSTRAINT chk_wys_mall_return_item_kind CHECK (kind IN (0, 1)),
  CONSTRAINT chk_wys_mall_return_item_amount CHECK (refund_amount >= 0),
  CONSTRAINT chk_wys_mall_return_item_points CHECK (refund_points >= 0)
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_wys_mall_return_item_line
  ON wys_mall_return_item (return_id, order_item_id);
CREATE INDEX IF NOT EXISTS ix_wys_mall_return_item_return
  ON wys_mall_return_item (return_id);
CREATE INDEX IF NOT EXISTS ix_wys_mall_return_item_order_item
  ON wys_mall_return_item (order_item_id);
COMMENT ON TABLE wys_mall_return_item IS '退货行；qty 不得超过对应订单行 qty（由服务层校验）';

-- ---------- 4. 退货状态日志：只追加，与 wys_mall_order_log 同形 ----------
CREATE TABLE IF NOT EXISTS wys_mall_return_log (
  log_id        bigserial PRIMARY KEY,
  return_id     bigint NOT NULL,
  from_status   smallint,
  to_status     smallint NOT NULL,
  actor_user_id varchar(64) NOT NULL,
  note          text NOT NULL DEFAULT '',
  created_at    timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT chk_wys_mall_return_log_to CHECK (to_status IN (0, 1, 2, 3, 4, 5, 6))
);
CREATE INDEX IF NOT EXISTS ix_wys_mall_return_log_return ON wys_mall_return_log (return_id);
COMMENT ON TABLE wys_mall_return_log IS '退货状态变更日志，只追加';

-- ---------- 5. 退货政策：子类目 → 父类目 → 门店兜底 → 不可退 ----------
CREATE TABLE IF NOT EXISTS wys_mall_return_policy (
  policy_id         bigserial PRIMARY KEY,
  store_id          integer NOT NULL,
  -- category_id = 0 表示门店级兜底行。
  category_id       bigint NOT NULL DEFAULT 0,
  returnable        smallint NOT NULL DEFAULT 1,
  window_days       integer NOT NULL DEFAULT 7,
  restock_on_refund smallint NOT NULL DEFAULT 1,
  created_at        timestamptz NOT NULL DEFAULT now(),
  updated_at        timestamptz NOT NULL DEFAULT now(),
  deleted_at        timestamptz,
  CONSTRAINT chk_wys_mall_return_policy_returnable CHECK (returnable IN (0, 1)),
  CONSTRAINT chk_wys_mall_return_policy_restock CHECK (restock_on_refund IN (0, 1)),
  CONSTRAINT chk_wys_mall_return_policy_window CHECK (window_days BETWEEN 0 AND 3650)
);
CREATE UNIQUE INDEX IF NOT EXISTS uq_wys_mall_return_policy_scope
  ON wys_mall_return_policy (store_id, category_id) WHERE deleted_at IS NULL;
COMMENT ON TABLE wys_mall_return_policy IS '退货政策。无命中行即判不可退（缺数据不兜底成可退）';

-- ---------- 6. 库存流水：回补/扣减必须留痕 ----------
CREATE TABLE IF NOT EXISTS wys_mall_stock_log (
  log_id           bigserial PRIMARY KEY,
  sku_id           bigint NOT NULL,
  product_id       bigint NOT NULL,
  store_id         integer NOT NULL,
  biz_type         smallint NOT NULL,
  ref_type         varchar(32) NOT NULL DEFAULT '',
  ref_id           varchar(64) NOT NULL DEFAULT '',
  delta            integer NOT NULL,
  before_qty       integer NOT NULL,
  after_qty        integer NOT NULL,
  operator_user_id varchar(64) NOT NULL DEFAULT '',
  created_at       timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT chk_wys_mall_stock_log_biz CHECK (biz_type IN (1, 2, 3, 4, 5)),
  CONSTRAINT chk_wys_mall_stock_log_delta CHECK (delta <> 0),
  CONSTRAINT chk_wys_mall_stock_log_after CHECK (after_qty >= 0)
);
CREATE INDEX IF NOT EXISTS ix_wys_mall_stock_log_sku ON wys_mall_stock_log (sku_id, created_at DESC);
CREATE INDEX IF NOT EXISTS ix_wys_mall_stock_log_ref ON wys_mall_stock_log (ref_type, ref_id);
COMMENT ON TABLE wys_mall_stock_log IS '库存流水。biz_type 1 下单扣减 2 取消回补 3 退货入库 4 后台调整 5 锁定释放';

-- ---------- 7. 退款单补列：幂等锚点 + 积分腿 + 审计 ----------
-- out_refund_no 是渠道退款幂等键；mock 渠道也必须有，换成真渠道时调用方零改动。
ALTER TABLE wys_mall_refund ADD COLUMN IF NOT EXISTS out_refund_no varchar(64) NOT NULL DEFAULT '';
ALTER TABLE wys_mall_refund ADD COLUMN IF NOT EXISTS return_id bigint NOT NULL DEFAULT 0;
ALTER TABLE wys_mall_refund ADD COLUMN IF NOT EXISTS points bigint NOT NULL DEFAULT 0;
ALTER TABLE wys_mall_refund ADD COLUMN IF NOT EXISTS reason text NOT NULL DEFAULT '';
ALTER TABLE wys_mall_refund ADD COLUMN IF NOT EXISTS operator_user_id varchar(64) NOT NULL DEFAULT '';
ALTER TABLE wys_mall_refund ADD COLUMN IF NOT EXISTS succeeded_at timestamptz;
ALTER TABLE wys_mall_refund DROP CONSTRAINT IF EXISTS chk_wys_mall_refund_channel;
ALTER TABLE wys_mall_refund ADD CONSTRAINT chk_wys_mall_refund_channel
  CHECK (payment_channel IN (1, 2, 3, 4, 5, 6));
-- 原 amount > 0 会拒掉纯积分腿（channel=5 时 amount 必为 0），换成按腿判定。
ALTER TABLE wys_mall_refund DROP CONSTRAINT IF EXISTS chk_wys_mall_refund_amount;
ALTER TABLE wys_mall_refund DROP CONSTRAINT IF EXISTS chk_wys_mall_refund_leg;
ALTER TABLE wys_mall_refund ADD CONSTRAINT chk_wys_mall_refund_leg
  CHECK (amount >= 0 AND points >= 0 AND (amount > 0 OR points > 0));
CREATE UNIQUE INDEX IF NOT EXISTS uq_wys_mall_refund_out_no
  ON wys_mall_refund (payment_channel, out_refund_no) WHERE out_refund_no <> '';
CREATE INDEX IF NOT EXISTS ix_wys_mall_refund_return ON wys_mall_refund (return_id) WHERE return_id > 0;

-- ---------- 8. 支付单已退金额：防止同一笔支付被退超 ----------
ALTER TABLE wys_mall_payment ADD COLUMN IF NOT EXISTS refunded_amount numeric(10,2) NOT NULL DEFAULT 0;
ALTER TABLE wys_mall_payment DROP CONSTRAINT IF EXISTS chk_wys_mall_payment_refunded;
ALTER TABLE wys_mall_payment ADD CONSTRAINT chk_wys_mall_payment_refunded
  CHECK (refunded_amount >= 0 AND refunded_amount <= amount);

-- ---------- 9. 修死锁缺陷：已付订单取消被 CHECK 拦死 ----------
-- 原约束要求 status=3 必须 payment_channel IS NULL，但已支付订单的渠道列有值，
-- 于是 CancelPaidOrder 的 UPDATE 永远违反约束（临时库已复现 SQLSTATE 42809）。
-- 收窄为：待支付不得有渠道；已支付/已履约/已关闭必须有渠道；已取消不限。
ALTER TABLE wys_mall_order DROP CONSTRAINT IF EXISTS chk_wys_mall_order_channel_when_paid;
ALTER TABLE wys_mall_order ADD CONSTRAINT chk_wys_mall_order_channel_when_paid CHECK (
  (status = 0 AND payment_channel IS NULL)
  OR (status IN (1, 2, 4) AND payment_channel IS NOT NULL)
  OR (status = 3)
);

-- ---------- 10. 订单行补列：退货按行回补需要知道原始下单量 ----------
-- order_item.qty 已是下单量，此处只补"已退量"用于超额退货拦截。
ALTER TABLE wys_mall_order_item ADD COLUMN IF NOT EXISTS returned_qty integer NOT NULL DEFAULT 0;
ALTER TABLE wys_mall_order_item DROP CONSTRAINT IF EXISTS chk_wys_mall_order_item_returned;
ALTER TABLE wys_mall_order_item ADD CONSTRAINT chk_wys_mall_order_item_returned
  CHECK (returned_qty >= 0 AND returned_qty <= qty);

-- ---------- 11. 权限种子 ----------
INSERT INTO permission (code, name) VALUES
  ('mall.aftersales.write', '写本店售后（发货/退货/退款）')
ON CONFLICT (code) DO NOTHING;

INSERT INTO role_permission (role_code, permission_code) VALUES
  ('store_admin', 'mall.aftersales.write'),
  ('platform_admin', 'mall.aftersales.write')
ON CONFLICT (role_code, permission_code) DO NOTHING;

-- ---------- 12. 下单预占库存：locked_qty（ma-9） ----------
-- 下单只加锁定、支付成功才从 stock_qty 扣减并释放锁定；取消/超时只释放锁定。
-- 可售 = stock_qty - locked_qty，避免超卖与「先到先得」竞态。
ALTER TABLE wys_mall_sku ADD COLUMN IF NOT EXISTS locked_qty integer NOT NULL DEFAULT 0;
ALTER TABLE wys_mall_sku DROP CONSTRAINT IF EXISTS chk_wys_mall_sku_locked;
ALTER TABLE wys_mall_sku ADD CONSTRAINT chk_wys_mall_sku_locked
  CHECK (locked_qty >= 0 AND locked_qty <= stock_qty);
