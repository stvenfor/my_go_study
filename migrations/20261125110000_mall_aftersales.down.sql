-- 商城逆向链路（ma-2）的 down：删表顺序与依赖相反，约束回退到原形。
-- 注意：wys_mall_order 的 channel CHECK 回退后，「已付转取消」会重新被拦（那是本迁移要修的缺陷）。
DROP INDEX IF EXISTS ix_wys_mall_refund_return;
DROP INDEX IF EXISTS uq_wys_mall_refund_out_no;
ALTER TABLE wys_mall_refund DROP CONSTRAINT IF EXISTS chk_wys_mall_refund_leg;
ALTER TABLE wys_mall_refund DROP CONSTRAINT IF EXISTS chk_wys_mall_refund_channel;
ALTER TABLE wys_mall_refund ADD CONSTRAINT chk_wys_mall_refund_channel
  CHECK (payment_channel IN (1, 2, 3, 4));
-- 回退到 amount > 0 后，纯积分腿退款单（amount=0）会被拒；这是有意的破坏性回退，
-- 真数据场景要先人工把积分腿折叠掉再执行本 down。
ALTER TABLE wys_mall_refund ADD CONSTRAINT chk_wys_mall_refund_amount CHECK (amount > 0);
ALTER TABLE wys_mall_refund DROP COLUMN IF EXISTS out_refund_no;
ALTER TABLE wys_mall_refund DROP COLUMN IF EXISTS return_id;
ALTER TABLE wys_mall_refund DROP COLUMN IF EXISTS points;
ALTER TABLE wys_mall_refund DROP COLUMN IF EXISTS reason;
ALTER TABLE wys_mall_refund DROP COLUMN IF EXISTS operator_user_id;
ALTER TABLE wys_mall_refund DROP COLUMN IF EXISTS succeeded_at;

ALTER TABLE wys_mall_payment DROP CONSTRAINT IF EXISTS chk_wys_mall_payment_refunded;
ALTER TABLE wys_mall_payment DROP COLUMN IF EXISTS refunded_amount;

ALTER TABLE wys_mall_order_item DROP CONSTRAINT IF EXISTS chk_wys_mall_order_item_returned;
ALTER TABLE wys_mall_order_item DROP COLUMN IF EXISTS returned_qty;

ALTER TABLE wys_mall_order DROP CONSTRAINT IF EXISTS chk_wys_mall_order_channel_when_paid;
ALTER TABLE wys_mall_order ADD CONSTRAINT chk_wys_mall_order_channel_when_paid CHECK (
  (status IN (0, 3) AND payment_channel IS NULL)
  OR (status IN (1, 2, 4) AND payment_channel IS NOT NULL)
);

DELETE FROM role_permission WHERE permission_code = 'mall.aftersales.write';
DELETE FROM permission WHERE code = 'mall.aftersales.write';

DROP TABLE IF EXISTS wys_mall_stock_log;
DROP TABLE IF EXISTS wys_mall_return_policy;
DROP TABLE IF EXISTS wys_mall_return_log;
DROP TABLE IF EXISTS wys_mall_return_item;
DROP TABLE IF EXISTS wys_mall_return;
DROP TABLE IF EXISTS wys_mall_shipment;

-- ma-9 回退：锁定量列
ALTER TABLE wys_mall_sku DROP CONSTRAINT IF EXISTS chk_wys_mall_sku_locked;
ALTER TABLE wys_mall_sku DROP COLUMN IF EXISTS locked_qty;
