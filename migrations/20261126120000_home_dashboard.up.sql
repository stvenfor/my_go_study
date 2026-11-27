-- 首页看板真实数据：资讯表 + 公司数据指标表。
--
-- 为什么不直接 CREATE TABLE wys_articles：迁移 20261120120000 已声明过同名表
-- （uuid id / smallint status / body NOT NULL，设计阶段口径）。空库按顺序执行时先建出旧形状，
-- 这里用 DO 块判存：不存在则按首页口径建；已存在则补 summary / published_at 并放开 body 非空，
-- 让首页资讯与旧文章域都可读，不重写历史迁移。
DO $$
BEGIN
  IF to_regclass('public.wys_articles') IS NULL THEN
    CREATE TABLE wys_articles (
      id           bigserial PRIMARY KEY,
      author_id    varchar(64),
      title        text NOT NULL,
      summary      text,
      body         text,
      status       text NOT NULL DEFAULT 'published',
      published_at timestamptz,
      created_at   timestamptz NOT NULL DEFAULT now(),
      updated_at   timestamptz NOT NULL DEFAULT now(),
      deleted_at   timestamptz
    );
  ELSE
    ALTER TABLE wys_articles ADD COLUMN IF NOT EXISTS summary text;
    ALTER TABLE wys_articles ADD COLUMN IF NOT EXISTS published_at timestamptz;
    ALTER TABLE wys_articles ALTER COLUMN body DROP NOT NULL;
    -- 仅旧 uuid 形状需要补默认（新形状是 bigserial，已有 nextval 默认）。
    IF (
      SELECT data_type FROM information_schema.columns
      WHERE table_schema = 'public' AND table_name = 'wys_articles' AND column_name = 'id'
    ) = 'uuid' THEN
      ALTER TABLE wys_articles ALTER COLUMN id SET DEFAULT gen_random_uuid();
    END IF;
  END IF;
END
$$;

CREATE INDEX IF NOT EXISTS idx_wys_articles_status_published
  ON wys_articles (status, published_at DESC);

COMMENT ON TABLE wys_articles IS '资讯文章。首页取 status=published 且未软删的最近 3 条';

-- 门店分公司数据指标：按 user_id + store_id + period（today/yesterday/month）一行。
CREATE TABLE IF NOT EXISTS wys_home_metrics (
  user_id     varchar(64) NOT NULL,
  store_id    integer NOT NULL,
  period      text NOT NULL CHECK (period IN ('today', 'yesterday', 'month')),
  customers   integer NOT NULL DEFAULT 0,
  new_orders  integer NOT NULL DEFAULT 0,
  deal_amount numeric(14, 2) NOT NULL DEFAULT 0,
  test_drives integer NOT NULL DEFAULT 0,
  updated_at  timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, store_id, period)
);

COMMENT ON TABLE wys_home_metrics IS '首页公司数据指标：今日/昨日/本月 四指标快照';
