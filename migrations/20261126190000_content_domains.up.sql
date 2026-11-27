-- 内容域后端化：音乐 / 我的服务 / 生活服务 / 车友会 / 跟读 Feed / 行政区。
--
-- 只读内容表统一用 text 主键（稳定 slug），种子用 ON CONFLICT DO NOTHING 幂等；
-- 提交类表（合作申请 / 意见反馈）用 bigserial。数据由各域 EnsureSeed 在非 prod 写入。

-- ---------------------------------------------------------------- 音乐
CREATE TABLE IF NOT EXISTS wys_music_tracks (
  track_id         text PRIMARY KEY,
  title            text NOT NULL,
  artist           text NOT NULL DEFAULT '',
  album            text NOT NULL DEFAULT '',
  cover_url        text NOT NULL DEFAULT '',
  audio_url        text NOT NULL DEFAULT '',
  duration_seconds integer NOT NULL DEFAULT 0,
  sort             integer NOT NULL DEFAULT 0
);

COMMENT ON TABLE wys_music_tracks IS '音乐列表 / 正在播放曲目';

-- ---------------------------------------------------------------- 我的-短信模板
CREATE TABLE IF NOT EXISTS wys_sms_templates (
  template_id text PRIMARY KEY,
  title       text NOT NULL,
  body        text NOT NULL,
  sort        integer NOT NULL DEFAULT 0
);

COMMENT ON TABLE wys_sms_templates IS '我的-短信模板';

-- ---------------------------------------------------------------- 我的-提醒事项
CREATE TABLE IF NOT EXISTS wys_reminder_items (
  reminder_id text PRIMARY KEY,
  title       text NOT NULL,
  subtitle    text NOT NULL DEFAULT '',
  day_offset  integer NOT NULL DEFAULT 0,
  remind_time text NOT NULL DEFAULT '09:00',
  sort        integer NOT NULL DEFAULT 0
);

COMMENT ON TABLE wys_reminder_items IS '我的-提醒事项（day_offset 0=今日 1=明日，避免种子日期过期）';

-- ---------------------------------------------------------------- 我的-选买问答
CREATE TABLE IF NOT EXISTS wys_buy_qa_items (
  qa_id        text PRIMARY KEY,
  question     text NOT NULL,
  answer       text NOT NULL DEFAULT '',
  status       text NOT NULL DEFAULT 'answered',
  status_label text NOT NULL DEFAULT '',
  sort         integer NOT NULL DEFAULT 0
);

COMMENT ON TABLE wys_buy_qa_items IS '我的-选买问答';

-- ---------------------------------------------------------------- 我的-商家海报
CREATE TABLE IF NOT EXISTS wys_business_posters (
  poster_id text PRIMARY KEY,
  title     text NOT NULL,
  subtitle  text NOT NULL DEFAULT '',
  image_url text NOT NULL DEFAULT '',
  sort      integer NOT NULL DEFAULT 0
);

COMMENT ON TABLE wys_business_posters IS '我的-商家海报';

