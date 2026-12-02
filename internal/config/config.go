package config

import (
	"bufio"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"unicode/utf8"
)

type Config struct {
	Env, Listen, BaseURL, DatabaseURL, AppID, AppSecret                                 string
	DevLogin                                                                            bool
	DevKey                                                                              string
	AdminPassword                                                                       string
	DevAdmins                                                                           []string
	TrustedProxyCIDRs                                                                   []netip.Prefix
	Storage, LocalDir, MediaKey, OSSRegion, OSSBucket, OSSEndpoint, OSSKeyID, OSSSecret string
	NotifyWebhookURL, NotifyWebhookSecret                                               string
}

// LoadDotEnv never overrides environment values supplied by Docker or the shell.
func LoadDotEnv(path string) error {
	f, e := os.Open(path)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		line := strings.TrimSpace(s.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), "\"'")
		if _, set := os.LookupEnv(k); !set {
			os.Setenv(k, v)
		}
	}
	return s.Err()
}
func value(k, f string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return f
}
func Load() (Config, error) {
	const localAddr = "127.0.0.1:18081"
	c := Config{Env: value("APP_ENV", "development"), Listen: value("LISTEN_ADDR", localAddr), BaseURL: strings.TrimRight(value("PUBLIC_BASE_URL", "http://"+localAddr), "/"), DatabaseURL: os.Getenv("DATABASE_URL"), AppID: os.Getenv("WECHAT_APP_ID"), AppSecret: os.Getenv("WECHAT_APP_SECRET"), DevLogin: os.Getenv("ALLOW_DEV_LOGIN") == "true", DevKey: os.Getenv("DEV_LOGIN_KEY"), DevAdmins: strings.Split(os.Getenv("DEV_ADMIN_OPENIDS"), ","), Storage: value("STORAGE_DRIVER", "local"), LocalDir: value("LOCAL_STORAGE_DIR", "./data/uploads"), MediaKey: os.Getenv("MEDIA_SIGNING_KEY"), OSSRegion: os.Getenv("OSS_REGION"), OSSBucket: os.Getenv("OSS_BUCKET"), OSSEndpoint: os.Getenv("OSS_ENDPOINT"), OSSKeyID: os.Getenv("OSS_ACCESS_KEY_ID"), OSSSecret: os.Getenv("OSS_ACCESS_KEY_SECRET")}
	c.DatabaseURL = DatabaseConnection()
	for raw := range strings.SplitSeq(os.Getenv("TRUSTED_PROXY_CIDRS"), ",") {
		if raw = strings.TrimSpace(raw); raw == "" {
			continue
		}
		prefix, err := netip.ParsePrefix(raw)
		if err != nil || prefix.Bits() == 0 || prefix.Addr().Is4In6() {
			return c, errors.New("TRUSTED_PROXY_CIDRS must contain specific IPv4 or IPv6 CIDRs")
		}
		c.TrustedProxyCIDRs = append(c.TrustedProxyCIDRs, prefix.Masked())
	}
	if c.Env != "development" && c.Env != "production" {
		return c, errors.New("APP_ENV must be development or production")
	}
	c.AdminPassword = os.Getenv("ADMIN_PASSWORD")
	if c.Env == "development" && c.AdminPassword == "" {
		c.AdminPassword = "88888888"
	}
	if c.DevLogin && (c.Env != "development" || c.DevKey == "") {
		return c, errors.New("development login requires development environment and DEV_LOGIN_KEY")
	}
	if c.Storage != "local" && c.Storage != "oss" {
		return c, errors.New("STORAGE_DRIVER must be local or oss")
	}
	if c.Env == "production" {
		if c.DatabaseURL == "" || c.AppID == "" || c.AppSecret == "" || len(c.MediaKey) < 32 || c.Storage != "oss" || !httpsOrigin(c.BaseURL) {
			return c, errors.New("production requires DATABASE_URL, WeChat credentials, OSS, an HTTPS PUBLIC_BASE_URL and 32+ character MEDIA_SIGNING_KEY")
		}
		if utf8.RuneCountInString(strings.TrimSpace(c.AdminPassword)) < 8 {
			return c, errors.New("production requires an ADMIN_PASSWORD of at least 8 characters")
		}
		if c.OSSEndpoint != "" && !httpsOrigin(c.OSSEndpoint) {
			return c, errors.New("production OSS_ENDPOINT must be an HTTPS origin")
		}
	}
	if c.Storage == "oss" && (c.OSSRegion == "" || c.OSSBucket == "" || c.OSSKeyID == "" || c.OSSSecret == "") {
		return c, errors.New("OSS configuration is incomplete")
	}
	c.NotifyWebhookURL = strings.TrimSpace(os.Getenv("NOTIFY_WEBHOOK_URL"))
	c.NotifyWebhookSecret = strings.TrimSpace(os.Getenv("NOTIFY_WEBHOOK_SECRET"))
	if c.NotifyWebhookURL != "" {
		parsed, err := url.Parse(c.NotifyWebhookURL)
		if err != nil || parsed.Hostname() == "" {
			return c, errors.New("NOTIFY_WEBHOOK_URL must be a valid HTTP or HTTPS URL")
		}
		if c.Env == "production" {
			if parsed.Scheme != "https" {
				return c, errors.New("production NOTIFY_WEBHOOK_URL must use HTTPS")
			}
		} else if parsed.Scheme != "http" && parsed.Scheme != "https" {
			return c, errors.New("NOTIFY_WEBHOOK_URL must use HTTP or HTTPS")
		}
	}
	return c, nil
}

func httpsOrigin(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && parsed.Scheme == "https" && parsed.Hostname() != "" && parsed.User == nil &&
		(parsed.Path == "" || parsed.Path == "/") && parsed.RawQuery == "" && !parsed.ForceQuery && parsed.Fragment == ""
}

// Build the URL safely when Docker passes PostgreSQL credentials separately.
func DatabaseConnection() string {
	if raw := os.Getenv("DATABASE_URL"); raw != "" {
		return raw
	}
	if os.Getenv("PGHOST") == "" {
		return ""
	}
	u := url.URL{Scheme: "postgres", Host: net.JoinHostPort(os.Getenv("PGHOST"), value("PGPORT", "5432")), Path: "/" + value("PGDATABASE", "runjie"), User: url.UserPassword(value("PGUSER", "runjie"), os.Getenv("PGPASSWORD"))}
	q := url.Values{"sslmode": {value("PGSSLMODE", "require")}}
	u.RawQuery = q.Encode()
	return u.String()
}
