package api

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"runjie-sofa-interface/internal/config"
	"runjie-sofa-interface/internal/domain"
	"runjie-sofa-interface/internal/storage"
	"runjie-sofa-interface/internal/store"
	"strings"
	"sync"
	"time"
)

type Server struct {
	Repo              store.Repository
	Storage           storage.Storage
	Config            config.Config
	Client            *http.Client
	NotifyClient      *http.Client
	notifySlots       chan struct{}
	signingKey        []byte
	limits            requestLimits
	wechatTokenMu     sync.Mutex
	wechatToken       string
	wechatTokenExpiry time.Time
	wxacodeMu         sync.Mutex
	wxacodeCache      map[string]cachedWxacode
}
type apiError struct {
	status  int
	message string
}

func (e apiError) Error() string { return e.message }
func bad(m string) error         { return apiError{400, m} }

type handler func(http.ResponseWriter, *http.Request) error

func New(c config.Config, r store.Repository, b storage.Storage) *Server {
	k := []byte(c.MediaKey)
	if len(k) < 32 {
		k = make([]byte, 32)
		_, _ = rand.Read(k)
	}
	return &Server{
		Repo:         r,
		Storage:      b,
		Config:       c,
		Client:       &http.Client{Timeout: 7 * time.Second},
		NotifyClient: &http.Client{Timeout: 5 * time.Second},
		notifySlots:  make(chan struct{}, 8),
		signingKey:   k,
		limits:       newRequestLimits(),
		wxacodeCache: map[string]cachedWxacode{},
	}
}
func (s *Server) Handler() http.Handler {
	m := http.NewServeMux()
	routes := map[string]handler{
		"GET /healthz": func(w http.ResponseWriter, r *http.Request) error {
			write(w, 200, map[string]string{"status": "ok"})
			return nil
		},
		"GET /readyz":       s.ready,
		"GET /api/settings": s.settings, "GET /api/wxacode": s.wxacode, "POST /api/auth/wechat": s.login, "POST /api/auth/development": s.devLogin, "GET /api/me": s.me,
		"GET /api/content": s.contents, "GET /api/content/{id}": s.content, "POST /api/orders": s.createOrder, "GET /api/orders": s.orders, "GET /api/orders/{id}": s.order, "POST /api/orders/{id}/action": s.orderAction,
		"POST /api/media": s.upload, "GET /api/media/{id}/file": s.mediaFile, "GET /api/media/{id}/private": s.privateMediaFile, "GET /api/media/consultation-draft": s.consultationDraftMedia,
		"GET /api/admin/content": s.adminContents, "PUT /api/admin/content/{id}": s.saveContent,
		"GET /api/admin/overview":                         s.adminOverview,
		"POST /api/admin/content/{id}/pin":                s.pinContent,
		"GET /api/admin/orders": s.adminOrders, "GET /api/admin/orders/{id}": s.adminOrder, "POST /api/admin/orders/{id}/action": s.adminOrderAction,
		"PUT /api/admin/settings":                         s.saveSettings,
		"POST /api/admin/notify/test":                     s.testNotify,
		"GET /api/admin/session":                          s.adminSession,
		"POST /api/admin/session":                         s.unlockAdmin,
		"POST /api/admin/session/lock":                    s.lockAdmin,
		"GET /api/admin/content/{id}":                     s.adminContent,
		"DELETE /api/admin/content/{id}":                  s.deleteCase,
		"GET /api/home-carousel":                          s.publicCarousel,
		"GET /api/admin/home-carousel":                    s.adminCarousel,
		"PUT /api/admin/home-carousel":                    s.saveCarousel,
		"GET /api/cases/{id}/community":                   s.community,
		"PUT /api/cases/{id}/reaction":                    s.setReaction,
		"POST /api/cases/{id}/comments":                   s.createComment,
		"DELETE /api/cases/{id}/comments/{comment}":       s.deleteComment,
		"GET /api/admin/comments":                         s.adminComments,
		"POST /api/admin/cases/{id}/comments":             s.adminReplyComment,
		"DELETE /api/admin/cases/{id}/comments/{comment}": s.moderateComment,
		"GET /api/admin/moderation":                       s.adminModeration,
		"POST /api/admin/users/{id}/block":                s.adminBlockUser,
		"GET /api/admin/users/{id}/evidence":              s.adminUserEvidence,
		"GET /api/favorites":                              s.favorites,
	}
	for pattern, h := range routes {
		m.HandleFunc(pattern, s.wrap(h))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		defer func() {
			if v := recover(); v != nil {
				slog.Error("request panic", "error", v)
				write(w, 500, map[string]string{"error": "服务暂时不可用，请稍后重试"})
			}
		}()
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			m.ServeHTTP(w, r)
			return
		}
		ratePrefix, requestsPerMinute := "api-write:", 240
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			ratePrefix, requestsPerMinute = "api-read:", 1200
		}
		if !s.limits.allow(ratePrefix+s.clientIP(r), requestsPerMinute, time.Minute) || !tryAcquire(s.limits.requests) {
			w.Header().Set("Retry-After", "2")
			write(w, 429, map[string]string{"error": "操作较频繁，请稍后再试"})
			return
		}
		defer release(s.limits.requests)
		timeout := 8 * time.Second
		if (r.Method == http.MethodPost && r.URL.Path == "/api/media") || strings.HasSuffix(r.URL.Path, "/private") ||
			(strings.HasSuffix(r.URL.Path, "/file") && r.URL.Query().Get("variant") == mediaPreviewVariant) {
			timeout = 30 * time.Second
		} else if r.URL.Path == "/api/wxacode" {
			timeout = 15 * time.Second
		}
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		m.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) error {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.Repo.Ready(ctx); err != nil {
		return apiError{503, "服务尚未就绪"}
	}
	write(w, 200, map[string]string{"status": "ready"})
	return nil
}
func (s *Server) wrap(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if e := h(w, r); e != nil {
			var a apiError
			switch {
			case errors.As(e, &a):
				if a.status == http.StatusTooManyRequests {
					w.Header().Set("Retry-After", "2")
				}
				write(w, a.status, map[string]string{"error": a.message})
			case errors.Is(e, store.ErrNotFound):
				write(w, 404, map[string]string{"error": "记录不存在或无权查看"})
			case errors.Is(e, store.ErrConflict):
				write(w, 409, map[string]string{"error": "记录已更新，请刷新后重试"})
			case errors.Is(e, context.DeadlineExceeded):
				write(w, 504, map[string]string{"error": "服务响应超时，请稍后再试"})
			default:
				slog.Error("request failed", "path", r.URL.Path, "error", e)
				write(w, 500, map[string]string{"error": "服务暂时不可用，请稍后重试"})
			}
		}
	}
}
func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if e := d.Decode(v); e != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(e, &tooLarge) {
			return apiError{413, "请求内容过大"}
		}
		return bad("提交的数据格式有误")
	}
	if err := d.Decode(&struct{}{}); err != io.EOF {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return apiError{413, "请求内容过大"}
		}
		return bad("请求只能包含一条数据")
	}
	return nil
}
func newID(prefix string) string {
	b := make([]byte, 16)
	if _, e := rand.Read(b); e != nil {
		panic(e)
	}
	return prefix + hex.EncodeToString(b)
}
func tokenHash(t string) string { h := sha256.Sum256([]byte(t)); return hex.EncodeToString(h[:]) }
func bearerToken(r *http.Request) string {
	if token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		return token
	}
	return ""
}

