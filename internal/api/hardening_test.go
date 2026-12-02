package api

import (
	"bytes"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"runjie-sofa-interface/internal/domain"
	"strconv"
	"testing"
	"time"
)

func TestClientIPTrustsOnlyConfiguredProxy(t *testing.T) {
	f := setup(t)
	f.s.Config.TrustedProxyCIDRs = []netip.Prefix{netip.MustParsePrefix("192.0.2.1/32")}
	r := httptest.NewRequest("GET", "/api/settings", nil)
	r.Header.Set("X-Real-IP", "203.0.113.7")
	r.RemoteAddr = "192.0.2.2:1234"
	if got := f.s.clientIP(r); got != "192.0.2.2" {
		t.Fatalf("trusted direct client header: %s", got)
	}
	r.RemoteAddr = "192.0.2.1:1234"
	if got := f.s.clientIP(r); got != "203.0.113.7" {
		t.Fatalf("trusted proxy lost user IP: %s", got)
	}
	r.Header.Add("X-Real-IP", "203.0.113.8")
	if got := f.s.clientIP(r); got != "192.0.2.1" {
		t.Fatalf("accepted ambiguous proxy header: %s", got)
	}
}

func TestAPIRateLimitsSeparateReadsFromWrites(t *testing.T) {
	f := setup(t)
	request := func(method, path, addr string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		r.RemoteAddr = addr
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: got %d, want %d", method, path, w.Code, want)
		}
		return w
	}

	const sharedIP = "198.51.100.10:4567"
	for range 1199 {
		request(http.MethodGet, "/api/settings", sharedIP, http.StatusOK)
	}
	request(http.MethodHead, "/api/settings", sharedIP, http.StatusOK)
	limited := request(http.MethodGet, "/api/settings", sharedIP, http.StatusTooManyRequests)
	if limited.Header().Get("Retry-After") != "2" {
		t.Fatal("rate limit response is missing the retry hint")
	}

	for range 240 {
		request(http.MethodPost, "/api/orders", sharedIP, http.StatusUnauthorized)
	}
	request(http.MethodPost, "/api/orders", sharedIP, http.StatusTooManyRequests)
	request(http.MethodGet, "/api/settings", "198.51.100.11:4567", http.StatusOK)
}

func TestRequestLimitsBoundEntriesAndUploadConcurrency(t *testing.T) {
	limits := newRequestLimits()
	now := time.Now()
	for i := range maxRateEntries {
		if !limits.allowAt(strconv.Itoa(i), 1, time.Minute, now) {
			t.Fatal("rate table rejected available capacity")
		}
	}
	if limits.allowAt("new", 1, time.Minute, now) || len(limits.windows) != maxRateEntries {
		t.Fatal("rate table grew past its cap")
	}
	if !limits.allowAt("new", 1, time.Minute, now.Add(time.Minute)) || len(limits.windows) != 1 {
		t.Fatal("expired keys did not release capacity")
	}
	if !limits.startUpload("a") || limits.startUpload("a") || !limits.startUpload("b") || limits.startUpload("c") {
		t.Fatal("upload concurrency exceeded the account or global limit")
	}
	limits.finishUpload("a")
	if !limits.startUpload("c") {
		t.Fatal("upload slot was not released")
	}
}

