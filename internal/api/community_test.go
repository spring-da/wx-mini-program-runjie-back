package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"runjie-sofa-interface/internal/domain"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func communityCase(t *testing.T, f *fixture, id string) {
	t.Helper()
	if err := f.repo.PutContent(t.Context(), domain.Content{ID: id, Kind: "case", Title: "测试案例", Published: true}); err != nil {
		t.Fatal(err)
	}
}

func TestCaseReactionsAndFavorites(t *testing.T) {
	f := setup(t)
	communityCase(t, f, "case-social")
	path := "/api/cases/case-social/reaction"
	readResponse[map[string]string](t, f.request("PUT", path, "", map[string]any{"kind": "like", "active": true}), 401)
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := f.request("PUT", path, f.customer, map[string]any{"kind": "like", "active": true})
			if w.Code != 200 {
				t.Errorf("concurrent like failed: %d", w.Code)
			}
		}()
	}
	wg.Wait()
	a := readResponse[domain.CaseActivity](t, f.request("PUT", path, f.customer, map[string]any{"kind": "favorite", "active": true}), 200)
	if !a.Liked || !a.Favorited || a.LikeCount != 1 || a.FavoriteCount != 1 {
		t.Fatalf("non-idempotent reactions: %+v", a)
	}
	saved := readResponse[listResult[domain.Content]](t, f.request("GET", "/api/favorites?limit=12", f.customer, nil), 200)
	if len(saved.Items) != 1 || saved.Items[0].ID != "case-social" {
		t.Fatalf("missing saved case: %+v", saved)
	}
	other := readResponse[listResult[domain.Content]](t, f.request("GET", "/api/favorites", f.other, nil), 200)
	if len(other.Items) != 0 {
		t.Fatal("favorites leaked across accounts")
	}
	a = readResponse[domain.CaseActivity](t, f.request("PUT", path, f.customer, map[string]any{"kind": "like", "active": false}), 200)
	if a.LikeCount != 0 || !a.Favorited {
		t.Fatalf("unlike changed favorites: %+v", a)
	}
	c, _ := f.repo.Content(t.Context(), "case-social")
	c.Published = false
	f.repo.PutContent(t.Context(), c)
	readResponse[map[string]string](t, f.request("PUT", path, f.customer, map[string]any{"kind": "like", "active": true}), 404)
	saved = readResponse[listResult[domain.Content]](t, f.request("GET", "/api/favorites", f.customer, nil), 200)
	if len(saved.Items) != 0 {
		t.Fatal("unpublished case remained public in favorites")
	}
}

