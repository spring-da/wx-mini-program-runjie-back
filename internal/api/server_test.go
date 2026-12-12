package api

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"runjie-sofa-interface/internal/config"
	"runjie-sofa-interface/internal/domain"
	"runjie-sofa-interface/internal/storage"
	"runjie-sofa-interface/internal/store"
	"strings"
	"sync"
	"testing"
	"time"
)

type fixture struct {
	t                      *testing.T
	s                      *Server
	h                      http.Handler
	repo                   *store.Memory
	customer, other, admin string
	adminID                string
	adminGrant             string
}

const testAdminPassword = "test-workbench-password"

func setup(t *testing.T) *fixture {
	t.Helper()
	repo := store.NewMemory()
	c := config.Config{Env: "development", AppID: "test-app", BaseURL: "http://local", DevLogin: true, DevKey: "test-key", DevAdmins: []string{"dev-sister"}, AdminPassword: testAdminPassword, MediaKey: strings.Repeat("m", 32)}
	s := New(c, repo, storage.Local{Root: t.TempDir()})
	f := &fixture{t: t, s: s, h: s.Handler(), repo: repo}
	f.customer, _ = f.wechatSession("wx-a")
	f.other, _ = f.wechatSession("wx-b")
	f.admin, f.adminID = f.wechatSession("wx-sister")
	if err := f.repo.SetRole(context.Background(), f.adminID, "admin"); err != nil {
		t.Fatal(err)
	}
	f.adminGrant = readResponse[struct{ Token string }](t, f.request("POST", "/api/admin/session", f.admin, map[string]string{"password": testAdminPassword}), 200).Token
	return f
}
func (f *fixture) request(method, path, token string, payload any) *httptest.ResponseRecorder {
	grant := ""
	if token == f.admin {
		grant = f.adminGrant
	}
	return f.requestWithGrant(method, path, token, grant, payload)
}
func (f *fixture) requestWithGrant(method, path, token, grant string, payload any) *httptest.ResponseRecorder {
	f.t.Helper()
	var b io.Reader
	if payload != nil {
		raw, e := json.Marshal(payload)
		if e != nil {
			f.t.Fatal(e)
		}
		b = bytes.NewReader(raw)
	}
	r := httptest.NewRequest(method, path, b)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Dev-Key", "test-key")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if grant != "" {
		r.Header.Set(adminTokenHeader, grant)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func readResponse[T any](t *testing.T, w *httptest.ResponseRecorder, status int) T {
	t.Helper()
	if w.Code != status {
		t.Fatalf("want %d got %d: %s", status, w.Code, w.Body.String())
	}
	var v T
	if e := json.Unmarshal(w.Body.Bytes(), &v); e != nil {
		t.Fatal(e)
	}
	return v
}

type loginResponse struct {
	Token string
	User  domain.User
}

func (f *fixture) login(id string) (string, string) {
	v := readResponse[loginResponse](f.t, f.request("POST", "/api/auth/development", "", map[string]string{"identity": id}), 200)
	return v.Token, v.User.ID
}
func (f *fixture) wechatSession(openID string) (string, string) {
	f.t.Helper()
	r := httptest.NewRequest("POST", "/api/auth/wechat", nil)
	w := httptest.NewRecorder()
	if err := f.s.issue(w, r, openID, "", false); err != nil {
		f.t.Fatal(err)
	}
	v := readResponse[loginResponse](f.t, w, 200)
	return v.Token, v.User.ID
}
func (f *fixture) create(key string) domain.Order {
	return readResponse[domain.Order](f.t, f.request("POST", "/api/orders", f.customer, map[string]any{"name": "王阿姨", "phone": "13800000000", "village": "测试村", "requestKey": key, "privacyAccepted": true}), 200)
}
func (f *fixture) action(o domain.Order, admin bool, a map[string]any) domain.Order {
	f.t.Helper()
	token, path := f.customer, "/api/orders/"
	if admin {
		token, path = f.admin, "/api/admin/orders/"
	}
	a["version"] = o.Version
	return readResponse[domain.Order](f.t, f.request("POST", path+o.ID+"/action", token, a), 200)
}
func validQuote() map[string]any {
	return map[string]any{"scope": "三人沙发套", "dimensions": "长 220 厘米，其他尺寸已沟通", "fabric": "A01 棉麻", "pieces": "1 套", "dueDate": "2026-12-20", "delivery": "约定地点自取", "items": []map[string]any{{"name": "材料费", "amount": 20000}, {"name": "加工费", "amount": 15000}}}
}
func TestInquiryReplyVisibilityAndVersion(t *testing.T) {
	f := setup(t)
	o := f.create("inquiry-reply")
	path := "/api/admin/orders/" + o.ID + "/action"
	for _, message := range []string{"   ", strings.Repeat("字", 501)} {
		if f.request("POST", path, f.admin, map[string]any{"action": "reply", "version": o.Version, "message": message}).Code != 400 {
			t.Fatal("invalid reply accepted")
		}
	}
	if f.request("POST", path, f.customer, map[string]any{"action": "reply", "version": o.Version, "message": "越权回复"}).Code != 403 {
		t.Fatal("customer replied as admin")
	}
	updated := f.action(o, true, map[string]any{"action": "reply", "message": "  可以换套，方便的话先拍张沙发照片，也可以电话聊。  "})
	if len(updated.Replies) != 1 || updated.Replies[0].Text != "可以换套，方便的话先拍张沙发照片，也可以电话聊。" || updated.Version != o.Version+1 || updated.Status != o.Status {
		t.Fatal("reply missing or changed production state")
	}
	if f.request("POST", path, f.admin, map[string]any{"action": "reply", "version": o.Version, "message": "过期版本"}).Code != 409 {
		t.Fatal("stale reply accepted")
	}
	updated = f.action(updated, true, map[string]any{"action": "reply", "message": "再补充一句：可以先说说喜欢的颜色。"})
	f.action(updated, true, map[string]any{"action": "note", "note": "内部备注不能给客户看"})
	visible := readResponse[domain.Order](t, f.request("GET", "/api/orders/"+o.ID, f.customer, nil), 200)
	if len(visible.Replies) != 2 || visible.InternalNote != "" {
		t.Fatal("replies missing or internal note leaked")
	}
	list := readResponse[[]domain.Order](t, f.request("GET", "/api/orders", f.customer, nil), 200)
	if len(list) != 1 || len(list[0].Replies) != 2 {
		t.Fatal("reply not visible in own request list")
	}
	if f.request("GET", "/api/orders/"+o.ID, f.other, nil).Code != 404 {
		t.Fatal("another customer accessed replies")
	}
}
func TestIdentityReuseWithoutUnionID(t *testing.T) {
	f := setup(t)
	_, firstID := f.login("dev-a")
	token, secondID := f.login("dev-a")
	if firstID != secondID {
		t.Fatal("same OpenID created another user")
	}
	if strings.Contains(f.request("GET", "/api/me", token, nil).Body.String(), "openid") {
		t.Fatal("provider identifier leaked")
	}
}
func TestCustomerSupplementKeepsOriginalInquiryAndPrivateFollowUp(t *testing.T) {
	f := setup(t)
	o := f.create("supplement")
	var photo bytes.Buffer
	if err := png.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	mine := readResponse[domain.Media](t, f.upload(f.customer, "consultation", photo.Bytes()), 201)
	foreign := readResponse[domain.Media](t, f.upload(f.other, "consultation", photo.Bytes()), 201)
	waiting := f.action(o, true, map[string]any{"action": "follow_up", "status": "waiting_customer"})
	path := "/api/orders/" + o.ID + "/action"
	form := map[string]any{"action": "supplement", "version": o.Version, "phone": "0086 139-1234-5678", "mediaIds": []string{mine.ID}}
	readResponse[map[string]string](t, f.request("POST", path, f.other, form), 404)
	readResponse[map[string]string](t, f.request("POST", path, f.customer, form), 409)
	form["version"] = waiting.Version
	form["mediaIds"] = []string{foreign.ID}
	readResponse[map[string]string](t, f.request("POST", path, f.customer, form), 403)
	form["mediaIds"] = []string{mine.ID}
	invalidPhone := readResponse[map[string]string](t, f.request("POST", path, f.customer, map[string]any{
		"action": "supplement", "version": waiting.Version, "phone": "1555555",
	}), 400)
	if invalidPhone["error"] != inquiryMobileError {
		t.Fatalf("unexpected phone error: %v", invalidPhone)
	}
	saved := readResponse[domain.Order](t, f.request("POST", path, f.customer, form), 200)
	retry := readResponse[domain.Order](t, f.request("POST", path, f.customer, form), 200)
	if saved.ID != o.ID || saved.Status != o.Status || saved.Phone != "13912345678" ||
		len(saved.Images) != 1 || saved.Images[0].ID != mine.ID || retry.Version != saved.Version ||
		len(retry.MediaIDs) != 1 || saved.FollowUp != "" {
		t.Fatalf("unexpected saved inquiry or retry: %+v", saved)
	}
	list := readResponse[[]domain.Order](t, f.request("GET", "/api/orders", f.customer, nil), 200)
	if len(list) != 1 || list[0].FollowUp != "" {
		t.Fatal("the update duplicated the inquiry or exposed internal follow-up status")
	}
	adminView := readResponse[domain.Order](t, f.request("GET", "/api/admin/orders/"+o.ID, f.admin, nil), 200)
	if adminView.FollowUp != "customer_updated" || adminView.Phone != saved.Phone {
		t.Fatal("new customer information did not appear in the workbench")
	}
	cancelled := f.action(saved, false, map[string]any{"action": "cancel"})
	form["version"] = cancelled.Version
	form["phone"] = "13811112222"
	readResponse[map[string]string](t, f.request("POST", path, f.customer, form), 400)
}

func TestInquiryLocationIsOptionalEditableAndPrivate(t *testing.T) {
	f := setup(t)
	create := map[string]any{"name": "王阿姨", "phone": "13800000000", "requestKey": "with-map", "privacyAccepted": true}
	initial := domain.InquiryLocation{Name: "地图测试点", Address: "测试村东口", Latitude: 36.19, Longitude: 118.17}
	readResponse[map[string]string](t, f.request("POST", "/api/orders", f.customer, create), 400)
	create["location"] = map[string]any{"name": "缺少坐标", "longitude": 118}
	readResponse[map[string]string](t, f.request("POST", "/api/orders", f.customer, create), 400)
	create["location"] = domain.InquiryLocation{Name: "坐标越界", Latitude: 91, Longitude: 118}
	readResponse[map[string]string](t, f.request("POST", "/api/orders", f.customer, create), 400)
	create["privacyAccepted"], create["location"] = false, initial
	readResponse[map[string]string](t, f.request("POST", "/api/orders", f.customer, create), 400)
	create["privacyAccepted"] = true
	order := readResponse[domain.Order](t, f.request("POST", "/api/orders", f.customer, create), 200)
	path := "/api/orders/" + order.ID
	if order.Location == nil || *order.Location != initial {
		t.Fatal("the selected map position was not saved")
	}
	readResponse[map[string]string](t, f.request("GET", path, f.other, nil), 404)
	ownerList := readResponse[[]domain.Order](t, f.request("GET", "/api/orders", f.customer, nil), 200)
	adminList := readResponse[[]domain.Order](t, f.request("GET", "/api/admin/orders", f.admin, nil), 200)
	if len(ownerList) != 1 || len(adminList) != 1 || ownerList[0].Location != nil || adminList[0].Location != nil {
		t.Fatal("precise positions must be omitted from order lists")
	}
	newLocation := domain.InquiryLocation{Name: "重新标点", Latitude: 36.21, Longitude: 118.21}
	patch := map[string]any{"action": "supplement", "version": order.Version, "location": newLocation}
	readResponse[map[string]string](t, f.request("POST", path+"/action", f.other, patch), 404)
	updated := readResponse[domain.Order](t, f.request("POST", path+"/action", f.customer, patch), 200)
	replayed := readResponse[domain.Order](t, f.request("POST", path+"/action", f.customer, patch), 200)
	admin := readResponse[domain.Order](t, f.request("GET", "/api/admin/orders/"+order.ID, f.admin, nil), 200)
	if updated.Version != replayed.Version || admin.Location == nil || *admin.Location != newLocation || admin.FollowUp != "customer_updated" {
		t.Fatal("location update was not visible to the operator or was applied twice")
	}
	patch["location"] = nil
	readResponse[map[string]string](t, f.request("POST", path+"/action", f.customer, patch), 409)
	patch["version"] = updated.Version
	readResponse[map[string]string](t, f.request("POST", path+"/action", f.customer, patch), 400)
	patch["village"] = "手填测试村"
	cleared := readResponse[domain.Order](t, f.request("POST", path+"/action", f.customer, patch), 200)
	if cleared.Location != nil || cleared.Village != "手填测试村" {
		t.Fatal("removing the pin did not preserve the manual alternative")
	}
}

func TestProductionHidesKnownFixtures(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	settings := domain.DefaultSettings()
	settings.Phone = fixtureShopPhone
	if err := f.repo.PutSettings(ctx, settings); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"c_debug_fabric_cream", "c_real_fabric"} {
		if err := f.repo.PutContent(ctx, domain.Content{ID: id, Kind: "fabric", Published: true}); err != nil {
			t.Fatal(err)
		}
	}
	dev := readResponse[[]domain.Content](t, f.request("GET", "/api/content?kind=fabric", "", nil), 200)
	if len(dev) != 2 {
		t.Fatal("development fixtures should remain available")
	}
	f.s.Config.Env = "production"
	public := readResponse[[]domain.Content](t, f.request("GET", "/api/content?kind=fabric&view=cover&limit=1", "", nil), 200)
	if len(public) != 1 || public[0].ID != "c_real_fabric" {
		t.Fatal("the fixture occupied a public fabric slot")
	}
	readResponse[map[string]string](t, f.request("GET", "/api/content/c_debug_fabric_cream", "", nil), 404)
	readResponse[domain.Content](t, f.request("GET", "/api/admin/content/c_debug_fabric_cream", f.admin, nil), 200)
	if v := readResponse[domain.Settings](t, f.request("GET", "/api/settings", "", nil), 200); v.Phone != "" {
		t.Fatal("fixture phone exposed as public contact")
	}
}

