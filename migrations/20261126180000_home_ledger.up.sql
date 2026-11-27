-- 首页「公司数据 → 查看更多 → 数据台账」：收支记录。
--
-- 数据由 home.EnsurePackingDemo（非 prod）写入，接口 GET /api/v1/home/ledger 只读；
-- 查询按会话 user_id 过滤。

CREATE TABLE IF NOT EXISTS wys_home_ledger (
  id         bigserial PRIMARY KEY,
  user_id    text NOT NULL,
  store_id   integer NOT NULL,
  entry_date date NOT NULL,
  kind       text NOT NULL CHECK (kind IN ('income', 'expense')),
  category   text NOT NULL,
  amount_fen bigint NOT NULL,
  note       text,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_wys_home_ledger_user_date
  ON wys_home_ledger (user_id, entry_date DESC, id DESC);

COMMENT ON TABLE wys_home_ledger IS '数据台账（收支记录）：kind 收入/支出，amount_fen 以分为单位';
