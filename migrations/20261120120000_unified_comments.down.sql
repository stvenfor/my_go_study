-- 统一评论追加式迁移的 down。切换后（marker C/D/E）禁止破坏性拆表：
-- 只回退到仍使用 canonical store 的兼容版本，或 fence 写后做前向修复。
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM comment_migration_state WHERE stage IN ('C','D','E')) THEN
    RAISE EXCEPTION 'refuse destructive down after shadow/cutover; use canonical-compatible rollback';
  END IF;
END $$;

DROP TABLE IF EXISTS wys_comment_moderation_log;
DROP TABLE IF EXISTS wys_comment_likes;
DROP TABLE IF EXISTS wys_comments;
DROP TABLE IF EXISTS wys_comment_subjects;
DROP TABLE IF EXISTS wys_articles;
DROP TABLE IF EXISTS wys_comment_backfill_exceptions;
DROP TABLE IF EXISTS comment_migration_state;
