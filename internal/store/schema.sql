CREATE TABLE IF NOT EXISTS rj_users (
 id text PRIMARY KEY, appid text NOT NULL, openid text NOT NULL, unionid text,
 role text NOT NULL DEFAULT 'customer' CHECK(role IN ('customer','admin')),
 created_at timestamptz NOT NULL DEFAULT now(), last_login_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(appid,openid)
);
CREATE TABLE IF NOT EXISTS rj_sessions (
 token_hash text PRIMARY KEY, user_id text NOT NULL REFERENCES rj_users(id), expires_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS rj_sessions_expiry ON rj_sessions(expires_at);
CREATE TABLE IF NOT EXISTS rj_settings (id integer PRIMARY KEY CHECK(id=1), data jsonb NOT NULL);
CREATE TABLE IF NOT EXISTS rj_home_carousel (id integer PRIMARY KEY CHECK(id=1), data jsonb NOT NULL);
CREATE TABLE IF NOT EXISTS rj_content (
 id text PRIMARY KEY, kind text NOT NULL CHECK(kind IN ('case','fabric')), published boolean NOT NULL,
 sort_order integer NOT NULL DEFAULT 0, updated_at timestamptz NOT NULL, data jsonb NOT NULL
);
CREATE INDEX IF NOT EXISTS rj_content_listing ON rj_content(kind,published,sort_order,updated_at DESC);
CREATE INDEX IF NOT EXISTS rj_content_public_page ON rj_content(kind,sort_order,updated_at DESC,id) WHERE published;
CREATE INDEX IF NOT EXISTS rj_content_admin_page ON rj_content(kind,sort_order,updated_at DESC,id);
CREATE TABLE IF NOT EXISTS rj_media (
 id text PRIMARY KEY, owner_id text NOT NULL REFERENCES rj_users(id), purpose text NOT NULL,
 object_key text NOT NULL UNIQUE, created_at timestamptz NOT NULL, data jsonb NOT NULL
);
CREATE TABLE IF NOT EXISTS rj_orders (
 id text PRIMARY KEY, user_id text NOT NULL REFERENCES rj_users(id), request_key text NOT NULL,
 status text NOT NULL, version integer NOT NULL, created_at timestamptz NOT NULL, data jsonb NOT NULL,
 UNIQUE(user_id,request_key)
);
CREATE INDEX IF NOT EXISTS rj_orders_user ON rj_orders(user_id,created_at DESC);
CREATE INDEX IF NOT EXISTS rj_orders_status ON rj_orders(status,created_at DESC);
CREATE INDEX IF NOT EXISTS rj_orders_user_page ON rj_orders(user_id,created_at DESC,id DESC);
CREATE INDEX IF NOT EXISTS rj_orders_admin_page ON rj_orders(created_at DESC,id DESC);
CREATE INDEX IF NOT EXISTS rj_media_upload_usage ON rj_media(owner_id,purpose,created_at);
CREATE TABLE IF NOT EXISTS rj_case_reactions (
 case_id text NOT NULL REFERENCES rj_content(id), user_id text NOT NULL REFERENCES rj_users(id),
 liked boolean NOT NULL DEFAULT false, favorited boolean NOT NULL DEFAULT false,
 favorited_at timestamptz, PRIMARY KEY(case_id,user_id)
);
CREATE INDEX IF NOT EXISTS rj_case_likes ON rj_case_reactions(case_id) WHERE liked;
CREATE INDEX IF NOT EXISTS rj_case_favorites ON rj_case_reactions(user_id,favorited_at DESC,case_id) WHERE favorited;
CREATE TABLE IF NOT EXISTS rj_case_comments (
 id text PRIMARY KEY, case_id text NOT NULL REFERENCES rj_content(id), user_id text NOT NULL REFERENCES rj_users(id),
 request_key text NOT NULL, parent_id text REFERENCES rj_case_comments(id),
 author text NOT NULL, merchant boolean NOT NULL DEFAULT false, body text NOT NULL CHECK(char_length(body) BETWEEN 1 AND 500),
 created_at timestamptz NOT NULL, deleted_at timestamptz, UNIQUE(user_id,request_key)
);
CREATE INDEX IF NOT EXISTS rj_case_comment_page ON rj_case_comments(case_id,created_at DESC,id DESC) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS rj_case_comment_admin_page ON rj_case_comments(created_at DESC,id DESC) WHERE deleted_at IS NULL;
CREATE TABLE IF NOT EXISTS rj_blocked_users (
 user_id text PRIMARY KEY REFERENCES rj_users(id),
 user_tag text NOT NULL DEFAULT '',
 reason text NOT NULL DEFAULT '',
 blocked_at timestamptz NOT NULL DEFAULT now(),
 blocked_by text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS rj_blocked_users_time ON rj_blocked_users(blocked_at DESC);
CREATE TABLE IF NOT EXISTS rj_moderation_logs (
 id text PRIMARY KEY,
 user_id text NOT NULL REFERENCES rj_users(id),
 user_tag text NOT NULL DEFAULT '',
 openid text NOT NULL DEFAULT '',
 client_ip text NOT NULL DEFAULT '',
 scene text NOT NULL,
 reason text NOT NULL,
 excerpt text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS rj_moderation_logs_time ON rj_moderation_logs(created_at DESC,id DESC);
CREATE INDEX IF NOT EXISTS rj_moderation_logs_user ON rj_moderation_logs(user_id,created_at DESC);
