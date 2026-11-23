-- 统一评论（帖子 / 视频 / 文章）追加式迁移。仅设计阶段文件，不对共享库执行。
-- 遵循 docs/superpowers/specs/2026-11-19-unified-comments-design.md。

CREATE TABLE IF NOT EXISTS wys_articles (
  id          uuid PRIMARY KEY,
  author_id   varchar(64) NOT NULL,
  title       text NOT NULL CHECK (char_length(btrim(title)) BETWEEN 1 AND 200),
  body        text NOT NULL CHECK (char_length(btrim(body)) BETWEEN 1 AND 20000),
  status      smallint NOT NULL DEFAULT 0 CHECK (status IN (0,1,2)),
  source      varchar(32) NOT NULL DEFAULT 'user',
  deleted_at  timestamptz,
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_wys_articles_author ON wys_articles (author_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_wys_articles_status ON wys_articles (status) WHERE deleted_at IS NULL;

CREATE TABLE IF NOT EXISTS wys_comment_subjects (
  id              uuid PRIMARY KEY,
  target_type     varchar(16) NOT NULL CHECK (target_type IN ('post','video','article')),
  target_id       uuid NOT NULL,
  author_id       varchar(64),
  comment_count   bigint NOT NULL DEFAULT 0 CHECK (comment_count >= 0),
  root_count      bigint NOT NULL DEFAULT 0 CHECK (root_count >= 0),
  last_comment_at timestamptz,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT uq_comment_subject_target UNIQUE (target_type, target_id)
);

CREATE TABLE IF NOT EXISTS wys_comments (
  id                       uuid PRIMARY KEY,
  subject_id               uuid NOT NULL REFERENCES wys_comment_subjects (id) ON DELETE RESTRICT,
  root_id                  uuid,
  reply_to_id              uuid,
  author_id                varchar(64) NOT NULL,
  content                  text NOT NULL CHECK (char_length(btrim(content)) BETWEEN 1 AND 2000),
  legacy_reply_to_nickname varchar(100),
  payload_hash             char(64) NOT NULL,
  client_msg_id            varchar(64),
  is_author_reply          boolean NOT NULL DEFAULT false,
  is_pinned                boolean NOT NULL DEFAULT false,
  status                   smallint NOT NULL DEFAULT 0 CHECK (status IN (0,1,2)),
  like_count               bigint NOT NULL DEFAULT 0 CHECK (like_count >= 0),
  reply_count              bigint NOT NULL DEFAULT 0 CHECK (reply_count >= 0),
  score                    bigint NOT NULL DEFAULT 0,
  deleted_at               timestamptz,
  created_at               timestamptz NOT NULL DEFAULT now(),
  updated_at               timestamptz NOT NULL DEFAULT now(),
  -- 仅根可置顶且必须可见（部分唯一索引本身不保证这点）
  CONSTRAINT ck_comment_pin_root_visible CHECK (NOT is_pinned OR (root_id IS NULL AND status = 0)),
  -- 扁平两层：根无引用；非根必须同时有 root_id/reply_to_id 且 reply_count=0（无 NULL 绕过）
  CONSTRAINT ck_comment_shape CHECK (
    (root_id IS NULL AND reply_to_id IS NULL)
    OR
    (root_id IS NOT NULL AND reply_to_id IS NOT NULL AND reply_count = 0)
  ),
  -- score 仅根有效：根恒等式 2*like+reply（含墓碑根）；非根 score 恒 0（reply_count=0 已由 shape 保证，这里双保险）。
  -- 点赞回复（非根 like_count>0）因此合法，不再触发 score 恒等式。
  CONSTRAINT ck_comment_score CHECK (
    (root_id IS NULL AND score = 2 * like_count + reply_count)
    OR
    (root_id IS NOT NULL AND score = 0 AND reply_count = 0)
  ),
  CONSTRAINT ck_comment_no_self_root CHECK (root_id IS DISTINCT FROM id),
  CONSTRAINT ck_comment_no_self_reply CHECK (reply_to_id IS DISTINCT FROM id),
  CONSTRAINT uq_comment_store_id_subject UNIQUE (id, subject_id)
);
CREATE INDEX IF NOT EXISTS idx_comments_roots_latest ON wys_comments (subject_id, created_at DESC, id DESC) WHERE root_id IS NULL;
CREATE INDEX IF NOT EXISTS idx_comments_roots_score ON wys_comments (subject_id, score DESC, created_at DESC, id DESC) WHERE root_id IS NULL;
CREATE INDEX IF NOT EXISTS idx_comments_descendants ON wys_comments (subject_id, root_id, created_at ASC, id ASC);
CREATE INDEX IF NOT EXISTS idx_comments_author ON wys_comments (author_id, created_at DESC);
CREATE UNIQUE INDEX IF NOT EXISTS uq_comments_pinned ON wys_comments (subject_id) WHERE is_pinned AND status = 0 AND root_id IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS uq_comments_msg ON wys_comments (subject_id, author_id, client_msg_id) WHERE client_msg_id IS NOT NULL;
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_comment_root_same_subject') THEN
    ALTER TABLE wys_comments ADD CONSTRAINT fk_comment_root_same_subject
      FOREIGN KEY (subject_id, root_id) REFERENCES wys_comments (subject_id, id) ON DELETE RESTRICT;
  END IF;
  IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'fk_comment_reply_same_subject') THEN
    ALTER TABLE wys_comments ADD CONSTRAINT fk_comment_reply_same_subject
      FOREIGN KEY (subject_id, reply_to_id) REFERENCES wys_comments (subject_id, id) ON DELETE RESTRICT;
  END IF;
END $$;

CREATE TABLE IF NOT EXISTS wys_comment_likes (
  comment_id uuid NOT NULL REFERENCES wys_comments (id) ON DELETE RESTRICT,
  user_id    varchar(64) NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (comment_id, user_id)
);

CREATE TABLE IF NOT EXISTS wys_comment_moderation_log (
  id         bigserial PRIMARY KEY,
  comment_id uuid NOT NULL REFERENCES wys_comments (id) ON DELETE RESTRICT,
  actor_id   varchar(64) NOT NULL,
  action     varchar(24) NOT NULL CHECK (action IN ('hide','unhide','pin','unpin','delete','mod_delete')),
  reason     varchar(255),
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_comment_moderation_comment ON wys_comment_moderation_log (comment_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_comment_moderation_actor ON wys_comment_moderation_log (actor_id, created_at DESC);

-- 切换阶段 marker：down 守卫读取该表，C/D/E 阶段禁止破坏性拆表。
CREATE TABLE IF NOT EXISTS comment_migration_state (
  stage   varchar(8) PRIMARY KEY,
  note    text,
  updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO comment_migration_state (stage, note) VALUES ('A', 'expand: canonical tables created, legacy is authority')
  ON CONFLICT (stage) DO NOTHING;

-- 旧内容空白 / 超长的隔离区：原样保留正文与全部 legacy 字段（raw jsonb 含
-- reply_to_nickname / created_at / deleted_at 原值），绝不静默截断、绝不因个别行让整批
-- 回填失败。original_id 即主键：回填重跑按行 upsert，异常区永不重复、也绝不覆盖既有裁定行。
CREATE TABLE IF NOT EXISTS wys_comment_backfill_exceptions (
  original_id uuid PRIMARY KEY,
  post_id     uuid,
  user_id     varchar(64),
  content     text NOT NULL,
  reason      varchar(255) NOT NULL,
  raw         jsonb NOT NULL,
  created_at  timestamptz NOT NULL DEFAULT now()
);
