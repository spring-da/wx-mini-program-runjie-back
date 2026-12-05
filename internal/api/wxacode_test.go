package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"runjie-sofa-interface/internal/domain"
	"strings"
	"testing"
)

func TestWxacodeGenerationCachingAndTokenRefresh(t *testing.T) {
	f := setup(t)
	readResponse[map[string]string](t, f.request("GET", "/api/wxacode", "", nil), 503)

	f.s.Config.AppSecret = "test-wxacode-secret"
	if err := f.repo.PutContent(t.Context(), domain.Content{
		ID: "c_0123456789abcdef0123456789abcdef", Kind: "case", Title: "米白换新", Published: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.PutContent(t.Context(), domain.Content{
		ID: "c_draft", Kind: "case", Title: "未发布", Published: false,
	}); err != nil {
		t.Fatal(err)
	}

	readResponse[map[string]string](t, f.request("GET", "/api/wxacode?caseId=missing", "", nil), 404)
	readResponse[map[string]string](t, f.request("GET", "/api/wxacode?caseId=c_draft", "", nil), 404)

	pngData := pngBytes(t)
	tokenCalls := 0
	wxacodeCalls := 0
	expireNextToken := false
	seenPages := []string{}
	seenScenes := []string{}

	f.s.Client.Transport = wechatExchange(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.weixin.qq.com" || r.Method != http.MethodPost {
			t.Fatalf("unexpected destination: %s %s", r.Method, r.URL.String())
		}
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		switch r.URL.Path {
		case "/cgi-bin/stable_token":
			tokenCalls++
			tok := "tok-" + string(rune('0'+tokenCalls))
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"access_token":"` + tok + `","expires_in":7200}`)),
			}, nil
		case "/wxa/getwxacodeunlimit":
			wxacodeCalls++
			if expireNextToken {
				expireNextToken = false
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"errcode":40001,"errmsg":"invalid credential"}`)),
				}, nil
			}
			page, _ := payload["page"].(string)
			scene, _ := payload["scene"].(string)
			seenPages = append(seenPages, page)
			seenScenes = append(seenScenes, scene)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"image/png"}},
				Body:       io.NopCloser(bytes.NewReader(pngData)),
			}, nil
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
			return nil, nil
		}
	})

	// 1. Home wxacode request and cache hit on repeat call
	home1 := f.request("GET", "/api/wxacode", "", nil)
	if home1.Code != 200 || home1.Header().Get("Content-Type") != "image/png" || !bytes.Equal(home1.Body.Bytes(), pngData) {
		t.Fatalf("unexpected home wxacode response: code=%d ct=%q len=%d", home1.Code, home1.Header().Get("Content-Type"), home1.Body.Len())
	}
	home2 := f.request("GET", "/api/wxacode", "", nil)
	if home2.Code != 200 || wxacodeCalls != 1 {
		t.Fatalf("expected cache hit on second home wxacode request, calls=%d code=%d", wxacodeCalls, home2.Code)
	}
	if seenPages[0] != "pages/index/index" || seenScenes[0] != "home" {
		t.Fatalf("unexpected home wxacode target: page=%q scene=%q", seenPages[0], seenScenes[0])
	}

	// 2. 34-char case ID strips c_ to stay within WeChat's 32-char scene limit + handles expired token retry
	expireNextToken = true
	caseRes := f.request("GET", "/api/wxacode?caseId=c_0123456789abcdef0123456789abcdef", "", nil)
	if caseRes.Code != 200 || tokenCalls != 2 || wxacodeCalls != 3 {
		t.Fatalf("expected 40001 token refresh retry to succeed: code=%d tokens=%d calls=%d", caseRes.Code, tokenCalls, wxacodeCalls)
	}
	if seenPages[1] != "pages/detail/detail" || seenScenes[1] != "0123456789abcdef0123456789abcdef" || len(seenScenes[1]) != 32 {
		t.Fatalf("unexpected detail wxacode target: page=%q scene=%q", seenPages[1], seenScenes[1])
	}
}
