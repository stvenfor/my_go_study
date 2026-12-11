-- 回滚：numeric(12,2) → 裸 numeric，去掉 DEFAULT。
-- NOT NULL 保留（20260923167500 建表即 NOT NULL）。
ALTER TABLE transactions ALTER COLUMN amount DROP DEFAULT;

ALTER TABLE transactions
    ALTER COLUMN amount TYPE numeric USING amount::numeric;

COMMENT ON COLUMN transactions.amount IS NULL;