const developmentTokenPrefix = "dev_"

func (s *Server) developmentLoginEnabled() bool {
	return s.Config.Env == "development" && s.Config.DevLogin
}

func (s *Server) user(r *http.Request) (domain.User, error) {
	t := bearerToken(r)
	identifier := t
	if suffix, dev := strings.CutPrefix(t, developmentTokenPrefix); dev {
		if !s.developmentLoginEnabled() {
			return domain.User{}, apiError{401, "登录状态已过期，请重试"}
		}
		identifier = suffix
	}
	if len(identifier) != 32 {
		return domain.User{}, apiError{401, "登录状态已过期，请重试"}
	}
	if _, err := hex.DecodeString(identifier); err != nil {
		return domain.User{}, apiError{401, "登录状态已过期，请重试"}
	}
	session, e := s.Repo.Session(r.Context(), tokenHash(t))
	if e != nil || !session.ExpiresAt.After(time.Now()) {
		if e != nil && !errors.Is(e, store.ErrNotFound) {
			return domain.User{}, e
		}
		return domain.User{}, apiError{401, "登录状态已过期，请重试"}
	}
	return s.Repo.User(r.Context(), session.UserID)
}
func (s *Server) admin(r *http.Request) (domain.User, error) {
	u, e := s.user(r)
	if e != nil {
		return u, e
	}
	return u, s.checkAdminGrant(r, u)
}
func (s *Server) issue(w http.ResponseWriter, r *http.Request, open, union string, dev bool) error {
	u, e := s.Repo.Login(r.Context(), domain.User{ID: newID("u_"), AppID: s.Config.AppID, OpenID: open, UnionID: union, Role: "customer", CreatedAt: time.Now()})
	if e != nil {
		return e
	}
	if dev {
		for _, id := range s.Config.DevAdmins {
			if id != "" && id == open {
				if e = s.Repo.SetRole(r.Context(), u.ID, "admin"); e != nil {
					return e
				}
				u.Role = "admin"
			}
		}
	}
	prefix := ""
	if dev {
		prefix = developmentTokenPrefix
	}
	token := newID(prefix)
	expiry := time.Now().Add(7 * 24 * time.Hour)
	if e = s.Repo.PutSession(r.Context(), tokenHash(token), domain.Session{UserID: u.ID, ExpiresAt: expiry}); e != nil {
		return e
	}
	write(w, 200, map[string]any{"token": token, "user": u, "expiresAt": expiry})
	return nil
}
func (s *Server) login(w http.ResponseWriter, r *http.Request) error {
	if !s.limits.allow("login:"+s.clientIP(r), 30, time.Minute) {
		return apiError{429, "操作较频繁，请稍后再试"}
	}
	var v struct {
		Code string `json:"code"`
	}
	if e := decode(w, r, &v); e != nil {
		return e
	}
	if v.Code == "" || len(v.Code) > 256 {
		return bad("缺少微信登录凭证")
	}
	if s.Config.AppID == "" || s.Config.AppSecret == "" {
		return apiError{503, "微信登录尚未配置，请联系维护者"}
	}
	if !tryAcquire(s.limits.logins) {
		return apiError{429, "登录请求较多，请稍后再试"}
	}
	defer release(s.limits.logins)
	query := url.Values{"appid": {s.Config.AppID}, "secret": {s.Config.AppSecret}, "js_code": {v.Code}, "grant_type": {"authorization_code"}}
	req, e := http.NewRequestWithContext(r.Context(), "GET", "https://api.weixin.qq.com/sns/jscode2session?"+query.Encode(), nil)
	if e != nil {
		return e
	}
	res, e := s.Client.Do(req)
	if e != nil {
		return apiError{502, "微信登录暂时不可用，请重试"}
	}
	defer res.Body.Close()
	var result struct {
		OpenID  string `json:"openid"`
		UnionID string `json:"unionid"`
		Error   int    `json:"errcode"`
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 8192)).Decode(&result) != nil || result.Error != 0 || result.OpenID == "" {
		return apiError{401, "微信登录失败，请重试"}
	}
	return s.issue(w, r, result.OpenID, result.UnionID, false)
}
func (s *Server) devLogin(w http.ResponseWriter, r *http.Request) error {
	if !s.developmentLoginEnabled() {
		return store.ErrNotFound
	}
	if !s.limits.allow("dev-login:"+s.clientIP(r), 120, time.Minute) {
		return apiError{429, "操作较频繁，请稍后再试"}
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Dev-Key")), []byte(s.Config.DevKey)) != 1 {
		return apiError{403, "本地调试密钥不匹配"}
	}
	var v struct {
		Identity string `json:"identity"`
	}
	if e := decode(w, r, &v); e != nil {
		return e
	}
	if !strings.HasPrefix(v.Identity, "dev-") || len(v.Identity) > 80 {
		return bad("无效的调试身份")
	}
	return s.issue(w, r, v.Identity, "", true)
}
func (s *Server) me(w http.ResponseWriter, r *http.Request) error {
	u, e := s.user(r)
	if e != nil {
		return e
	}
	write(w, 200, u)
	return nil
}

