-- 回滚 20261127120000_index_optimization：恢复被删除的冗余索引，移除新增索引。

CREATE INDEX IF NOT EXISTS idx_wys_push_devices_alias
  ON wys_push_devices (alias);

CREATE INDEX IF NOT EXISTS idx_wys_push_devices_registration_id
  ON wys_push_devices (registration_id);

CREATE INDEX IF NOT EXISTS idx_wys_push_devices_user_id
  ON wys_push_devices (user_id);

CREATE INDEX IF NOT EXISTS idx_wys_im_free_group_owner_user_id
  ON wys_im_free_group (owner_user_id);

DROP INDEX IF EXISTS ix_users_current_store;
DROP INDEX IF EXISTS ix_wys_comments_reply;
DROP INDEX IF EXISTS ix_wys_post_comments_user_time;
DROP INDEX IF EXISTS ix_wys_mall_refund_user_time;
DROP INDEX IF EXISTS ix_wys_payment_records_user_time;
DROP INDEX IF EXISTS ix_user_role_granted_by;
DROP INDEX IF EXISTS ix_user_role_store;
DROP INDEX IF EXISTS ix_user_role_role;
DROP INDEX IF EXISTS ix_wys_store_member_store;
DROP INDEX IF EXISTS ix_wys_user_store_stats_store;
