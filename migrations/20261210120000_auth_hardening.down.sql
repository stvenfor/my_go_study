DROP INDEX IF EXISTS ix_auth_login_audits_email_created;
DROP INDEX IF EXISTS ix_auth_login_audits_user_created;
DROP TABLE IF EXISTS auth_login_audits;

DROP INDEX IF EXISTS ix_auth_email_tokens_user_purpose;
DROP TABLE IF EXISTS auth_email_tokens;

DROP INDEX IF EXISTS ix_auth_refresh_tokens_family;
DROP INDEX IF EXISTS ix_auth_refresh_tokens_user_device;
ALTER TABLE auth_refresh_tokens
    DROP COLUMN IF EXISTS replaced_by_hash,
    DROP COLUMN IF EXISTS revoked_at,
    DROP COLUMN IF EXISTS device_id,
    DROP COLUMN IF EXISTS family_id;

DROP INDEX IF EXISTS ux_users_email_lower_open;
ALTER TABLE users DROP COLUMN IF EXISTS token_version;
