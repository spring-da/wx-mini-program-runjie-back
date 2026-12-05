package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"runjie-sofa-interface/internal/store"
	"strings"
	"time"
)

const (
	wxacodeCacheTTL   = 6 * time.Hour
	maxWxacodeCache   = 128
	maxWxacodeBytes   = 1 << 20
	wxAllowedSceneSet = "!#$&'()*+,/:;=?@-._~"
)

type cachedWxacode struct {
	contentType string
	data        []byte
	expiresAt   time.Time
}

func isHex32(s string) bool {
	if len(s) != 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func validWxScene(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			strings.IndexByte(wxAllowedSceneSet, c) >= 0 {
			continue
		}
		return false
	}
	return true
}

func wxacodeTarget(caseID string) (page, scene string) {
	if caseID == "" {
		return "pages/index/index", "home"
	}
	if strings.HasPrefix(caseID, "c_") && len(caseID) == 34 && isHex32(caseID[2:]) {
		return "pages/detail/detail", caseID[2:]
	}
	if validWxScene(caseID) {
		return "pages/detail/detail", caseID
	}
	return "pages/index/index", "home"
}

func (s *Server) cachedWxacode(key string, now time.Time) (cachedWxacode, bool) {
	s.wxacodeMu.Lock()
	defer s.wxacodeMu.Unlock()
	if s.wxacodeCache == nil {
		return cachedWxacode{}, false
	}
	entry, ok := s.wxacodeCache[key]
	if !ok {
		return cachedWxacode{}, false
	}
	if !entry.expiresAt.After(now) {
		delete(s.wxacodeCache, key)
		return cachedWxacode{}, false
	}
	return entry, true
}

func (s *Server) storeWxacode(key string, entry cachedWxacode, now time.Time) {
	s.wxacodeMu.Lock()
	defer s.wxacodeMu.Unlock()
	if s.wxacodeCache == nil {
		s.wxacodeCache = map[string]cachedWxacode{}
	}
	for k, existing := range s.wxacodeCache {
		if !existing.expiresAt.After(now) {
			delete(s.wxacodeCache, k)
		}
	}
	for len(s.wxacodeCache) >= maxWxacodeCache {
		var oldestKey string
		var oldestExpiry time.Time
		for k, existing := range s.wxacodeCache {
			if oldestKey == "" || existing.expiresAt.Before(oldestExpiry) {
				oldestKey = k
				oldestExpiry = existing.expiresAt
			}
		}
		if oldestKey == "" {
			break
		}
		delete(s.wxacodeCache, oldestKey)
	}
	s.wxacodeCache[key] = entry
}

func (s *Server) fetchWxacode(ctx context.Context, page, scene string) (cachedWxacode, error) {
	bodyBytes, err := json.Marshal(map[string]any{
		"scene":      scene,
		"page":       page,
		"check_path": false,
		"width":      280,
		"auto_color": false,
		"line_color": map[string]int{"r": 48, "g": 55, "b": 45},
		"is_hyaline": false,
	})
	if err != nil {
		return cachedWxacode{}, err
	}
	for attempt := range 2 {
		token, err := s.commentAccessToken(ctx)
		if err != nil {
			return cachedWxacode{}, apiError{502, "小程序码生成暂时不可用"}
		}
		endpoint := "https://api.weixin.qq.com/wxa/getwxacodeunlimit?access_token=" + url.QueryEscape(token)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
		if err != nil {
			return cachedWxacode{}, err
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := s.Client.Do(req)
		if err != nil {
			return cachedWxacode{}, apiError{502, "小程序码生成暂时不可用"}
		}
		raw, readErr := io.ReadAll(io.LimitReader(res.Body, maxWxacodeBytes+1))
		res.Body.Close()
		if readErr != nil || res.StatusCode != http.StatusOK || len(raw) == 0 || len(raw) > maxWxacodeBytes {
			return cachedWxacode{}, apiError{502, "小程序码生成暂时不可用"}
		}
		contentType := strings.ToLower(res.Header.Get("Content-Type"))
		if strings.Contains(contentType, "json") || raw[0] == '{' {
			var wechatErr struct {
				ErrCode int `json:"errcode"`
			}
			_ = json.Unmarshal(raw, &wechatErr)
			if (wechatErr.ErrCode == 40001 || wechatErr.ErrCode == 42001) && attempt == 0 {
				s.wechatTokenMu.Lock()
				if s.wechatToken == token {
					s.wechatToken = ""
				}
				s.wechatTokenMu.Unlock()
				continue
			}
			slog.Warn("wechat wxacode rejected", "errcode", wechatErr.ErrCode, "page", page)
			return cachedWxacode{}, apiError{502, "小程序码生成暂时不可用"}
		}
		detected := http.DetectContentType(raw)
		if detected != "image/png" && detected != "image/jpeg" {
			return cachedWxacode{}, apiError{502, "小程序码生成暂时不可用"}
		}
		return cachedWxacode{
			contentType: detected,
			data:        raw,
			expiresAt:   time.Now().Add(wxacodeCacheTTL),
		}, nil
	}
	return cachedWxacode{}, apiError{502, "小程序码生成暂时不可用"}
}

func (s *Server) wxacode(w http.ResponseWriter, r *http.Request) error {
	if !s.limits.allow("wxacode:"+s.clientIP(r), 30, time.Minute) {
		return apiError{429, "操作较频繁，请稍后再试"}
	}
	caseID := strings.TrimSpace(r.URL.Query().Get("caseId"))
	if caseID != "" {
		if s.hiddenFixture(caseID) {
			return store.ErrNotFound
		}
		c, err := s.Repo.Content(r.Context(), caseID)
		if err != nil {
			return err
		}
		if c.Kind != "case" || !c.Published {
			return store.ErrNotFound
		}
	}
	if s.Config.AppID == "" || s.Config.AppSecret == "" {
		return apiError{503, "小程序码服务暂未配置"}
	}
	page, scene := wxacodeTarget(caseID)
	cacheKey := page + "|" + scene
	now := time.Now()
	if cached, ok := s.cachedWxacode(cacheKey, now); ok {
		w.Header().Set("Content-Type", cached.contentType)
		w.Header().Set("Cache-Control", "public, max-age=3600")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(cached.data)
		return nil
	}
	if !tryAcquire(s.limits.downloads) {
		return apiError{429, "小程序码请求较多，请稍后再试"}
	}
	defer release(s.limits.downloads)

	entry, err := s.fetchWxacode(r.Context(), page, scene)
	if err != nil {
		return err
	}
	s.storeWxacode(cacheKey, entry, now)
	w.Header().Set("Content-Type", entry.contentType)
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(entry.data)
	return nil
}
