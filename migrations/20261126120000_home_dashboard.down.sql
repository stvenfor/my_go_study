-- 回滚：仅在 wys_articles 是本迁移建的 text 形状时删表；
-- 若为 20261120120000 的 smallint 旧形状（文章域数据），保留表，避免误伤。
DO $$
BEGIN
  IF (
    SELECT data_type FROM information_schema.columns
    WHERE table_schema = 'public' AND table_name = 'wys_articles' AND column_name = 'status'
  ) = 'text' THEN
    DROP TABLE IF EXISTS wys_articles;
  END IF;
END
$$;

DROP TABLE IF EXISTS wys_home_metrics;
