package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"
	"runjie-sofa-interface/internal/domain"
	"runjie-sofa-interface/internal/store"
	"strings"
	"time"
)

const adminTokenHeader = "X-Admin-Token"

func (s *Server) adminTokenHash(token string) string {
	return "admin:" + tokenHash(token+":"+s.Config.AdminPassword)
}

// Call only after user has verified the bearer token against the store.
func (s *Server) canUnlockWorkbench(r *http.Request, user domain.User) bool {
	return (s.developmentLoginEnabled() && strings.HasPrefix(bearerToken(r), developmentTokenPrefix)) ||
		user.Role == "admin"
}

func (s *Server) checkAdminGrant(r *http.Request, user domain.User) error {
	if !s.canUnlockWorkbench(r, user) {
		return apiError{403, "此操作仅对管理员开放"}
	}
	locked := apiError{423, "请返回工作台，输入密码解锁开发者模式"}
	token := r.Header.Get(adminTokenHeader)
	if len(token) != 32 || s.Config.AdminPassword == "" {
		return locked
	}
	session, err := s.Repo.Session(r.Context(), s.adminTokenHash(token))
	if errors.Is(err, store.ErrNotFound) {
		return locked
	}
	if err != nil {
		return err
	}
	if session.UserID != user.ID || !session.ExpiresAt.After(time.Now()) {
		return locked
	}
	return nil
}

func (s *Server) unlockAdmin(w http.ResponseWriter, r *http.Request) error {
	user, err := s.user(r)
	if err != nil {
		return err
	}
	if !s.canUnlockWorkbench(r, user) {
		return apiError{403, "此微信尚未绑定管理员权限"}
	}
	if s.Config.AdminPassword == "" {
		return apiError{503, "服务端尚未设置管理员密码，请联系维护者"}
	}
	if !s.limits.allow("admin-unlock:"+user.ID, 5, time.Minute) {
		return apiError{429, "尝试次数过多，请等一分钟再试"}
	}
	var input struct {
		Password string `json:"password"`
	}
	if err = decode(w, r, &input); err != nil {
		return err
	}
	want := sha256.Sum256([]byte(s.Config.AdminPassword))
	got := sha256.Sum256([]byte(input.Password))
	if subtle.ConstantTimeCompare(want[:], got[:]) != 1 {
		return apiError{403, "密码不正确"}
	}
	token := newID("")
	expires := time.Now().Add(2 * time.Hour)
	if err = s.Repo.PutSession(r.Context(), s.adminTokenHash(token), domain.Session{UserID: user.ID, ExpiresAt: expires}); err != nil {
		return err
	}
	write(w, 200, map[string]any{"token": token, "expiresAt": expires})
	return nil
}

func (s *Server) adminSession(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.admin(r); err != nil {
		return err
	}
	write(w, 200, map[string]bool{
		"unlocked":         true,
		"notifyConfigured": strings.TrimSpace(s.Config.NotifyWebhookURL) != "",
	})
	return nil
}

func (s *Server) lockAdmin(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.admin(r); err != nil {
		return err
	}
	if err := s.Repo.DeleteSession(r.Context(), s.adminTokenHash(r.Header.Get(adminTokenHeader))); err != nil {
		return err
	}
	write(w, 200, map[string]bool{"locked": true})
	return nil
}
