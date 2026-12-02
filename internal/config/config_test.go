package config

import (
	"net/url"
	"strings"
	"testing"
)

func clearEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{"APP_ENV", "LISTEN_ADDR", "PUBLIC_BASE_URL", "DATABASE_URL", "PGHOST", "PGPORT", "PGDATABASE", "PGUSER", "PGPASSWORD", "PGSSLMODE", "WECHAT_APP_ID", "WECHAT_APP_SECRET", "ADMIN_PASSWORD", "ALLOW_DEV_LOGIN", "DEV_LOGIN_KEY", "STORAGE_DRIVER", "MEDIA_SIGNING_KEY", "OSS_REGION", "OSS_BUCKET", "OSS_ENDPOINT", "OSS_ACCESS_KEY_ID", "OSS_ACCESS_KEY_SECRET", "TRUSTED_PROXY_CIDRS", "NOTIFY_WEBHOOK_URL", "NOTIFY_WEBHOOK_SECRET"} {
		t.Setenv(key, "")
	}
}
func TestProductionCannotUseDevelopmentLogin(t *testing.T) {
	clearEnv(t)
	t.Setenv("APP_ENV", "production")
	t.Setenv("ALLOW_DEV_LOGIN", "true")
	t.Setenv("DEV_LOGIN_KEY", "x")
	if _, e := Load(); e == nil {
		t.Fatal("production accepted development login")
	}
}
func TestProductionRequiresRealDependencies(t *testing.T) {
	clearEnv(t)
	t.Setenv("APP_ENV", "production")
	if _, e := Load(); e == nil {
		t.Fatal("missing dependencies accepted")
	}
	for k, v := range map[string]string{"DATABASE_URL": "postgres://db/runjie", "WECHAT_APP_ID": "wx-test", "WECHAT_APP_SECRET": "secret", "MEDIA_SIGNING_KEY": strings.Repeat("x", 32), "STORAGE_DRIVER": "oss", "PUBLIC_BASE_URL": "https://api.example.com:18443", "OSS_REGION": "cn-hangzhou", "OSS_BUCKET": "private", "OSS_ACCESS_KEY_ID": "id", "OSS_ACCESS_KEY_SECRET": "secret"} {
		t.Setenv(k, v)
	}
	if _, e := Load(); e == nil {
		t.Fatal("missing production admin password accepted")
	}
	for _, password := range []string{"R3d!abc", " R3d!abc ", "一二三四五六七"} {
		t.Setenv("ADMIN_PASSWORD", password)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "ADMIN_PASSWORD of at least 8 characters") {
			t.Fatalf("expected to reject a password shorter than eight characters, got %v", err)
		}
	}
	for _, password := range []string{"R3d!abc8", "一二三四五六七八", "test-strong-admin-password"} {
		t.Setenv("ADMIN_PASSWORD", password)
		c, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if c.BaseURL != "https://api.example.com:18443" {
			t.Fatalf("production public URL lost its HTTPS port: %s", c.BaseURL)
		}
	}
}

func TestTrustedProxyMustBeExplicit(t *testing.T) {
	clearEnv(t)
	t.Setenv("TRUSTED_PROXY_CIDRS", "0.0.0.0/0")
	if _, err := Load(); err == nil {
		t.Fatal("trusted every network peer")
	}
	t.Setenv("TRUSTED_PROXY_CIDRS", "127.0.0.1/32, ::1/128")
	if c, err := Load(); err != nil || len(c.TrustedProxyCIDRs) != 2 {
		t.Fatalf("did not load proxy addresses: %+v, %v", c.TrustedProxyCIDRs, err)
	}
}
func TestDockerDatabasePasswordEscaping(t *testing.T) {
	clearEnv(t)
	t.Setenv("PGHOST", "db")
	t.Setenv("PGUSER", "runjie")
	t.Setenv("PGPASSWORD", "special@:/?#% password")
	t.Setenv("PGSSLMODE", "disable")
	u, e := url.Parse(DatabaseConnection())
	if e != nil {
		t.Fatal(e)
	}
	password, _ := u.User.Password()
	if password != "special@:/?#% password" || u.Host != "db:5432" || u.Query().Get("sslmode") != "disable" {
		t.Fatal("database URL credentials corrupted")
	}
}

func TestNotifyWebhookConfigValidation(t *testing.T) {
	clearEnv(t)
	t.Setenv("APP_ENV", "development")
	t.Setenv("NOTIFY_WEBHOOK_URL", "not-a-url")
	if _, err := Load(); err == nil {
		t.Fatal("accepted invalid webhook URL")
	}
	t.Setenv("NOTIFY_WEBHOOK_URL", "http://127.0.0.1:18999/hook")
	if c, err := Load(); err != nil || c.NotifyWebhookURL != "http://127.0.0.1:18999/hook" {
		t.Fatalf("development webhook failed: %+v %v", c, err)
	}

	clearEnv(t)
	t.Setenv("APP_ENV", "production")
	for k, v := range map[string]string{
		"DATABASE_URL": "postgres://db/runjie", "WECHAT_APP_ID": "wx-test", "WECHAT_APP_SECRET": "secret",
		"ADMIN_PASSWORD": "test-strong-admin-password", "MEDIA_SIGNING_KEY": strings.Repeat("x", 32),
		"STORAGE_DRIVER": "oss", "PUBLIC_BASE_URL": "https://api.example.com:18443",
		"OSS_REGION": "cn-hangzhou", "OSS_BUCKET": "private", "OSS_ACCESS_KEY_ID": "id", "OSS_ACCESS_KEY_SECRET": "secret",
	} {
		t.Setenv(k, v)
	}
	t.Setenv("NOTIFY_WEBHOOK_URL", "http://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abc")
	if _, err := Load(); err == nil {
		t.Fatal("production accepted non-HTTPS webhook URL")
	}
	t.Setenv("NOTIFY_WEBHOOK_URL", "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abc")
	t.Setenv("NOTIFY_WEBHOOK_SECRET", "top-secret")
	if c, err := Load(); err != nil || c.NotifyWebhookSecret != "top-secret" {
		t.Fatalf("production HTTPS webhook failed: %+v %v", c, err)
	}
}
