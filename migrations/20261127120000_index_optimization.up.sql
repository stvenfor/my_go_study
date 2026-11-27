-- 索引治理：补齐外键/用户维度查询缺失索引，清理同构冗余索引。
--
-- 来源：对 pg_constraint（外键无支撑索引）、pg_index（同构索引）、
-- pg_stat_user_tables（索引使用率）的审计结果。
-- 当前数据量小（整库 15 MB）无感知，但按 store_id / user_id 过滤的查询
-- 在数据增长后会退化为全表扫描；重复索引则在写入侧持续产生额外开销。
--
-- 注：golang-migrate 在事务内执行，故未使用 CREATE INDEX CONCURRENTLY。
-- 生产环境若表已上量，请手工 CONCURRENTLY 建索引后再 make migrate-force 对齐版本。

-- 门店维度（主键为 (user_id, store_id)，store_id 无法走索引）
CREATE INDEX IF NOT EXISTS ix_wys_user_store_stats_store
  ON wys_user_store_stats (store_id);

CREATE INDEX IF NOT EXISTS ix_wys_store_member_store
  ON wys_store_member (store_id);

-- 权限反查（role_code / store_id / granted_by 三个外键均无支撑索引）
CREATE INDEX IF NOT EXISTS ix_user_role_role
  ON user_role (role_code);

CREATE INDEX IF NOT EXISTS ix_user_role_store
  ON user_role (store_id) WHERE store_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS ix_user_role_granted_by
  ON user_role (granted_by) WHERE granted_by IS NOT NULL;

-- 用户维度列表查询（我的支付记录 / 我的退款 / 我的评论）
CREATE INDEX IF NOT EXISTS ix_wys_payment_records_user_time
  ON wys_payment_records (user_id, created_at DESC);

CREATE INDEX IF NOT EXISTS ix_wys_mall_refund_user_time
  ON wys_mall_refund (user_id, created_at DESC);

CREATE INDEX IF NOT EXISTS ix_wys_post_comments_user_time
  ON wys_post_comments (user_id, created_at DESC);

-- 评论回复外键（fk_comment_reply_same_subject 校验与级联需要）
CREATE INDEX IF NOT EXISTS ix_wys_comments_reply
  ON wys_comments (subject_id, reply_to_id) WHERE reply_to_id IS NOT NULL;

-- 门店在职人员（可选，优先级最低）
CREATE INDEX IF NOT EXISTS ix_users_current_store
  ON users (current_store_id) WHERE current_store_id IS NOT NULL;

-- 清理同构冗余索引（保留 partial 版本 / 唯一约束前导列已覆盖的）
DROP INDEX IF EXISTS idx_wys_push_devices_alias;
DROP INDEX IF EXISTS idx_wys_push_devices_registration_id;
DROP INDEX IF EXISTS idx_wys_push_devices_user_id;
DROP INDEX IF EXISTS idx_wys_im_free_group_owner_user_id;
