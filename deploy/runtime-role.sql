\getenv api_password APP_DB_PASSWORD
\getenv bootstrap_password PGPASSWORD
SELECT length(:'api_password') >= 16 AND :'api_password' <> :'bootstrap_password' AS valid_password \gset
\if :valid_password
\else
DO $$ BEGIN RAISE EXCEPTION 'APP_DB_PASSWORD must be distinct and at least 16 characters'; END $$;
\endif
SELECT format('CREATE ROLE %I LOGIN', 'runjie_api')
WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'runjie_api')
\gexec
ALTER ROLE runjie_api WITH LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOREPLICATION NOBYPASSRLS PASSWORD :'api_password';
ALTER ROLE runjie_api IN DATABASE runjie SET statement_timeout = '4s';
ALTER ROLE runjie_api IN DATABASE runjie SET lock_timeout = '2s';

GRANT CONNECT ON DATABASE runjie TO runjie_api;
REVOKE CREATE ON SCHEMA public FROM PUBLIC;
GRANT USAGE ON SCHEMA public TO runjie_api;
GRANT SELECT ON rj_users TO runjie_api;
GRANT INSERT (id, appid, openid, unionid), UPDATE (unionid, last_login_at) ON rj_users TO runjie_api;
GRANT SELECT, INSERT, DELETE ON rj_sessions TO runjie_api;
GRANT SELECT, INSERT, UPDATE ON rj_settings, rj_home_carousel, rj_content, rj_orders TO runjie_api;
GRANT SELECT, INSERT ON rj_media TO runjie_api;
GRANT SELECT, INSERT, UPDATE ON rj_case_reactions, rj_case_comments TO runjie_api;
GRANT SELECT, INSERT, UPDATE, DELETE ON rj_blocked_users TO runjie_api;
GRANT SELECT, INSERT ON rj_moderation_logs TO runjie_api;