func TestConsultationQuotaAndRequestBodyLimit(t *testing.T) {
	f := setup(t)
	user := readResponse[domain.User](t, f.request("GET", "/api/me", f.customer, nil), 200)
	var imageFile bytes.Buffer
	if err := png.Encode(&imageFile, image.NewRGBA(image.Rect(0, 0, 20, 20))); err != nil {
		t.Fatal(err)
	}
	if got := f.upload(f.customer, "consultation", bytes.Repeat([]byte{'x'}, maxUploadBytes+1)); got.Code != 413 {
		t.Fatalf("oversize upload: %d", got.Code)
	}
	for i := range 30 {
		media := domain.Media{
			ID: "test-upload-" + strconv.Itoa(i), OwnerID: user.ID,
			Purpose: "consultation", CreatedAt: time.Now(),
		}
		if err := f.repo.PutMedia(t.Context(), media); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.upload(f.customer, "consultation", imageFile.Bytes()); got.Code != 429 {
		t.Fatalf("full rolling quota: %d", got.Code)
	}
	if got := f.upload(f.other, "consultation", imageFile.Bytes()); got.Code != 201 {
		t.Fatalf("another account should have an independent quota: %d", got.Code)
	}
}

func TestOrderPaginationAndSummary(t *testing.T) {
	f := setup(t)
	user := readResponse[domain.User](t, f.request("GET", "/api/me", f.customer, nil), 200)
	old, err := f.repo.CreateOrder(t.Context(), domain.Order{
		ID: "o_older", UserID: user.ID, RequestKey: "old-page", Status: "pending",
		Version: 1, CreatedAt: time.Now().Add(-time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	recent := f.create("recent-page")
	recent = f.action(recent, true, map[string]any{"action": "reply", "message": "第一次回复"})
	f.action(recent, true, map[string]any{"action": "reply", "message": "最新回复"})
	page := readResponse[[]domain.Order](t, f.request("GET", "/api/orders?view=summary&limit=1", f.customer, nil), 200)
	if len(page) != 1 || page[0].ID != recent.ID || len(page[0].Replies) != 1 ||
		page[0].Replies[0].Text != "最新回复" || len(page[0].Events) != 0 {
		t.Fatalf("incorrect summary: %+v", page)
	}
	page = readResponse[[]domain.Order](t, f.request("GET", "/api/orders?limit=1&offset=1", f.customer, nil), 200)
	if len(page) != 1 || page[0].ID != old.ID {
		t.Fatalf("incorrect next page: %+v", page)
	}
	if got := f.request("GET", "/api/orders?limit=51", f.customer, nil); got.Code != 400 {
		t.Fatalf("unbounded list accepted: %d", got.Code)
	}
	paged := readResponse[listResult[domain.Order]](t, f.request("GET", "/api/orders?view=summary&paged=1&limit=1", f.customer, nil), 200)
	if len(paged.Items) != 1 || !paged.HasMore || paged.Items[0].ID != recent.ID {
		t.Fatalf("incorrect first page: %+v", paged)
	}
	paged = readResponse[listResult[domain.Order]](t, f.request("GET", "/api/orders?view=summary&paged=1&limit=1&offset=1", f.customer, nil), 200)
	if len(paged.Items) != 1 || paged.HasMore || paged.Items[0].ID != old.ID {
		t.Fatalf("incorrect final page: %+v", paged)
	}
	empty := readResponse[listResult[domain.Order]](t, f.request("GET", "/api/orders?paged=1", f.other, nil), 200)
	if empty.Items == nil || len(empty.Items) != 0 {
		t.Fatalf("expected a private empty page: %+v", empty)
	}
	result := readResponse[listResult[domain.Order]](t, f.request("GET", "/api/admin/orders?paged=1&view=summary&followUp=follow-up&q=o_older", f.admin, nil), 200)
	if len(result.Items) != 1 || result.Items[0].ID != old.ID || result.HasMore {
		t.Fatalf("incorrect filtered follow-up page: %+v", result)
	}
	count := readResponse[map[string]int](t, f.request("GET", "/api/admin/orders?view=pending-count", f.admin, nil), 200)
	if count["pendingCount"] != 1 {
		t.Fatalf("wrong pending count: %+v", count)
	}
}

func TestContentSearchAndFacetsBeforePagination(t *testing.T) {
	f := setup(t)
	for i := range 125 {
		item := domain.Content{
			ID: "c_case_" + strconv.Itoa(i), Kind: "case", Title: "米色案例 " + strconv.Itoa(i),
			Category: "转角", Style: "简约素色", Sort: i, Published: true,
		}
		if i == 124 {
			item.Style = "复古花纹"
		}
		if err := f.repo.PutContent(t.Context(), item); err != nil {
			t.Fatal(err)
		}
	}
	first := readResponse[listResult[domain.Content]](t, f.request("GET", "/api/content?kind=case&view=cover&paged=1&limit=12&facets=1", "", nil), 200)
	if len(first.Items) != 12 || !first.HasMore || len(first.Styles) != 2 {
		t.Fatalf("first page or complete style list is incorrect: %d %+v", len(first.Items), first.Styles)
	}
	query := url.Values{"kind": {"case"}, "paged": {"1"}, "limit": {"12"}, "q": {"米色 124"}, "style": {"复古花纹"}, "category": {"转角"}}
	matched := readResponse[listResult[domain.Content]](t, f.request("GET", "/api/content?"+query.Encode(), "", nil), 200)
	if len(matched.Items) != 1 || matched.Items[0].ID != "c_case_124" || matched.HasMore {
		t.Fatalf("search did not reach a later case: %+v", matched)
	}
}