const fixtureShopPhone = "19999999999"

func (s *Server) hydrateSettings(ctx context.Context, v domain.Settings) (domain.Settings, error) {
	v.WechatQr = nil
	v.HomeCaseCover = nil
	v.HomeCaseTitle = ""
	if v.WechatQrMediaID != "" {
		images, err := s.hydrateMedia(ctx, []string{v.WechatQrMediaID})
		if err != nil {
			return v, err
		}
		if len(images) > 0 {
			qr := images[0]
			v.WechatQr = &qr
		}
	}
	if v.HomeCaseID != "" {
		c, err := s.Repo.Content(ctx, v.HomeCaseID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return v, err
		}
		if err == nil && c.Kind == "case" && c.Published && !s.hiddenFixture(c.ID) && len(c.MediaIDs) > 0 {
			images, err := s.hydrateMedia(ctx, c.MediaIDs)
			if err != nil {
				return v, err
			}
			if len(images) > 0 {
				cover := images[0]
				v.HomeCaseCover = &cover
				v.HomeCaseTitle = c.Title
			}
		}
	}
	return v, nil
}

func (s *Server) settings(w http.ResponseWriter, r *http.Request) error {
	v, e := s.Repo.Settings(r.Context())
	if e != nil {
		return e
	}
	if s.Config.Env == "production" && strings.TrimSpace(v.Phone) == fixtureShopPhone {
		v.Phone = ""
	}
	if name := strings.TrimSpace(v.Name); name == "" || name == "闰姐沙发换衣铺" {
		v.Name = domain.DefaultSettings().Name
	}
	v, e = s.hydrateSettings(r.Context(), v)
	if e != nil {
		return e
	}
	write(w, 200, v)
	return nil
}
func (s *Server) saveSettings(w http.ResponseWriter, r *http.Request) error {
	if _, e := s.admin(r); e != nil {
		return e
	}
	var v domain.Settings
	if e := decode(w, r, &v); e != nil {
		return e
	}
	v.Name = strings.TrimSpace(v.Name)
	v.Phone = strings.TrimSpace(v.Phone)
	v.ServiceArea = strings.TrimSpace(v.ServiceArea)
	v.ContactHours = strings.TrimSpace(v.ContactHours)
	v.MeasurementService = strings.TrimSpace(v.MeasurementService)
	v.ReplyWindow = strings.TrimSpace(v.ReplyWindow)
	v.WechatID = strings.TrimSpace(v.WechatID)
	v.WechatQrMediaID = strings.TrimSpace(v.WechatQrMediaID)
	v.HomeCaseID = strings.TrimSpace(v.HomeCaseID)
	if len([]rune(v.Name)) < 2 || len([]rune(v.Name)) > 30 || len([]rune(v.Tagline)) > 80 ||
		len([]rune(v.HomeSubtitle)) > 80 || len([]rune(v.Introduction)) > 900 || len([]rune(v.BookingNotice)) > 300 ||
		len([]rune(v.ServiceArea)) > 300 || len([]rune(v.ContactHours)) > 100 ||
		len([]rune(v.MeasurementService)) > 100 || len([]rune(v.ReplyWindow)) > 100 ||
		len([]rune(v.WechatID)) > 40 {
		return bad("店铺信息长度不合适")
	}
	if len([]rune(v.WechatQrMediaID)) > 100 {
		return bad("图片编号不正确")
	}
	if len([]rune(v.HomeCaseID)) > 100 {
		return bad("案例编号不正确")
	}
	if v.Phone != "" && !validPhone(v.Phone) {
		return bad("请填写正确的联系电话")
	}
	if s.Config.Env == "production" && v.Phone == fixtureShopPhone {
		return bad("请填写店铺的实际联系电话")
	}
	if v.BookingStatus != "open" && v.BookingStatus != "busy" && v.BookingStatus != "paused" {
		return bad("接单状态不正确")
	}
	if v.WechatQrMediaID != "" {
		if e := s.validateMedia(r.Context(), []string{v.WechatQrMediaID}, "shop", ""); e != nil {
			return e
		}
	}
	if v.HomeCaseID != "" {
		c, err := s.Repo.Content(r.Context(), v.HomeCaseID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && (c.Kind != "case" || !c.Published || s.hiddenFixture(c.ID) || len(c.MediaIDs) == 0)) {
			return bad("请选择已发布且有封面图的案例")
		}
		if err != nil {
			return err
		}
	}
	stored := v
	stored.WechatQr = nil
	stored.HomeCaseCover = nil
	stored.HomeCaseTitle = ""
	if e := s.Repo.PutSettings(r.Context(), stored); e != nil {
		return e
	}
	v, e := s.hydrateSettings(r.Context(), stored)
	if e != nil {
		return e
	}
	write(w, 200, v)
	return nil
}
func (s *Server) mediaURL(m domain.Media) string {
	return s.mediaLink(m, "")
}
func (s *Server) mediaLink(m domain.Media, variant string) string {
	if m.Purpose == "consultation" {
		return fmt.Sprintf("%s/api/media/%s/private?variant=%s", s.Config.BaseURL, m.ID, variant)
	}
	exp := time.Now().Add(15 * time.Minute).Unix()
	payload := fmt.Sprintf("%s:%d:%s", m.ID, exp, variant)
	mac := hmac.New(sha256.New, s.signingKey)
	mac.Write([]byte(payload))
	return fmt.Sprintf("%s/api/media/%s/file?expires=%d&variant=%s&signature=%s", s.Config.BaseURL, m.ID, exp, variant, hex.EncodeToString(mac.Sum(nil)))
}
func (s *Server) hydrateMedia(ctx context.Context, ids []string) ([]domain.Media, error) {
	media, err := s.Repo.MediaByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	return s.linkedMedia(ids, media), nil
}
func (s *Server) linkMedia(m domain.Media) domain.Media {
	m.URL = s.mediaURL(m)
	m.ThumbnailURL = s.mediaLink(m, "thumb")
	if m.Purpose != "consultation" {
		m.PreviewURL = s.mediaLink(m, mediaPreviewVariant)
	}
	return m
}
func (s *Server) linkedMedia(ids []string, media map[string]domain.Media) []domain.Media {
	result := make([]domain.Media, 0, len(ids))
	for _, id := range ids {
		m, ok := media[id]
		if !ok {
			continue
		}
		result = append(result, s.linkMedia(m))
	}
	return result
}
func (s *Server) hydrateContent(ctx context.Context, v *domain.Content) error {
	return s.hydrateContentList(ctx, []*domain.Content{v}, false)
}
func (s *Server) hydrateContentList(ctx context.Context, list []*domain.Content, coversOnly bool) error {
	var ids []string
	for _, item := range list {
		ids = append(ids, item.MediaIDs...)
		if !coversOnly {
			ids = append(ids, item.BeforeMediaIDs...)
		}
	}
	media, err := s.Repo.MediaByIDs(ctx, ids)
	if err != nil {
		return err
	}
	for _, item := range list {
		if coversOnly {
			item.Images = []domain.Media{}
			item.BeforeImages = []domain.Media{}
			for _, id := range item.MediaIDs {
				if _, ok := media[id]; ok {
					item.Images = s.linkedMedia([]string{id}, media)
					break
				}
			}
			continue
		}
		item.Images = s.linkedMedia(item.MediaIDs, media)
		item.BeforeImages = s.linkedMedia(item.BeforeMediaIDs, media)
	}
	return nil
}
func (s *Server) contents(w http.ResponseWriter, r *http.Request) error {
	return s.listContent(w, r, false)
}
func (s *Server) adminContents(w http.ResponseWriter, r *http.Request) error {
	if _, e := s.admin(r); e != nil {
		return e
	}
	return s.listContent(w, r, true)
}
func (s *Server) hiddenFixture(id string) bool {
	return s.Config.Env == "production" && strings.HasPrefix(id, "c_debug_")
}

