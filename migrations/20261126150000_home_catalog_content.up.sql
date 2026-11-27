-- 首页本地静态内容后端化：全部服务 / 收藏 / 搜索页 / 热榜 / 学习报告 / 投资策略。
--
-- 数据由 home.EnsurePackingDemo（非 prod）写入，接口只读；收藏按会话 user_id 读写。

-- 全部服务宫格：section 直接存中文分组标题（线索服务 / 营销服务 / … / recommend）。
CREATE TABLE IF NOT EXISTS wys_home_catalog_items (
  service_id text PRIMARY KEY,
  section    text NOT NULL,
  label      text NOT NULL,
  icon       text NOT NULL DEFAULT '',
  badge      text NOT NULL DEFAULT '',
  sort       integer NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_wys_home_catalog_section_sort
  ON wys_home_catalog_items (section, sort);

COMMENT ON TABLE wys_home_catalog_items IS '全部服务宫格：section 为分组标题；recommend 为服务推荐池';

-- 常用服务收藏：按会话用户维度存 service_id。
CREATE TABLE IF NOT EXISTS wys_home_favorites (
  user_id    text NOT NULL,
  service_id text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, service_id)
);

COMMENT ON TABLE wys_home_favorites IS '全部服务收藏（常用服务）';

-- 搜索页文案：history / discovery / filter_tag / age_filter。
CREATE TABLE IF NOT EXISTS wys_home_search_terms (
  id   bigserial PRIMARY KEY,
  kind text NOT NULL,
  text text NOT NULL,
  sort integer NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_wys_home_search_terms_kind_sort
  ON wys_home_search_terms (kind, sort);

COMMENT ON TABLE wys_home_search_terms IS '搜索页：历史 / 发现 / 快捷筛选 / 热榜年龄段';

-- 榜单行：搜索页 tab（category=default）+ 热榜详情（tab=hot，category 为侧栏分类）。
CREATE TABLE IF NOT EXISTS wys_home_rank_items (
  id       bigserial PRIMARY KEY,
  tab      text NOT NULL,
  category text NOT NULL DEFAULT 'default',
  title    text NOT NULL,
  subtitle text NOT NULL DEFAULT '',
  meta     text NOT NULL DEFAULT '',
  badge    text NOT NULL DEFAULT '',
  sort     integer NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_wys_home_rank_items_tab_category_sort
  ON wys_home_rank_items (tab, category, sort);

COMMENT ON TABLE wys_home_rank_items IS '榜单行：搜索页热榜 tab 与热榜详情分类';

-- 学习报告：kind=highlight（今日高光）/ kind=record（今日学习记录）。
CREATE TABLE IF NOT EXISTS wys_home_reports (
  id          bigserial PRIMARY KEY,
  kind        text NOT NULL,
  title       text NOT NULL,
  value       text NOT NULL DEFAULT '',
  description text NOT NULL DEFAULT '',
  sort        integer NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_wys_home_reports_kind_sort
  ON wys_home_reports (kind, sort);

COMMENT ON TABLE wys_home_reports IS '学习报告：高光 highlight / 记录 record';

-- 投资策略大类资产九宫格；period 用于推导周期 tab（去重 + sort）。
CREATE TABLE IF NOT EXISTS wys_home_strategy_assets (
  id     bigserial PRIMARY KEY,
  name   text NOT NULL,
  code   text NOT NULL DEFAULT '',
  weight text NOT NULL DEFAULT '',
  period text NOT NULL DEFAULT '',
  sort   integer NOT NULL DEFAULT 0
);

COMMENT ON TABLE wys_home_strategy_assets IS '投资策略大类资产（name 展示名，weight 区间收益文案）';

-- 投资策略子 tab（推荐 / 逆向 / 趋势）。
CREATE TABLE IF NOT EXISTS wys_home_strategy_tabs (
  tab  text PRIMARY KEY,
  sort integer NOT NULL DEFAULT 0
);

COMMENT ON TABLE wys_home_strategy_tabs IS '投资策略子 tab';
