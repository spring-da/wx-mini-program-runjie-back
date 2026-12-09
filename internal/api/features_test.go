package api

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"runjie-sofa-interface/internal/domain"
	"strings"
	"testing"
	"time"
)

func pngBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestShopWechatSettingsAndQR(t *testing.T) {
	f := setup(t)
	raw := pngBytes(t)
	readResponse[map[string]string](t, f.upload(f.customer, "shop", raw), 403)
	qr := readResponse[domain.Media](t, f.upload(f.admin, "shop", raw), 201)
	if qr.Purpose != "shop" || qr.URL == "" {
		t.Fatalf("unexpected shop media: %+v", qr)
	}
	privateMedia := readResponse[domain.Media](t, f.upload(f.customer, "consultation", raw), 201)

	badSettings := domain.DefaultSettings()
	badSettings.WechatQrMediaID = privateMedia.ID
	readResponse[map[string]string](t, f.request("PUT", "/api/admin/settings", f.admin, badSettings), 403)

	s := domain.DefaultSettings()
	s.WechatID = "  runjie_sofa_88  "
	s.WechatQrMediaID = qr.ID
	s.WechatQr = &domain.Media{ID: "forged", URL: "https://evil.invalid/qr.png"}
	saved := readResponse[domain.Settings](t, f.request("PUT", "/api/admin/settings", f.admin, s), 200)
	if saved.WechatID != "runjie_sofa_88" || saved.WechatQrMediaID != qr.ID || saved.WechatQr == nil || saved.WechatQr.ID != qr.ID || saved.WechatQr.URL == "" {
		t.Fatalf("saved settings did not rehydrate clean QR: %+v", saved)
	}
	fetched := readResponse[domain.Settings](t, f.request("GET", "/api/settings", "", nil), 200)
	if fetched.WechatID != "runjie_sofa_88" || fetched.WechatQr == nil || fetched.WechatQr.ID != qr.ID {
		t.Fatalf("public settings missing WeChat QR: %+v", fetched)
	}

	s.WechatQrMediaID = ""
	s.WechatQr = nil
	cleared := readResponse[domain.Settings](t, f.request("PUT", "/api/admin/settings", f.admin, s), 200)
	if cleared.WechatQr != nil || cleared.WechatQrMediaID != "" {
		t.Fatalf("QR was not cleared: %+v", cleared)
	}
}

func TestAdminOrderPrivateNoteSearchAndIsolation(t *testing.T) {
	f := setup(t)
	created := readResponse[domain.Order](t, f.request("POST", "/api/orders", f.customer, map[string]any{
		"name": "陈阿姨", "phone": "13800138000", "village": "南麻", "sofaType": "转角",
		"needs": "想做米白亚麻套", "requestKey": "order-note-search-1", "privacyAccepted": true,
	}), 200)

	noted := readResponse[domain.Order](t, f.request("POST", "/api/admin/orders/"+created.ID+"/action", f.admin, map[string]any{
		"action": "note", "version": created.Version, "note": "约周五上午携带布样上门量尺",
	}), 200)
	if noted.InternalNote != "约周五上午携带布样上门量尺" {
		t.Fatalf("note was not saved: %+v", noted)
	}

	adminHits := readResponse[[]domain.Order](t, f.request("GET", "/api/admin/orders?q=量尺", f.admin, nil), 200)
	if len(adminHits) != 1 || adminHits[0].ID != created.ID || adminHits[0].InternalNote == "" {
		t.Fatalf("admin note search failed: %+v", adminHits)
	}
	customerHits := readResponse[[]domain.Order](t, f.request("GET", "/api/orders?q=量尺", f.customer, nil), 200)
	if len(customerHits) != 1 {
		// Note: customer endpoint ignores q (`page.Search = ""`), so all customer orders return without exposing InternalNote.
		t.Fatalf("unexpected customer list: %+v", customerHits)
	}
	if customerHits[0].InternalNote != "" {
		t.Fatalf("customer list leaked internal note: %+v", customerHits[0])
	}
	customerDetail := readResponse[domain.Order](t, f.request("GET", "/api/orders/"+created.ID, f.customer, nil), 200)
	if customerDetail.InternalNote != "" || customerDetail.FollowUp != "" {
		t.Fatalf("customer detail leaked internal fields: %+v", customerDetail)
	}
}

