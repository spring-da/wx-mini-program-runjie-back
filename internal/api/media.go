package api

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log/slog"
	"net/http"
	"runjie-sofa-interface/internal/domain"
	"runjie-sofa-interface/internal/store"
	"strconv"
	"strings"
	"time"
)

const (
	maxUploadBytes      = 4 << 20
	maxUploadPixels     = 16_000_000
	mediaPreviewVariant = "preview"
)

func (s *Server) upload(w http.ResponseWriter, r *http.Request) error {
	u, e := s.user(r)
	if e != nil {
		return e
	}
	purpose := r.URL.Query().Get("purpose")
	if purpose != "consultation" && purpose != "case" && purpose != "fabric" && purpose != "carousel" && purpose != "shop" {
		return bad("图片用途不正确")
	}
	if purpose != "consultation" {
		if e = s.checkAdminGrant(r, u); e != nil {
			return e
		}
	}
	if !s.limits.startUpload(u.ID) {
		return apiError{429, "上传较繁忙，请稍后再试"}
	}
	defer s.limits.finishUpload(u.ID)
	if !s.limits.allow("upload:"+u.ID, 20, time.Minute) {
		return apiError{429, "上传较频繁，请稍后再试"}
	}
	countLimit, byteLimit := 120, int64(256<<20)
	if purpose == "consultation" {
		countLimit, byteLimit = 30, 64<<20
	}
	count, used, err := s.Repo.UploadUsage(r.Context(), u.ID, purpose, time.Now().Add(-24*time.Hour))
	if err != nil {
		return err
	}
	if count >= countLimit || used >= byteLimit {
		return apiError{429, "已达到近 24 小时的图片上传额度"}
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes+(256<<10))
	if e = r.ParseMultipartForm(512 << 10); e != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(e, &tooLarge) {
			return apiError{413, "图片不能超过 4 MiB"}
		}
		return bad("上传格式不正确，请重新选择图片")
	}
	defer r.MultipartForm.RemoveAll()
	f, _, e := r.FormFile("file")
	if e != nil {
		return bad("请选择要上传的图片")
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, maxUploadBytes+1))
	if e != nil {
		return e
	}
	if len(b) > maxUploadBytes {
		return apiError{413, "图片不能超过 4 MiB"}
	}
	if used+int64(len(b)) > byteLimit {
		return apiError{429, "已达到近 24 小时的图片上传额度"}
	}
	info, format, e := image.DecodeConfig(bytes.NewReader(b))
	if e != nil || (format != "jpeg" && format != "png") || info.Width < 1 || info.Height < 1 ||
		info.Width > maxUploadPixels/info.Height {
		return bad("请上传有效的 JPG 或 PNG 图片，且不超过 1600 万像素")
	}
	if _, _, e = image.Decode(bytes.NewReader(b)); e != nil {
		return bad("图片文件不完整，请重新选择")
	}
	ext, mime := "jpg", "image/jpeg"
	if format == "png" {
		ext = "png"
		mime = "image/png"
	}
	id := newID("m_")
	key := fmt.Sprintf("%s/%s/%s.%s", purpose, time.Now().Format("2006/01"), id, ext)
	if e = s.Storage.Put(r.Context(), key, mime, bytes.NewReader(b)); e != nil {
		return e
	}
	m := domain.Media{ID: id, OwnerID: u.ID, Purpose: purpose, Key: key, MIME: mime, Size: int64(len(b)), Width: info.Width, Height: info.Height, CreatedAt: time.Now()}
	if e = s.Repo.PutMedia(r.Context(), m); e != nil {
		// A failed write response does not always mean the transaction rolled back.
		slog.Warn("check stored object after failed media metadata write", "mediaId", id)
		return e
	}
	write(w, 201, s.linkMedia(m))
	return nil
}
func (s *Server) consultationDraftMedia(w http.ResponseWriter, r *http.Request) error {
	user, err := s.user(r)
	if err != nil {
		return err
	}
	ids := strings.Split(r.URL.Query().Get("ids"), ",")
	if len(ids) > maxConsultationPhotos {
		return bad("咨询照片最多上传 6 张")
	}
	for _, id := range ids {
		if id == "" || len(id) > 100 {
			return bad("图片编号不正确")
		}
	}
	media, err := s.Repo.MediaByIDs(r.Context(), ids)
	if err != nil {
		return err
	}
	for id, image := range media {
		if image.OwnerID != user.ID || image.Purpose != "consultation" {
			delete(media, id)
		}
	}
	write(w, 200, s.linkedMedia(ids, media))
	return nil
}
func (s *Server) mediaFile(w http.ResponseWriter, r *http.Request) error {
	id := r.PathValue("id")
	exp, e := strconv.ParseInt(r.URL.Query().Get("expires"), 10, 64)
	variant := r.URL.Query().Get("variant")
	if variant != "" && variant != "thumb" && variant != mediaPreviewVariant {
		return apiError{403, "无效的图片尺寸请求"}
	}
	if e != nil || time.Now().Unix() > exp || exp > time.Now().Add(16*time.Minute).Unix() {
		return apiError{403, "图片访问地址已过期，请刷新页面"}
	}
	mac := hmac.New(sha256.New, s.signingKey)
	mac.Write([]byte(fmt.Sprintf("%s:%d:%s", id, exp, variant)))
	signature, e := hex.DecodeString(r.URL.Query().Get("signature"))
	if e != nil || !hmac.Equal(signature, mac.Sum(nil)) {
		return apiError{403, "无效的图片访问地址"}
	}
	m, e := s.Repo.Media(r.Context(), id)
	if e != nil {
		return e
	}
	if m.Purpose == "consultation" {
		return apiError{403, "请登录后查看咨询照片"}
	}
	if variant == mediaPreviewVariant {
		if !tryAcquire(s.limits.downloads) {
			return apiError{429, "图片请求较多，请稍后再试"}
		}
		defer release(s.limits.downloads)
	} else {
		remote, err := s.Storage.SignedURL(r.Context(), m.Key, variant == "thumb")
		if err != nil {
			return err
		}
		if remote != "" {
			w.Header().Set("Cache-Control", "private, max-age=300")
			http.Redirect(w, r, remote, http.StatusTemporaryRedirect)
			return nil
		}
	}
	f, e := s.Storage.Open(r.Context(), m.Key)
	if e != nil {
		return store.ErrNotFound
	}
	defer f.Close()
	w.Header().Set("Content-Type", m.MIME)
	w.Header().Set("Cache-Control", "private, max-age=300")
	w.Header().Set("Content-Length", strconv.FormatInt(m.Size, 10))
	_, e = io.Copy(w, f)
	return e
}

