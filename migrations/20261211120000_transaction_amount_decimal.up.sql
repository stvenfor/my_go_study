-- 20261211120000_transaction_amount_decimal.up.sql
--
-- 把 transactions.amount 收敛到明确金额口径：DECIMAL(12,2) NOT NULL DEFAULT 0.00。
--
-- 背景：
--   * 20260923167500_align_gorm_only_schema.up.sql 建表时 amount 是**裸 numeric**（无精度无标度）；
--   * 20261106170000_transaction_amount_fen.up.sql 加了整数分列 amount_fen 作为存储口径，
--     本迁移不删除 amount_fen（读路径仍以它为准，双写保留，回滚安全）。
--
-- 本迁移做三件事：
--   1. 用 amount_fen 回写 amount（有 amount_fen 时以分为真相源，避免亚分残值）；
--   2. round 到两位小数并把 NULL 归零；
--   3. 改类型 numeric(12,2)、补 NOT NULL 与 DEFAULT 0.00。
--
-- 为什么先校验：numeric(12,2) 上限 9999999999.99，超范围的行直接 ALTER 会报
-- 「numeric field overflow」且不指出行号；这里先 RAISE 给出排查 SQL。
-- 金额正负由 type（income/expense）表达，amount 存绝对值（与 amount_fen >= 0 一致）。

DO $$
DECLARE
    n_null  bigint;
    n_range bigint;
BEGIN
    SELECT count(*) INTO n_null FROM transactions WHERE amount IS NULL;
    IF n_null > 0 THEN
        RAISE NOTICE 'transactions.amount 有 % 行 NULL，将归零为 0.00', n_null;
    END IF;

    SELECT count(*) INTO n_range
    FROM   transactions
    WHERE  amount IS NOT NULL
      AND  (amount > 9999999999.99 OR amount < -9999999999.99);
    IF n_range > 0 THEN
        RAISE EXCEPTION
            'transactions.amount 有 % 行超出 DECIMAL(12,2) 范围（±9999999999.99），请先人工核对：',
            n_range
            USING HINT = 'SELECT id, user_id, amount FROM transactions WHERE amount > 9999999999.99 OR amount < -9999999999.99 ORDER BY id DESC LIMIT 50;';
    END IF;
END $$;

-- 有 amount_fen（分）时以它为真相源回写元，保证两列数值一致。
UPDATE transactions
SET    amount = round(amount_fen / 100.0, 2)
WHERE  amount_fen IS NOT NULL;

-- 无 amount_fen 的历史行：NULL 归零，超两位小数按分四舍五入（与 amount_fen 回填口径一致）。
UPDATE transactions
SET    amount = COALESCE(round(amount, 2), 0.00)
WHERE  amount IS NULL
   OR  amount <> round(amount, 2);

ALTER TABLE transactions
    ALTER COLUMN amount TYPE numeric(12, 2) USING amount::numeric(12, 2);

ALTER TABLE transactions
    ALTER COLUMN amount SET DEFAULT 0.00;

ALTER TABLE transactions
    ALTER COLUMN amount SET NOT NULL;

COMMENT ON COLUMN transactions.amount IS
    '金额（元），DECIMAL(12,2)；正负由 type 表达，本列存绝对值。存储口径仍双写 amount_fen（分）。';