func (s *Server) listContent(w http.ResponseWriter, r *http.Request, all bool) error {
	query := r.URL.Query()
	kind := query.Get("kind")
	if kind != "case" && kind != "fabric" {
		return bad("请选择案例或布料")
	}
	page, e := parseListPage(query)
	if e != nil {
		return e
	}
	if kind == "case" {
		page.Content.Category = strings.TrimSpace(query.Get("category"))
		page.Content.Style = strings.TrimSpace(query.Get("style"))
	}
	if all {
		switch publication := query.Get("publication"); publication {
		case "", "published", "unpublished":
			page.Content.Publication = publication
		default:
			return bad("发布状态不正确")
		}
	}
	paged := query.Get("paged") == "1"
	limit := page.Limit
	if paged {
		page.Limit++
	}
	hideFixtures := !all && s.Config.Env == "production"
	list, e := s.Repo.ContentPage(r.Context(), kind, all, hideFixtures, page)
	if e != nil {
		return e
	}
	hasMore := len(list) > limit
	if hasMore {
		list = list[:limit]
	}
	coversOnly := all || query.Get("view") == "cover"
	items := make([]*domain.Content, len(list))
	for i := range list {
		items[i] = &list[i]
	}
	if e = s.hydrateContentList(r.Context(), items, coversOnly); e != nil {
		return e
	}
	if paged {
		result := listResult[domain.Content]{Items: list, HasMore: hasMore}
		if !all && kind == "case" && query.Get("facets") == "1" {
			result.Styles, e = s.Repo.ContentStyles(r.Context(), hideFixtures)
			if e != nil {
				return e
			}
		}
		write(w, 200, result)
	} else {
		write(w, 200, list)
	}
	return nil
}
func (s *Server) content(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")
	if s.hiddenFixture(id) {
		return store.ErrNotFound
	}
	v, e := s.Repo.Content(r.Context(), id)
	if e != nil {
		return e
	}
	if !v.Published {
		if _, e = s.admin(r); e != nil {
			return store.ErrNotFound
		}
	}
	return s.sendContent(w, r, v)
}
func (s *Server) adminContent(w http.ResponseWriter, r *http.Request) error {
	if _, e := s.admin(r); e != nil {
		return e
	}
	v, e := s.Repo.Content(r.Context(), r.PathValue("id"))
	if e != nil {
		return e
	}
	return s.sendContent(w, r, v)
}
func (s *Server) sendContent(w http.ResponseWriter, r *http.Request, v domain.Content) error {
	if e := s.hydrateContent(r.Context(), &v); e != nil {
		return e
	}
	write(w, 200, v)
	return nil
}

