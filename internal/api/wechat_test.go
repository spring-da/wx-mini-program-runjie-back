package api

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"runjie-sofa-interface/internal/domain"
)

type wechatExchange func(*http.Request) (*http.Response, error)

func (exchange wechatExchange) RoundTrip(r *http.Request) (*http.Response, error) {
	return exchange(r)
}

func TestWechatLoginExchangeAndSession(t *testing.T) {
	f := setup(t)
	f.s.Config.AppSecret = "test-app-secret"
	f.s.Client.Transport = wechatExchange(func(r *http.Request) (*http.Response, error) {
		query := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Host != "api.weixin.qq.com" || r.URL.Path != "/sns/jscode2session" ||
			query.Get("appid") != f.s.Config.AppID || query.Get("secret") != f.s.Config.AppSecret ||
			query.Get("grant_type") != "authorization_code" {
			t.Fatal("incorrect WeChat login exchange")
		}
		body := `{"openid":"wechat-test-user","session_key":"server-only"}`
		if query.Get("js_code") == "expired-code" {
			body = `{"errcode":40029,"errmsg":"invalid code"}`
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	path := "/api/auth/wechat"
	readResponse[map[string]string](t, f.request("POST", path, "", map[string]string{"code": "expired-code"}), 401)
	w := f.request("POST", path, "", map[string]string{"code": "valid-code"})
	session := readResponse[loginResponse](t, w, 200)
	if session.Token == "" || session.User.Role != "customer" || strings.Contains(w.Body.String(), "server-only") {
		t.Fatal("login failed to issue a customer session or returned provider credentials")
	}
	user := readResponse[domain.User](t, f.request("GET", "/api/me", session.Token, nil), 200)
	if user.ID != session.User.ID {
		t.Fatal("new session did not resolve to the same customer")
	}
}