func TestDevelopmentLoginDisabledInProduction(t *testing.T) {
	f := setup(t)
	f.s.Config.Env = "production"
	if w := f.request("POST", "/api/auth/development", "", map[string]string{"identity": "dev-sister"}); w.Code != 404 {
		t.Fatal(w.Code)
	}
}
func TestOrderOwnershipAndAdminRevocation(t *testing.T) {
	f := setup(t)
	o := f.create("ownership")
	if w := f.request("GET", "/api/orders/"+o.ID, f.other, nil); w.Code != 404 {
		t.Fatal("other customer read order")
	}
	if w := f.request("GET", "/api/admin/orders", f.customer, nil); w.Code != 403 {
		t.Fatal("customer entered admin")
	}
	_ = f.repo.SetRole(context.Background(), f.adminID, "customer")
	if w := f.request("GET", "/api/admin/orders", f.admin, nil); w.Code != 403 {
		t.Fatal("stale token retained revoked role")
	}
}
func TestIdempotentSubmissionSurvivesUpdates(t *testing.T) {
	f := setup(t)
	o := f.create("same-key")
	again := f.create("same-key")
	if again.ID != o.ID {
		t.Fatal("duplicate created")
	}
	o = f.action(o, true, map[string]any{"action": "status", "status": "discussing"})
	again = f.create("same-key")
	if again.ID != o.ID || again.Status != "discussing" {
		t.Fatal("retry replaced existing order")
	}
	setting := domain.DefaultSettings()
	setting.BookingStatus = "paused"
	if err := f.repo.PutSettings(context.Background(), setting); err != nil {
		t.Fatal(err)
	}
	if again = f.create("same-key"); again.ID != o.ID {
		t.Fatal("retry stopped working after new inquiries were paused")
	}
	o.Phone = "010-12345678"
	o.Version++
	if err := f.repo.UpdateOrder(context.Background(), o, o.Version-1); err != nil {
		t.Fatal(err)
	}
	again = readResponse[domain.Order](t, f.request("POST", "/api/orders", f.customer, map[string]any{
		"name": o.Name, "phone": o.Phone, "village": o.Village, "requestKey": "same-key", "privacyAccepted": true,
	}), 200)
	if again.ID != o.ID || again.Phone != o.Phone {
		t.Fatal("retry stopped working for a previously accepted phone number")
	}
	updated := f.action(again, false, map[string]any{"action": "supplement", "needs": "补充沙发尺寸"})
	if updated.Phone != o.Phone || updated.Needs != "补充沙发尺寸" {
		t.Fatal("editing other details changed the existing phone number")
	}
}
func TestInquiryPhoneAndUnicodeLength(t *testing.T) {
	f := setup(t)
	payload := map[string]any{"name": "王阿姨", "village": "测试村",
		"needs": strings.Repeat("🛋", 1000), "requestKey": "length-test", "privacyAccepted": true}
	for _, phone := range []string{"", "1555555", "12345678901", "010-12345678", "+852 9123 4567", "138001380000", "++----"} {
		payload["phone"] = phone
		failure := readResponse[map[string]string](t, f.request("POST", "/api/orders", f.customer, payload), 400)
		if failure["error"] != inquiryMobileError {
			t.Fatalf("unexpected error for phone %q: %v", phone, failure)
		}
	}
	payload["phone"] = " +86 138 0000-0000 "
	order := readResponse[domain.Order](t, f.request("POST", "/api/orders", f.customer, payload), 200)
	if order.Phone != "13800000000" {
		t.Fatalf("phone was not normalized: %q", order.Phone)
	}
}
func TestQuoteVersionAndWorkflow(t *testing.T) {
	f := setup(t)
	o := f.create("quote")
	o = f.action(o, true, map[string]any{"action": "status", "status": "discussing"})
	o = f.action(o, true, map[string]any{"action": "quote", "quote": validQuote()})
	old := o.Quotes[0]
	if old.Total != 35000 {
		t.Fatal(old.Total)
	}
	o = f.action(o, false, map[string]any{"action": "confirm", "quoteId": old.ID})
	if o.Status != "scheduled" || o.Quotes[0].ConfirmedAt == nil {
		t.Fatal("quote not confirmed")
	}
	o = f.action(o, true, map[string]any{"action": "quote", "quote": validQuote()})
	if o.Status != "quoted" || o.Quotes[1].ConfirmedAt != nil || o.Quotes[0].ConfirmedAt == nil {
		t.Fatal("old confirmation was reused")
	}
	w := f.request("POST", "/api/orders/"+o.ID+"/action", f.customer, map[string]any{"action": "confirm", "version": o.Version, "quoteId": old.ID})
	if w.Code != 409 {
		t.Fatal("stale quote accepted")
	}
	o = f.action(o, false, map[string]any{"action": "confirm", "quoteId": o.Quotes[1].ID})
	for _, state := range []string{"making", "ready", "completed"} {
		o = f.action(o, true, map[string]any{"action": "status", "status": state})
	}
	if o.Status != "completed" {
		t.Fatal(o.Status)
	}
}
func TestConcurrentUpdateOnlyOneSucceeds(t *testing.T) {
	f := setup(t)
	o := f.create("concurrent")
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := f.request("POST", "/api/admin/orders/"+o.ID+"/action", f.admin, map[string]any{"action": "status", "status": "discussing", "version": o.Version})
			codes <- w.Code
		}()
	}
	wg.Wait()
	close(codes)
	ok, conflict := 0, 0
	for code := range codes {
		if code == 200 {
			ok++
		}
		if code == 409 {
			conflict++
		}
	}
	if ok != 1 || conflict != 1 {
		t.Fatalf("ok=%d conflict=%d", ok, conflict)
	}
}
func TestNotesStayPrivateAndChangesNeedReview(t *testing.T) {
	f := setup(t)
	o := f.create("note")
	o = f.action(o, true, map[string]any{"action": "note", "note": "private note"})
	if !strings.Contains(f.request("GET", "/api/admin/orders/"+o.ID, f.admin, nil).Body.String(), "private note") {
		t.Fatal("note missing")
	}
	for _, path := range []string{"/api/orders", "/api/orders/" + o.ID} {
		if strings.Contains(f.request("GET", path, f.customer, nil).Body.String(), "private note") {
			t.Fatal("private note leaked")
		}
	}
	o = f.action(o, false, map[string]any{"action": "request", "message": "想换一个颜色"})
	if o.Status != "pending" || o.ChangeRequest == "" {
		t.Fatal("request bypassed workflow")
	}
	o = f.action(o, true, map[string]any{"action": "resolve", "message": "已电话确认，改用米色"})
	if o.ChangeRequest != "" {
		t.Fatal("request not resolved")
	}
}
func (f *fixture) upload(token, purpose string, data []byte) *httptest.ResponseRecorder {
	f.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, _ := mw.CreateFormFile("file", "sample.png")
	part.Write(data)
	mw.Close()
	r := httptest.NewRequest("POST", "/api/media?purpose="+purpose, &body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.Header.Set("Authorization", "Bearer "+token)
	if token == f.admin {
		r.Header.Set(adminTokenHeader, f.adminGrant)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func TestImagePermissionsAndSignedAccess(t *testing.T) {
	f := setup(t)
	var b bytes.Buffer
	png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 12, 12)))
	if f.upload(f.customer, "case", b.Bytes()).Code != 403 {
		t.Fatal("customer uploaded a case")
	}
	if f.upload(f.customer, "consultation", []byte("not an image")).Code != 400 {
		t.Fatal("fake image accepted")
	}
	m := readResponse[domain.Media](t, f.upload(f.customer, "consultation", b.Bytes()), 201)
	if f.request("GET", "/api/media/"+m.ID+"/file", "", nil).Code != 403 {
		t.Fatal("unsigned private image exposed")
	}
	privatePath := strings.TrimPrefix(m.URL, "http://local")
	if w := f.request("GET", privatePath, "", nil); w.Code != 401 {
		t.Fatal("private image was readable without a session")
	}
	if w := f.request("GET", privatePath, f.customer, nil); w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || !bytes.Equal(w.Body.Bytes(), b.Bytes()) {
		t.Fatal("owner could not download private image")
	}
	if w := f.request("GET", privatePath, f.other, nil); w.Code != 404 {
		t.Fatal("another customer downloaded private image")
	}
	legacyLink := m
	legacyLink.Purpose = "case"
	if w := f.request("GET", strings.TrimPrefix(f.s.mediaURL(legacyLink), "http://local"), "", nil); w.Code != 403 {
		t.Fatal("old signature still served a private image")
	}
	if w := f.request("GET", privatePath, f.admin, nil); w.Code != 404 {
		t.Fatal("administrator downloaded an unassociated draft")
	}
	w := f.request("POST", "/api/orders", f.other, map[string]any{"name": "other", "phone": "13800000000", "village": "v", "requestKey": "bad-photo", "privacyAccepted": true, "mediaIds": []string{m.ID}})
	if w.Code != 403 {
		t.Fatal("another customer attached private photo")
	}
	order := readResponse[domain.Order](t, f.request("POST", "/api/orders", f.customer, map[string]any{"name": "owner", "phone": "13800000000", "village": "v", "requestKey": "with-photo", "privacyAccepted": true, "mediaIds": []string{m.ID}}), 200)
	detail := readResponse[domain.Order](t, f.request("GET", "/api/admin/orders/"+order.ID, f.admin, nil), 200)
	path := strings.TrimPrefix(detail.Images[0].ThumbnailURL, "http://local")
	if w := f.requestWithGrant("GET", path, f.admin, "", nil); w.Code != 423 {
		t.Fatal("admin could download private image while locked")
	}
	if w := f.request("GET", path+"unrelated", f.admin, nil); w.Code != 404 {
		t.Fatal("admin could download with an unrelated order")
	}
	if w := f.request("GET", path, f.admin, nil); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), b.Bytes()) {
		t.Fatal("unlocked admin could not download attached image")
	}
	public := readResponse[domain.Media](t, f.upload(f.admin, "case", b.Bytes()), 201)
	publicPath := strings.TrimPrefix(public.URL, "http://local")
	if good, tampered := f.request("GET", publicPath, "", nil), f.request("GET", publicPath+"0", "", nil); good.Code != 200 || tampered.Code != 403 {
		t.Fatal("public image signature behavior changed")
	}
}
func TestDraftPhotoLinksRequireOwnership(t *testing.T) {
	f := setup(t)
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 10, 10))); err != nil {
		t.Fatal(err)
	}
	photo := readResponse[domain.Media](t, f.upload(f.customer, "consultation", b.Bytes()), 201)
	path := "/api/media/consultation-draft?ids=" + photo.ID
	if w := f.request("GET", path, "", nil); w.Code != 401 {
		t.Fatalf("anonymous request got %d", w.Code)
	}
	for _, token := range []string{f.other, f.admin} {
		if photos := readResponse[[]domain.Media](t, f.request("GET", path, token, nil), 200); len(photos) != 0 {
			t.Fatal("issued a draft photo link to someone other than the owner")
		}
	}
	photos := readResponse[[]domain.Media](t, f.request("GET", path, f.customer, nil), 200)
	if len(photos) != 1 || photos[0].ID != photo.ID || photos[0].URL == "" {
		t.Fatal("owner could not restore their draft photo")
	}
}
func TestContentPublicationChecksAndVisibility(t *testing.T) {
	f := setup(t)
	body := domain.Content{Kind: "case", Title: "测试案例", Published: true, Category: "转角", Style: "蕾丝花边", Location: "南麻", Dimensions: ""}
	if f.request("PUT", "/api/admin/content/new", f.customer, body).Code != 403 {
		t.Fatal("customer published content")
	}
	if f.request("PUT", "/api/admin/content/new", f.admin, body).Code != 400 {
		t.Fatal("published without real image")
	}
	body.Published = false
	draft := readResponse[domain.Content](t, f.request("PUT", "/api/admin/content/new", f.admin, body), 200)
	if f.request("GET", "/api/content/"+draft.ID, "", nil).Code != 404 {
		t.Fatal("draft exposed")
	}
	var b bytes.Buffer
	png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 10, 10)))
	m := readResponse[domain.Media](t, f.upload(f.admin, "case", b.Bytes()), 201)
	body.MediaIDs = []string{m.ID}
	body.Published = true
	published := readResponse[domain.Content](t, f.request("PUT", "/api/admin/content/"+draft.ID, f.admin, body), 200)
	if f.request("GET", "/api/content/"+published.ID, "", nil).Code != 200 {
		t.Fatal("published case invisible")
	}
	got := readResponse[domain.Content](t, f.request("GET", "/api/content/"+published.ID, "", nil), 200)
	if got.Style != body.Style || got.Location != body.Location || got.Dimensions != "" {
		t.Fatal("case metadata was lost or an unknown measurement was invented")
	}
	additional := readResponse[domain.Media](t, f.upload(f.admin, "case", b.Bytes()), 201)
	body.BeforeMediaIDs = []string{additional.ID}
	readResponse[domain.Content](t, f.request("PUT", "/api/admin/content/"+published.ID, f.admin, body), 200)
	list := readResponse[[]domain.Content](t, f.request("GET", "/api/content?kind=case&view=cover&limit=1", "", nil), 200)
	if len(list) != 1 || len(list[0].Images) != 1 || list[0].Images[0].ID != m.ID || len(list[0].BeforeImages) != 0 {
		t.Fatalf("cover-only response did not keep the cover and skip before photos: %+v", list)
	}
	full := readResponse[domain.Content](t, f.request("GET", "/api/content/"+published.ID, "", nil), 200)
	if len(full.BeforeImages) != 1 || full.BeforeImages[0].ID != additional.ID {
		t.Fatal("detail lost the before photo")
	}
	if err := f.repo.DeleteMedia(context.Background(), additional.ID); err != nil {
		t.Fatal(err)
	}
	full = readResponse[domain.Content](t, f.request("GET", "/api/content/"+published.ID, "", nil), 200)
	if len(full.Images) != 1 || len(full.BeforeImages) != 0 {
		t.Fatal("a missing photo prevented the remaining content from displaying")
	}
	body.Location = strings.Repeat("村", 101)
	if f.request("PUT", "/api/admin/content/"+published.ID, f.admin, body).Code != 400 {
		t.Fatal("oversized case metadata accepted")
	}
}
func TestPausedBookingAndInvalidTransition(t *testing.T) {
	f := setup(t)
	o := f.create("state")
	if f.request("POST", "/api/admin/orders/"+o.ID+"/action", f.admin, map[string]any{"action": "status", "version": o.Version, "status": "making"}).Code != 400 {
		t.Fatal("skipped quote confirmation")
	}
	setting := domain.DefaultSettings()
	setting.BookingStatus = "paused"
	f.repo.PutSettings(context.Background(), setting)
	if f.request("POST", "/api/orders", f.customer, map[string]any{"name": "n", "phone": "13800000000", "village": "v", "requestKey": "paused", "privacyAccepted": true}).Code != 409 {
		t.Fatal("paused accepted order")
	}
}
func TestExpiredSession(t *testing.T) {
	f := setup(t)
	u := readResponse[domain.User](t, f.request("GET", "/api/me", f.customer, nil), 200)
	f.repo.PutSession(context.Background(), tokenHash("expired"), domain.Session{UserID: u.ID, ExpiresAt: time.Now().Add(-time.Minute)})
	if f.request("GET", "/api/me", "expired", nil).Code != 401 {
		t.Fatal("expired token accepted")
	}
}