func (s *Server) deleteCase(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.admin(r); err != nil {
		return err
	}
	if err := s.Repo.DeleteCase(r.Context(), r.PathValue("id")); err != nil {
		return err
	}
	write(w, http.StatusOK, map[string]bool{"deleted": true})
	return nil
}
func (s *Server) validateMedia(ctx context.Context, ids []string, purpose, owner string) error {
	if len(ids) > 12 {
		return bad("图片数量过多")
	}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			return bad("请勿重复添加同一张图片")
		}
		seen[id] = true
		m, e := s.Repo.Media(ctx, id)
		if errors.Is(e, store.ErrNotFound) {
			return bad("图片不存在，请重新上传")
		}
		if e != nil {
			return e
		}
		if m.Purpose != purpose || (owner != "" && m.OwnerID != owner) {
			return apiError{403, "无权使用该图片"}
		}
	}
	return nil
}
func (s *Server) saveContent(w http.ResponseWriter, r *http.Request) error {
	if _, e := s.admin(r); e != nil {
		return e
	}
	var v domain.Content
	if e := decode(w, r, &v); e != nil {
		return e
	}
	v.ID = r.PathValue("id")
	if v.ID == "new" {
		v.ID = newID("c_")
		v.PinnedFromSort = nil
	} else {
		existing, e := s.Repo.Content(r.Context(), v.ID)
		if e != nil {
			return e
		}
		if v.Sort >= 0 {
			v.PinnedFromSort = nil
		} else if v.PinnedFromSort == nil {
			v.PinnedFromSort = existing.PinnedFromSort
		}
	}
	if v.Kind != "case" && v.Kind != "fabric" {
		return bad("内容类型不正确")
	}
	if v.Published && s.hiddenFixture(v.ID) {
		return bad("调试内容无法在正式环境发布，请新建真实案例或布料")
	}
	if strings.TrimSpace(v.Title) == "" || len([]rune(v.Title)) > 60 || len(v.Description) > 6000 {
		return bad("请填写合适的标题和说明")
	}
	if v.Published && len(v.MediaIDs) == 0 {
		return bad("发布前请上传真实实物照片")
	}
	v.Style = strings.TrimSpace(v.Style)
	v.Location = strings.TrimSpace(v.Location)
	v.Dimensions = strings.TrimSpace(v.Dimensions)
	if len([]rune(v.Style)) > 40 || len([]rune(v.Location)) > 100 || len([]rune(v.Dimensions)) > 200 {
		return bad("风格、地址或尺寸说明过长")
	}
	if v.Kind == "fabric" && strings.TrimSpace(v.FabricCode) == "" {
		return bad("请填写布料编号")
	}
	if len(v.MediaIDs)+len(v.BeforeMediaIDs) > 12 {
		return bad("每项内容最多 12 张图片")
	}
	if e := s.validateMedia(r.Context(), append(append([]string{}, v.MediaIDs...), v.BeforeMediaIDs...), v.Kind, ""); e != nil {
		return e
	}
	v.Images = nil
	v.BeforeImages = nil
	v.LikeCount = nil
	v.UpdatedAt = time.Now()
	stored := v
	if e := s.hydrateContent(r.Context(), &v); e != nil {
		return e
	}
	if e := s.Repo.PutContent(r.Context(), stored); e != nil {
		return e
	}
	write(w, 200, v)
	return nil
}