func TestInquiryWebhookNotification(t *testing.T) {
	type capturedHook struct {
		signature string
		body      []byte
		payload   map[string]any
	}
	hooks := make(chan capturedHook, 8)
	failUpstream := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failUpstream {
			w.WriteHeader(500)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var decoded map[string]any
		_ = json.Unmarshal(raw, &decoded)
		hooks <- capturedHook{signature: r.Header.Get("X-Webhook-Signature"), body: raw, payload: decoded}
		w.WriteHeader(200)
	}))
	defer server.Close()

	f := setup(t)
	f.s.Config.NotifyWebhookURL = server.URL + "/hook"
	f.s.Config.NotifyWebhookSecret = "hook-secret"

	session := readResponse[map[string]bool](t, f.request("GET", "/api/admin/session", f.admin, nil), 200)
	if !session["notifyConfigured"] {
		t.Fatalf("admin session did not report notifyConfigured: %+v", session)
	}
	readResponse[map[string]bool](t, f.request("POST", "/api/admin/notify/test", f.admin, nil), 200)
	select {
	case got := <-hooks:
		mac := hmac.New(sha256.New, []byte("hook-secret"))
		mac.Write(got.body)
		wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		if got.signature != wantSig || got.payload["event"] != "inquiry.test" {
			t.Fatalf("unexpected test webhook payload/signature: sig=%q payload=%+v", got.signature, got.payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for test webhook")
	}

	payload := map[string]any{
		"name": "周女士", "phone": "13900139000", "village": "大张庄", "sofaType": "三人",
		"needs": "扶手想加防滑垫", "requestKey": "hook-order-1", "privacyAccepted": true,
	}
	order := readResponse[domain.Order](t, f.request("POST", "/api/orders", f.customer, payload), 200)
	readResponse[domain.Order](t, f.request("POST", "/api/orders", f.customer, payload), 200)
	select {
	case got := <-hooks:
		if got.payload["event"] != "inquiry.created" || !strings.Contains(got.payload["content"].(string), "周女士") {
			t.Fatalf("unexpected create webhook: %+v", got.payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for createOrder webhook")
	}

	// Ensure duplicate requestKey retry did NOT fire a second webhook.
	select {
	case extra := <-hooks:
		t.Fatalf("duplicate webhook fired on retry: %+v", extra.payload)
	case <-time.After(150 * time.Millisecond):
	}

	readResponse[domain.Order](t, f.request("POST", "/api/orders/"+order.ID+"/action", f.customer, map[string]any{
		"action": "supplement", "version": order.Version, "phone": "13900139001",
	}), 200)
	select {
	case got := <-hooks:
		if got.payload["event"] != "inquiry.supplemented" || !strings.Contains(got.payload["content"].(string), "13900139001") {
			t.Fatalf("unexpected supplement webhook: %+v", got.payload)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for supplementOrder webhook")
	}

	failUpstream = true
	readResponse[map[string]string](t, f.request("POST", "/api/admin/notify/test", f.admin, nil), 502)

	// Verify platform-specific webhook builders.
	wecomReq, err := buildWebhookRequest(t.Context(), "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=k1", "", "inquiry.created", "新咨询", "详情", nil)
	if err != nil || !strings.Contains(wecomReq.URL.String(), "qyapi.weixin.qq.com") {
		t.Fatalf("wecom build failed: %v", err)
	}
	dingReq, err := buildWebhookRequest(t.Context(), "https://oapi.dingtalk.com/robot/send?access_token=t1", "SEC123", "inquiry.created", "新咨询", "详情", nil)
	if err != nil || dingReq.URL.Query().Get("timestamp") == "" || dingReq.URL.Query().Get("sign") == "" {
		t.Fatalf("dingtalk signing failed: %v %q", err, dingReq.URL.RawQuery)
	}
	feishuReq, err := buildWebhookRequest(t.Context(), "https://open.feishu.cn/open-apis/bot/v2/hook/abc", "FSEC", "inquiry.created", "新咨询", "详情", nil)
	if err != nil {
		t.Fatalf("feishu build failed: %v", err)
	}
	var feishuBody map[string]any
	_ = json.NewDecoder(feishuReq.Body).Decode(&feishuBody)
	if feishuBody["msg_type"] != "text" || feishuBody["sign"] == "" || feishuBody["timestamp"] == "" {
		t.Fatalf("feishu body invalid: %+v", feishuBody)
	}
	scReq, err := buildWebhookRequest(t.Context(), "https://sctapi.ftqq.com/SCT123.send", "", "inquiry.created", "新咨询", "详情", nil)
	if err != nil {
		t.Fatalf("serverchan build failed: %v", err)
	}
	var scBody map[string]any
	_ = json.NewDecoder(scReq.Body).Decode(&scBody)
	if scBody["title"] != "新咨询" || scBody["desp"] != "详情" {
		t.Fatalf("serverchan body invalid: %+v", scBody)
	}
}

func TestAdminCommentsListReplyAndModerate(t *testing.T) {
	f := setup(t)
	if err := f.repo.PutContent(t.Context(), domain.Content{ID: "case-a", Kind: "case", Title: "米白裙边", Published: true}); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.PutContent(t.Context(), domain.Content{ID: "case-b", Kind: "case", Title: "复古条纹", Published: true}); err != nil {
		t.Fatal(err)
	}

	c1 := readResponse[domain.CaseComment](t, f.request("POST", "/api/cases/case-a/comments", f.customer, map[string]any{
		"text": "米白很清爽，耐脏吗？", "requestKey": "c-vis-key-1",
	}), 201)
	c2 := readResponse[domain.CaseComment](t, f.request("POST", "/api/cases/case-b/comments", f.other, map[string]any{
		"text": "条纹配色好看", "requestKey": "c-vis-key-2",
	}), 201)
	readResponse[map[string]string](t, f.request("GET", "/api/admin/comments", f.customer, nil), 403)
	readResponse[map[string]string](t, f.request("POST", "/api/admin/cases/case-a/comments", f.customer, map[string]any{
		"text": "伪造回复", "parentId": c1.ID, "requestKey": "c-spoof-key",
	}), 403)

	reply := readResponse[domain.CaseComment](t, f.request("POST", "/api/admin/cases/case-a/comments", f.admin, map[string]any{
		"text": "可拆洗的，很方便打理。", "parentId": c1.ID, "requestKey": "c-adm-key-1",
	}), 201)
	if !reply.Merchant || reply.Author != "闰姐" {
		t.Fatalf("admin reply author invalid: %+v", reply)
	}
	retry := readResponse[domain.CaseComment](t, f.request("POST", "/api/admin/cases/case-a/comments", f.admin, map[string]any{
		"text": "可拆洗的，很方便打理。", "parentId": c1.ID, "requestKey": "c-adm-key-1",
	}), 200)
	if retry.ID != reply.ID {
		t.Fatal("admin reply retry duplicated comment")
	}

	all := readResponse[listResult[domain.AdminCaseComment]](t, f.request("GET", "/api/admin/comments?limit=2", f.admin, nil), 200)
	if !all.HasMore || len(all.Items) != 2 {
		t.Fatalf("expected paged 2 items with hasMore, got %+v", all)
	}
	visitors := readResponse[listResult[domain.AdminCaseComment]](t, f.request("GET", "/api/admin/comments?role=visitor", f.admin, nil), 200)
	if len(visitors.Items) != 2 {
		t.Fatalf("visitor filter failed: %+v", visitors)
	}
	merchants := readResponse[listResult[domain.AdminCaseComment]](t, f.request("GET", "/api/admin/comments?role=merchant&q=米白裙边", f.admin, nil), 200)
	if len(merchants.Items) != 1 || merchants.Items[0].CaseID != "case-a" || merchants.Items[0].CaseTitle != "米白裙边" || merchants.Items[0].ReplyTo != c1.Author {
		t.Fatalf("merchant/title search failed: %+v", merchants)
	}

	readResponse[map[string]bool](t, f.request("DELETE", "/api/admin/cases/case-b/comments/"+c2.ID, f.admin, nil), 200)
	afterDelete := readResponse[listResult[domain.AdminCaseComment]](t, f.request("GET", "/api/admin/comments?role=visitor", f.admin, nil), 200)
	if len(afterDelete.Items) != 1 || afterDelete.Items[0].ID != c1.ID {
		t.Fatalf("deleted comment still listed: %+v", afterDelete)
	}
}

func TestSupplementOrderNeeds(t *testing.T) {
	f := setup(t)
	created := readResponse[domain.Order](t, f.request("POST", "/api/orders", f.customer, map[string]any{
		"name": "赵女士", "phone": "13800138009", "village": "东关", "sofaType": "三人",
		"needs": "米色布料", "requestKey": "order-needs-supplement-1", "privacyAccepted": true,
	}), 200)

	updated := readResponse[domain.Order](t, f.request("POST", "/api/orders/"+created.ID+"/action", f.customer, map[string]any{
		"action": "supplement", "version": created.Version, "needs": "  米色布料，扶手想加防滑底，做三个坐垫  ",
	}), 200)
	if updated.Needs != "米色布料，扶手想加防滑底，做三个坐垫" || updated.Version != created.Version+1 {
		t.Fatalf("unexpected supplemented needs: %+v", updated)
	}

	// Retry of identical payload with stale version must remain idempotent.
	retried := readResponse[domain.Order](t, f.request("POST", "/api/orders/"+created.ID+"/action", f.customer, map[string]any{
		"action": "supplement", "version": created.Version, "needs": "米色布料，扶手想加防滑底，做三个坐垫",
	}), 200)
	if retried.Version != updated.Version || retried.Needs != updated.Needs {
		t.Fatalf("idempotent retry altered order: %+v", retried)
	}

	// Reject needs over 1000 runes.
	readResponse[map[string]string](t, f.request("POST", "/api/orders/"+created.ID+"/action", f.customer, map[string]any{
		"action": "supplement", "version": updated.Version, "needs": strings.Repeat("布", 1001),
	}), 400)
}

func TestHomeCaseCoverSetting(t *testing.T) {
	f := setup(t)
	raw := pngBytes(t)
	photo := readResponse[domain.Media](t, f.upload(f.admin, "case", raw), 201)

	if err := f.repo.PutContent(t.Context(), domain.Content{
		ID: "case-draft", Kind: "case", Title: "草稿案例", Published: false, MediaIDs: []string{photo.ID},
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.PutContent(t.Context(), domain.Content{
		ID: "case-live", Kind: "case", Title: "米白裙边案例", Published: true, MediaIDs: []string{photo.ID},
	}); err != nil {
		t.Fatal(err)
	}

	s := domain.DefaultSettings()
	s.HomeCaseID = "case-missing"
	readResponse[map[string]string](t, f.request("PUT", "/api/admin/settings", f.admin, s), 400)

	s.HomeCaseID = "case-draft"
	readResponse[map[string]string](t, f.request("PUT", "/api/admin/settings", f.admin, s), 400)

	s.HomeCaseID = "case-live"
	s.HomeCaseCover = &domain.Media{ID: "forged", URL: "https://evil.invalid/fake.png"}
	s.HomeCaseTitle = "伪造标题"
	saved := readResponse[domain.Settings](t, f.request("PUT", "/api/admin/settings", f.admin, s), 200)
	if saved.HomeCaseID != "case-live" || saved.HomeCaseTitle != "米白裙边案例" ||
		saved.HomeCaseCover == nil || saved.HomeCaseCover.ID != photo.ID || saved.HomeCaseCover.ThumbnailURL == "" || saved.HomeCaseCover.URL == "" {
		t.Fatalf("saved settings did not hydrate clean home case cover: %+v", saved)
	}

	fetched := readResponse[domain.Settings](t, f.request("GET", "/api/settings", "", nil), 200)
	if fetched.HomeCaseCover == nil || fetched.HomeCaseCover.ID != photo.ID || fetched.HomeCaseTitle != "米白裙边案例" {
		t.Fatalf("public settings missing hydrated home case cover: %+v", fetched)
	}

	// Unpublishing the configured case omits homeCaseCover cleanly without error.
	if err := f.repo.PutContent(t.Context(), domain.Content{
		ID: "case-live", Kind: "case", Title: "米白裙边案例", Published: false, MediaIDs: []string{photo.ID},
	}); err != nil {
		t.Fatal(err)
	}
	afterUnpublish := readResponse[domain.Settings](t, f.request("GET", "/api/settings", "", nil), 200)
	if afterUnpublish.HomeCaseCover != nil || afterUnpublish.HomeCaseTitle != "" {
		t.Fatalf("unpublished case should not hydrate homeCaseCover: %+v", afterUnpublish)
	}
}
