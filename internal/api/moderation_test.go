package api

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"runjie-sofa-interface/internal/domain"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type moderationListResponse struct {
	Items        []domain.ModerationLog `json:"items"`
	BlockedUsers []domain.BlockedUser   `json:"blockedUsers"`
	HasMore      bool                   `json:"hasMore"`
}

func TestModerationVocabularyBenignAndProfanity(t *testing.T) {
	benignSamples := []string{
		"想用草绿色亚麻布料，加滚边，支持干洗的款式，不要防抽丝问题，带USB插口旁边沙发死角也要包",
		"Lin / classic style / sofa cover",
		"妈咪卧室小单人位",
	}
	for _, sample := range benignSamples {
		if hit, matched := matchSensitiveText(sample); matched {
			t.Fatalf("unexpected sensitive match %q on benign text %q", hit, sample)
		}
	}

	abusiveSamples := []string{
		"操 你 妈 怎么这么贵",
		"这店傻*逼吧",
		"t.m.d 退钱",
		"就是个 sb 店",
		"ｃｎｍ",
	}
	for _, sample := range abusiveSamples {
		if _, matched := matchSensitiveText(sample); !matched {
			t.Fatalf("expected sensitive match on %q", sample)
		}
	}
}

func TestOrderModerationLoggingWebhookAndProductionCheck(t *testing.T) {
	f := setup(t)
	var hookCalls atomic.Int32
	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hookCalls.Add(1)
		w.WriteHeader(200)
	}))
	t.Cleanup(hookSrv.Close)
	f.s.Config.NotifyWebhookURL = hookSrv.URL
	f.s.NotifyClient = hookSrv.Client()

	// Profanity in order name / needs / village must be blocked (400), never trigger webhook, and write audit log.
	badOrder := map[string]any{
		"name": "李大傻*逼", "phone": "13800138000", "village": "大张庄", "sofaType": "三人",
		"needs": "帮我看看布料", "requestKey": "mod-bad-1", "privacyAccepted": true,
	}
	readResponse[map[string]string](t, f.request("POST", "/api/orders", f.customer, badOrder), 400)

	badOrderNeeds := map[string]any{
		"name": "张女士", "phone": "13800138000", "village": "春和镇", "sofaType": "三人",
		"needs": "你妈的赶紧做", "requestKey": "mod-bad-2", "privacyAccepted": true,
	}
	readResponse[map[string]string](t, f.request("POST", "/api/orders", f.customer, badOrderNeeds), 400)

	time.Sleep(40 * time.Millisecond)
	if hookCalls.Load() != 0 {
		t.Fatalf("rejected inquiry must not trigger webhook, got %d calls", hookCalls.Load())
	}

	// Non-admin cannot view moderation logs.
	readResponse[map[string]string](t, f.request("GET", "/api/admin/moderation", f.customer, nil), 403)
	modList := readResponse[moderationListResponse](t, f.request("GET", "/api/admin/moderation?limit=10", f.admin, nil), 200)
	if len(modList.Items) != 2 || modList.Items[0].UserTag == "" || modList.Items[0].Scene != "order_create" {
		t.Fatalf("unexpected moderation log items: %+v", modList)
	}

	// Benign order succeeds, strips admin trace fields on public endpoint, and exposes them to admin.
	goodOrderPayload := map[string]any{
		"name": "王女士", "phone": "13800138001", "village": "南麻草绿色亚麻", "sofaType": "转角",
		"needs": "滚边干洗沙发套，注意沙发死角和USB口", "requestKey": "mod-good-1", "privacyAccepted": true,
	}
	created := readResponse[domain.Order](t, f.request("POST", "/api/orders", f.customer, goodOrderPayload), 200)
	if created.SubmitIP != "" || created.UserTag != "" || created.UserBlocked {
		t.Fatalf("customer response must hide admin trace fields: %+v", created)
	}
	adminView := readResponse[domain.Order](t, f.request("GET", "/api/admin/orders/"+created.ID, f.admin, nil), 200)
	if adminView.UserTag == "" || adminView.UserBlocked {
		t.Fatalf("admin order response missing userTag or unexpected blocked flag: %+v", adminView)
	}

	// Profane supplement and change request are also rejected and logged.
	readResponse[map[string]string](t, f.request("POST", "/api/orders/"+created.ID+"/action", f.customer, map[string]any{
		"action": "supplement", "version": created.Version, "village": "滚 蛋",
	}), 400)
	readResponse[map[string]string](t, f.request("POST", "/api/orders/"+created.ID+"/action", f.customer, map[string]any{
		"action": "request", "version": created.Version, "message": "t.m.d 取消",
	}), 400)

	// Production WeChat msg_sec_check on order_create (scene 3) with expired token refresh once.
	f.s.Config.Env = "production"
	f.s.Config.AppSecret = "test-secret"
	var secCalls int
	var tokenCalls int
	f.s.Client.Transport = wechatExchange(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/cgi-bin/stable_token":
			tokenCalls++
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"access_token":"tk-` + string(rune('0'+tokenCalls)) + `","expires_in":7200}`))}, nil
		case "/wxa/msg_sec_check":
			secCalls++
			var p map[string]any
			_ = json.NewDecoder(r.Body).Decode(&p)
			if p["scene"] != float64(3) {
				t.Fatalf("expected order msg_sec_check scene 3, got %v", p["scene"])
			}
			if secCalls == 1 {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":40001}`))}, nil
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"errcode":0,"result":{"suggest":"risky","label":20003}}`))}, nil
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
			return nil, nil
		}
	})
	prodBad := map[string]any{
		"name": "陈先生", "phone": "13800138002", "village": "沟上", "sofaType": "三人",
		"needs": "包含微信安全接口拦截内容", "requestKey": "mod-prod-risk", "privacyAccepted": true,
	}
	readResponse[map[string]string](t, f.request("POST", "/api/orders", f.customer, prodBad), 400)
	if secCalls != 2 || tokenCalls != 2 {
		t.Fatalf("expected 40001 token refresh retry, got secCalls=%d tokenCalls=%d", secCalls, tokenCalls)
	}
	afterProd := readResponse[moderationListResponse](t, f.request("GET", "/api/admin/moderation?q=20003", f.admin, nil), 200)
	if len(afterProd.Items) != 1 || !strings.Contains(afterProd.Items[0].Reason, "20003") {
		t.Fatalf("expected WeChat label 20003 logged in moderation logs: %+v", afterProd)
	}
}

func TestUserBlockingEvidenceAndUnblock(t *testing.T) {
	f := setup(t)
	if err := f.repo.PutContent(t.Context(), domain.Content{ID: "case-ev", Kind: "case", Title: "米白换新", Published: true}); err != nil {
		t.Fatal(err)
	}

	// Create one order and one comment before blocking.
	goodOrder := map[string]any{
		"name": "刘女士", "phone": "13800138003", "village": "东庄", "sofaType": "三人",
		"needs": "咨询棉麻", "requestKey": "ev-ord-1", "privacyAccepted": true,
	}
	created := readResponse[domain.Order](t, f.request("POST", "/api/orders", f.customer, goodOrder), 200)
	readResponse[domain.CaseComment](t, f.request("POST", "/api/cases/case-ev/comments", f.customer, map[string]any{
		"text": "挺好看的", "requestKey": "ev-cm-key-1",
	}), 201)

	// Cannot block as non-admin, cannot block an admin user, and missing boolean fails.
	readResponse[map[string]string](t, f.request("POST", "/api/admin/users/"+created.UserID+"/block", f.customer, map[string]any{"blocked": true}), 403)
	readResponse[map[string]string](t, f.request("POST", "/api/admin/users/"+f.adminID+"/block", f.admin, map[string]any{"blocked": true}), 400)
	readResponse[map[string]string](t, f.request("POST", "/api/admin/users/"+created.UserID+"/block", f.admin, map[string]any{}), 400)

	// Discover visitor userId via admin comments endpoint as real client does.
	commentsPage := readResponse[listResult[domain.AdminCaseComment]](t, f.request("GET", "/api/admin/comments", f.admin, nil), 200)
	if len(commentsPage.Items) != 1 || commentsPage.Items[0].UserID != created.UserID || commentsPage.Items[0].UserTag == "" {
		t.Fatalf("admin comments missing visitor identity fields: %+v", commentsPage.Items)
	}

	// Admin blocks the visitor.
	blockRes := readResponse[map[string]any](t, f.request("POST", "/api/admin/users/"+created.UserID+"/block", f.admin, map[string]any{
		"blocked": true, "reason": "恶意辱骂骚扰",
	}), 200)
	if blockRes["blocked"] != true {
		t.Fatalf("expected blocked=true, got %+v", blockRes)
	}

	// Blocked visitor cannot submit orders, supplements, or comments (403).
	readResponse[map[string]string](t, f.request("POST", "/api/orders", f.customer, map[string]any{
		"name": "刘女士", "phone": "13800138003", "village": "东庄", "sofaType": "三人",
		"needs": "正常咨询也被限制", "requestKey": "ev-ord-2", "privacyAccepted": true,
	}), 403)
	readResponse[map[string]string](t, f.request("POST", "/api/orders/"+created.ID+"/action", f.customer, map[string]any{
		"action": "supplement", "version": created.Version, "phone": "13900139999",
	}), 403)
	readResponse[map[string]string](t, f.request("POST", "/api/cases/case-ev/comments", f.customer, map[string]any{
		"text": "再发一条试试", "requestKey": "ev-cm-key-2",
	}), 403)

	// Full evidence bundle captures userTag, openid, blocked status, orders, comments, and moderation logs.
	ev := readResponse[domain.UserEvidence](t, f.request("GET", "/api/admin/users/"+created.UserID+"/evidence", f.admin, nil), 200)
	if !ev.Blocked || ev.BlockReason != "恶意辱骂骚扰" || ev.OpenID == "" || len(ev.Orders) != 1 || len(ev.Comments) != 1 || len(ev.ModerationLogs) < 4 {
		t.Fatalf("unexpected evidence bundle: %+v", ev)
	}

	// Unblocking restores customer ability to submit.
	readResponse[map[string]any](t, f.request("POST", "/api/admin/users/"+created.UserID+"/block", f.admin, map[string]any{
		"blocked": false,
	}), 200)
	readResponse[domain.Order](t, f.request("POST", "/api/orders", f.customer, map[string]any{
		"name": "刘女士", "phone": "13800138003", "village": "东庄", "sofaType": "三人",
		"needs": "解封后恢复咨询", "requestKey": "ev-ord-3", "privacyAccepted": true,
	}), 200)
}