func TestPublicCaseListRanksByUncappedLikesBeforePaging(t *testing.T) {
	f := setup(t)
	for id, order := range map[string]int{"pin-new": -20, "pin-old": -10, "zero": 0, "popular": 10, "most": 20} {
		c := domain.Content{ID: id, Kind: "case", Category: "转角", Published: true, Sort: order}
		if err := f.repo.PutContent(t.Context(), c); err != nil {
			t.Fatal(err)
		}
	}
	for id, count := range map[string]int{"pin-old": 1, "popular": 1000, "most": 1001} {
		for i := range count {
			if err := f.repo.SetCaseReaction(t.Context(), id, strconv.Itoa(i), "like", true); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := f.repo.SetCaseReaction(t.Context(), "zero", "0", "favorite", true); err != nil {
		t.Fatal(err)
	}

	path := "/api/content?kind=case&view=cover&paged=1&limit=3&category=转角"
	first := readResponse[listResult[domain.Content]](t, f.request("GET", path, "", nil), 200)
	second := readResponse[listResult[domain.Content]](t, f.request("GET", path+"&offset=3", "", nil), 200)
	if !first.HasMore || second.HasMore || len(first.Items) != 3 || len(second.Items) != 2 {
		t.Fatalf("unexpected pages: %+v %+v", first, second)
	}
	wantIDs := []string{"pin-new", "pin-old", "most", "popular", "zero"}
	wantLikes := []int{0, 1, 1001, 1000, 0}
	for i, item := range append(first.Items, second.Items...) {
		if item.ID != wantIDs[i] || item.LikeCount == nil || *item.LikeCount != wantLikes[i] {
			t.Fatalf("unexpected case at position %d: %+v", i, item)
		}
	}

	// An unlike restores the original display order for tied cases.
	if err := f.repo.SetCaseReaction(t.Context(), "most", "0", "like", false); err != nil {
		t.Fatal(err)
	}
	tied := readResponse[[]domain.Content](t, f.request("GET", "/api/content?kind=case&offset=2", "", nil), 200)
	if len(tied) != 3 || tied[0].ID != "popular" || tied[1].ID != "most" || tied[1].LikeCount == nil || *tied[1].LikeCount != 1000 {
		t.Fatalf("unexpected order after unlike: %+v", tied)
	}
	admin := readResponse[[]domain.Content](t, f.request("GET", "/api/admin/content?kind=case&offset=2", f.admin, nil), 200)
	if len(admin) != 3 || admin[0].ID != "zero" || admin[0].LikeCount != nil {
		t.Fatalf("management order changed: %+v", admin)
	}
}

func TestCaseCommentRetryReplyDeletionAndPrivacy(t *testing.T) {
	f := setup(t)
	communityCase(t, f, "case-discuss")
	communityCase(t, f, "case-other")
	path := "/api/cases/case-discuss/comments"
	payload := map[string]any{"text": "请问转角沙发也能做吗？", "requestKey": "comment-retry-key"}
	readResponse[map[string]string](t, f.request("POST", path, "", payload), 401)
	comment := readResponse[domain.CaseComment](t, f.request("POST", path, f.customer, payload), 201)
	retry := readResponse[domain.CaseComment](t, f.request("POST", path, f.customer, payload), 200)
	if retry.ID != comment.ID || !comment.Mine {
		t.Fatal("retry duplicated comment")
	}
	readResponse[map[string]string](t, f.request("POST", path, f.customer, map[string]any{
		"text": "不同的内容", "requestKey": "comment-retry-key",
	}), 409)
	readResponse[map[string]string](t, f.request("POST", path, f.customer, map[string]any{
		"text": "不能伪装店主", "author": "闰姐", "requestKey": "spoof-author-key",
	}), 400)
	reply := readResponse[domain.CaseComment](t, f.request("POST", path, f.admin, map[string]any{
		"text": "可以的，具体尺寸可以私下咨询。", "parentId": comment.ID, "requestKey": "merchant-reply-key",
	}), 201)
	if !reply.Merchant || reply.Author != "闰姐" {
		t.Fatalf("merchant label: %+v", reply)
	}
	readResponse[map[string]string](t, f.request("POST", "/api/cases/case-other/comments", f.other, map[string]any{
		"text": "跨案例回复", "parentId": comment.ID, "requestKey": "cross-case-reply",
	}), 404)
	public := f.request("GET", "/api/cases/case-discuss/community?limit=1", "", nil)
	body := public.Body.String()
	if strings.Contains(body, "userId") || strings.Contains(body, "requestKey") || strings.Contains(body, "openid") {
		t.Fatal("public comment exposed identity metadata")
	}
	var page struct {
		Items    []domain.CaseComment
		HasMore  bool
		Activity domain.CaseActivity
	}
	if err := json.Unmarshal(public.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if !page.HasMore || page.Activity.CommentCount != 2 {
		t.Fatalf("comment pagination: %+v", page)
	}
	all := f.request("GET", "/api/cases/case-discuss/community?limit=10", f.customer, nil)
	json.Unmarshal(all.Body.Bytes(), &page)
	for _, item := range page.Items {
		if item.ID == reply.ID && item.ReplyTo != comment.Author {
			t.Fatal("reply lost its target label")
		}
		if item.ID == comment.ID && !item.Mine {
			t.Fatal("author cannot manage their own comment")
		}
	}
	readResponse[map[string]string](t, f.request("DELETE", path+"/"+comment.ID, f.other, nil), 404)
	readResponse[map[string]string](t, f.requestWithGrant("DELETE", "/api/admin/cases/case-discuss/comments/"+comment.ID, f.admin, "", nil), 423)
	readResponse[map[string]bool](t, f.request("DELETE", path+"/"+comment.ID, f.customer, nil), 200)
	deletedRetry := readResponse[domain.CaseComment](t, f.request("POST", path, f.customer, payload), 200)
	if !deletedRetry.Deleted || deletedRetry.Text == "请问转角沙发也能做吗？" {
		t.Fatal("retry resurrected a deleted comment")
	}
	readResponse[map[string]bool](t, f.request("DELETE", "/api/admin/cases/case-discuss/comments/"+reply.ID, f.admin, nil), 200)
	a, _ := f.repo.CaseActivity(t.Context(), "case-discuss", "")
	if a.CommentCount != 0 {
		t.Fatal("deletion did not change count")
	}
	readResponse[map[string]string](t, f.request("POST", path, f.customer, map[string]any{"text": " ", "requestKey": "empty-comment-key"}), 400)
	readResponse[map[string]string](t, f.request("POST", path, f.customer, map[string]any{"text": strings.Repeat("字", 501), "requestKey": "long-comment-key"}), 400)
}

func TestCommentSecurityAndTokenCache(t *testing.T) {
	f := setup(t)
	f.s.Config.Env = "production"
	f.s.Config.AppSecret = "test-secret"
	communityCase(t, f, "case-check")
	tokenCalls := 0
	suggestion := "pass"
	f.s.Client.Transport = wechatExchange(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.weixin.qq.com" || r.Method != "POST" {
			t.Fatalf("unexpected moderation destination: %s", r.URL.Host)
		}
		var payload map[string]any
		json.NewDecoder(r.Body).Decode(&payload)
		response := ""
		switch r.URL.Path {
		case "/cgi-bin/stable_token":
			tokenCalls++
			if payload["secret"] != "test-secret" {
				t.Fatal("missing server-side secret")
			}
			response = `{"access_token":"test-token","expires_in":7200}`
		case "/wxa/msg_sec_check":
			if suggestion == "offline" {
				return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader("{}"))}, nil
			}
			if payload["version"] != float64(2) || payload["scene"] != float64(2) || payload["openid"] == "" {
				t.Fatal("missing moderation context")
			}
			response = `{"errcode":0,"result":{"suggest":"` + suggestion + `"}}`
		default:
			t.Fatal("unexpected check endpoint")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response))}, nil
	})
	route := "/api/cases/case-check/comments"
	readResponse[domain.CaseComment](t, f.request("POST", route, f.customer, map[string]any{"text": "很喜欢这个颜色", "requestKey": "security-pass-key"}), 201)
	suggestion = "risky"
	readResponse[map[string]string](t, f.request("POST", route, f.customer, map[string]any{"text": "审核拒绝示例", "requestKey": "security-risk-key"}), 400)
	if tokenCalls != 1 {
		t.Fatal("access token was not cached")
	}
	a, _ := f.repo.CaseActivity(context.Background(), "case-check", "")
	if a.CommentCount != 1 {
		t.Fatal("rejected text was published")
	}
	suggestion = "offline"
	readResponse[map[string]string](t, f.request("POST", route, f.customer, map[string]any{"text": "检查服务暂不可用", "requestKey": "security-offline-key"}), 503)
	f.s.wechatTokenExpiry = time.Now().Add(-time.Minute)
	suggestion = ""
	readResponse[map[string]string](t, f.request("POST", route, f.customer, map[string]any{"text": "缺少检查结论", "requestKey": "security-empty-key"}), 400)
}