-- ---------------------------------------------------------------- 我的-店铺收款码
CREATE TABLE IF NOT EXISTS wys_store_payment_codes (
  code_id       text PRIMARY KEY,
  store_id      integer NOT NULL DEFAULT 0,
  store_name    text NOT NULL,
  account_name  text NOT NULL DEFAULT '',
  qr_image_url  text NOT NULL DEFAULT '',
  qr_text       text NOT NULL DEFAULT '',
  channels      text NOT NULL DEFAULT '',
  tip           text NOT NULL DEFAULT '',
  sort          integer NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_wys_store_payment_codes_store
  ON wys_store_payment_codes (store_id, sort);

COMMENT ON TABLE wys_store_payment_codes IS '我的-店铺收款码（channels 逗号分隔）';

-- ---------------------------------------------------------------- 我的-邀请好友
CREATE TABLE IF NOT EXISTS wys_invite_programs (
  program_id  text PRIMARY KEY,
  invite_code text NOT NULL,
  title       text NOT NULL,
  reward_desc text NOT NULL DEFAULT '',
  share_url   text NOT NULL DEFAULT '',
  sort        integer NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS wys_invite_channels (
  channel_id  text PRIMARY KEY,
  program_id  text NOT NULL,
  channel_key text NOT NULL,
  label       text NOT NULL,
  sort        integer NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_wys_invite_channels_program
  ON wys_invite_channels (program_id, sort);

COMMENT ON TABLE wys_invite_programs IS '我的-邀请好友活动';
COMMENT ON TABLE wys_invite_channels IS '我的-邀请好友分享渠道';

-- ---------------------------------------------------------------- 我的-商务合作 / 意见反馈
CREATE TABLE IF NOT EXISTS wys_cooperation_applications (
  application_id bigserial PRIMARY KEY,
  user_id        text NOT NULL,
  company        text NOT NULL,
  contact        text NOT NULL,
  note           text NOT NULL DEFAULT '',
  status         text NOT NULL DEFAULT 'pending',
  created_at     timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_wys_cooperation_applications_user
  ON wys_cooperation_applications (user_id, created_at DESC);

COMMENT ON TABLE wys_cooperation_applications IS '我的-商务合作申请';

CREATE TABLE IF NOT EXISTS wys_feedback_entries (
  feedback_id bigserial PRIMARY KEY,
  user_id     text NOT NULL,
  content     text NOT NULL,
  status      text NOT NULL DEFAULT 'pending',
  created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_wys_feedback_entries_user
  ON wys_feedback_entries (user_id, created_at DESC);

COMMENT ON TABLE wys_feedback_entries IS '我的-意见反馈';

-- ---------------------------------------------------------------- 生活服务
CREATE TABLE IF NOT EXISTS wys_life_shortcuts (
  shortcut_id text PRIMARY KEY,
  label       text NOT NULL,
  icon        text NOT NULL DEFAULT '',
  tint        text NOT NULL DEFAULT '',
  sort        integer NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS wys_life_daily_items (
  daily_id   text PRIMARY KEY,
  title      text NOT NULL,
  tag        text NOT NULL DEFAULT '',
  avatar_url text NOT NULL DEFAULT '',
  sort       integer NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS wys_life_courses (
  course_id text PRIMARY KEY,
  title     text NOT NULL,
  author    text NOT NULL DEFAULT '',
  cover_url text NOT NULL DEFAULT '',
  is_live   boolean NOT NULL DEFAULT false,
  is_member boolean NOT NULL DEFAULT false,
  sort      integer NOT NULL DEFAULT 0
);

COMMENT ON TABLE wys_life_shortcuts IS '生活服务-快捷入口';
COMMENT ON TABLE wys_life_daily_items IS '生活服务-每日推荐';
COMMENT ON TABLE wys_life_courses IS '生活服务-热门课程';

-- ---------------------------------------------------------------- 车友会
CREATE TABLE IF NOT EXISTS wys_clubs (
  club_id      text PRIMARY KEY,
  name         text NOT NULL,
  avatar_text  text NOT NULL DEFAULT '',
  avatar_url   text NOT NULL DEFAULT '',
  intro        text NOT NULL DEFAULT '',
  post_count   integer NOT NULL DEFAULT 0,
  member_count integer NOT NULL DEFAULT 0,
  sort         integer NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS wys_club_filters (
  filter_id text PRIMARY KEY,
  club_id   text NOT NULL,
  label     text NOT NULL,
  sort      integer NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_wys_club_filters_club
  ON wys_club_filters (club_id, sort);

CREATE TABLE IF NOT EXISTS wys_club_posts (
  post_id        text PRIMARY KEY,
  club_id        text NOT NULL,
  author         text NOT NULL,
  avatar_url     text NOT NULL DEFAULT '',
  published_on   text NOT NULL DEFAULT '',
  content        text NOT NULL DEFAULT '',
  attachment_name text NOT NULL DEFAULT '',
  attachment_url  text NOT NULL DEFAULT '',
  category       text NOT NULL DEFAULT '',
  like_count     integer NOT NULL DEFAULT 0,
  comment_count  integer NOT NULL DEFAULT 0,
  sort           integer NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_wys_club_posts_club
  ON wys_club_posts (club_id, sort);

CREATE TABLE IF NOT EXISTS wys_club_memberships (
  club_id    text NOT NULL,
  user_id    text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (club_id, user_id)
);

COMMENT ON TABLE wys_clubs IS '车友会信息';
COMMENT ON TABLE wys_club_filters IS '车友会帖子分类';
COMMENT ON TABLE wys_club_posts IS '车友会帖子';
COMMENT ON TABLE wys_club_memberships IS '车友会成员关系';

-- ---------------------------------------------------------------- 跟读 Feed
CREATE TABLE IF NOT EXISTS wys_transliter_banners (
  banner_id text PRIMARY KEY,
  title     text NOT NULL DEFAULT '',
  image_key text NOT NULL DEFAULT '',
  image_url text NOT NULL DEFAULT '',
  tag       text NOT NULL DEFAULT 'AD',
  sort      integer NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS wys_transliter_categories (
  category_id text PRIMARY KEY,
  label       text NOT NULL,
  accent      text NOT NULL DEFAULT '',
  sort        integer NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS wys_transliter_features (
  feature_id text PRIMARY KEY,
  label      text NOT NULL,
  icon_key   text NOT NULL DEFAULT '',
  action     text NOT NULL DEFAULT '',
  sort       integer NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS wys_transliter_recent (
  item_id   text PRIMARY KEY,
  title     text NOT NULL,
  duration  text NOT NULL DEFAULT '',
  cover_key text NOT NULL DEFAULT '',
  cover_url text NOT NULL DEFAULT '',
  sort      integer NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS wys_transliter_experts (
  expert_id text PRIMARY KEY,
  title     text NOT NULL,
  user_name text NOT NULL DEFAULT '',
  subtitle  text NOT NULL DEFAULT '',
  duration  text NOT NULL DEFAULT '',
  cover_key text NOT NULL DEFAULT '',
  cover_url text NOT NULL DEFAULT '',
  sort      integer NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS wys_transliter_editor_picks (
  item_id   text PRIMARY KEY,
  title     text NOT NULL,
  subtitle  text NOT NULL DEFAULT '',
  cover_key text NOT NULL DEFAULT '',
  cover_url text NOT NULL DEFAULT '',
  sort      integer NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS wys_transliter_albums (
  album_id  text PRIMARY KEY,
  title     text NOT NULL,
  episodes  text NOT NULL DEFAULT '',
  cover_key text NOT NULL DEFAULT '',
  cover_url text NOT NULL DEFAULT '',
  sort      integer NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS wys_transliter_guesses (
  item_id   text PRIMARY KEY,
  title     text NOT NULL,
  meta      text NOT NULL DEFAULT '',
  cover_key text NOT NULL DEFAULT '',
  cover_url text NOT NULL DEFAULT '',
  sort      integer NOT NULL DEFAULT 0
);

COMMENT ON TABLE wys_transliter_banners IS '跟读 Feed-顶部轮播';
COMMENT ON TABLE wys_transliter_categories IS '跟读 Feed-分类 tab';
COMMENT ON TABLE wys_transliter_features IS '跟读 Feed-功能区';
COMMENT ON TABLE wys_transliter_recent IS '跟读 Feed-最近在学';
COMMENT ON TABLE wys_transliter_experts IS '跟读 Feed-新手赛场（达人）';
COMMENT ON TABLE wys_transliter_editor_picks IS '跟读 Feed-小编精选';
COMMENT ON TABLE wys_transliter_albums IS '跟读 Feed-专属为你（专辑）';
COMMENT ON TABLE wys_transliter_guesses IS '跟读 Feed-猜你喜欢';

-- ---------------------------------------------------------------- 行政区（省市区）
CREATE TABLE IF NOT EXISTS wys_regions (
  region_code text PRIMARY KEY,
  name        text NOT NULL,
  parent_code text NOT NULL DEFAULT '',
  level       integer NOT NULL DEFAULT 1,
  sort        integer NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_wys_regions_parent
  ON wys_regions (parent_code, sort);

COMMENT ON TABLE wys_regions IS '行政区划：level 1=省 2=市 3=区县，parent_code 为空表示省级';