func (s *Server) privateMediaFile(w http.ResponseWriter, r *http.Request) error {
	user, err := s.user(r)
	if err != nil {
		return err
	}
	variant := r.URL.Query().Get("variant")
	orderID := r.URL.Query().Get("orderId")
	if (variant != "" && variant != "thumb") || len(orderID) > 100 {
		return bad("无效的图片请求")
	}
	m, err := s.Repo.Media(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if m.Purpose != "consultation" {
		return store.ErrNotFound
	}
	if m.OwnerID != user.ID {
		if orderID == "" || !s.canUnlockWorkbench(r, user) {
			return store.ErrNotFound
		}
		if err = s.checkAdminGrant(r, user); err != nil {
			return err
		}
		attached, err := s.Repo.OrderHasMedia(r.Context(), orderID, m.ID)
		if err != nil {
			return err
		}
		if !attached {
			return store.ErrNotFound
		}
	}
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Type", m.MIME)
		w.WriteHeader(http.StatusOK)
		return nil
	}
	if !tryAcquire(s.limits.downloads) {
		return apiError{429, "图片请求较多，请稍后再试"}
	}
	defer release(s.limits.downloads)
	mime := m.MIME
	var file io.ReadCloser
	if variant == "thumb" {
		var processedType string
		file, processedType, err = s.Storage.OpenPreview(r.Context(), m.Key)
		if processedType != "" {
			mime = processedType
		}
	} else {
		file, err = s.Storage.Open(r.Context(), m.Key)
	}
	if err != nil {
		return err
	}
	defer file.Close()
	w.Header().Set("Content-Type", mime)
	if _, err := io.Copy(w, file); err != nil {
		slog.Warn("private image transfer interrupted", "mediaId", m.ID)
	}
	return nil
}
