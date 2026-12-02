package api

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"runjie-sofa-interface/internal/domain"
	"runjie-sofa-interface/internal/storage"
)

func TestWorkbenchRequiresRoleAndCurrentGrant(t *testing.T) {
	f := setup(t)
	password := map[string]string{"password": testAdminPassword}
	const sessionPath = "/api/admin/session"
	readResponse[map[string]string](t, f.request("POST", sessionPath, f.customer, password), 403)
	readResponse[map[string]string](t, f.request("POST", sessionPath, f.admin, map[string]string{"password": "wrong"}), 403)
	readResponse[map[string]string](t, f.requestWithGrant("GET", "/api/admin/orders", f.admin, "", nil), 423)
	readResponse[map[string]string](t, f.requestWithGrant("PUT", "/api/admin/settings", f.admin, "", domain.DefaultSettings()), 423)
	readResponse[map[string]string](t, f.requestWithGrant("GET", sessionPath, f.customer, f.adminGrant, nil), 403)
	readResponse[map[string]string](t, f.requestWithGrant("GET", "/api/me", f.adminGrant, "", nil), 401)
	lockedUpload := httptest.NewRequest("POST", "/api/media?purpose=carousel", nil)
	lockedUpload.Header.Set("Authorization", "Bearer "+f.admin)
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, lockedUpload)
	readResponse[map[string]string](t, w, 423)

	other, otherID := f.wechatSession("wx-other-admin")
	if err := f.repo.SetRole(context.Background(), otherID, "admin"); err != nil {
		t.Fatal(err)
	}
	readResponse[map[string]string](t, f.requestWithGrant("GET", sessionPath, other, f.adminGrant, nil), 423)
	readResponse[map[string]bool](t, f.request("POST", sessionPath+"/lock", f.admin, nil), 200)
	readResponse[map[string]string](t, f.request("GET", sessionPath, f.admin, nil), 423)
	readResponse[domain.User](t, f.request("GET", "/api/me", f.admin, nil), 200)

	grant := readResponse[struct{ Token string }](t, f.request("POST", sessionPath, f.admin, password), 200).Token
	session := domain.Session{UserID: f.adminID, ExpiresAt: time.Now().Add(-time.Minute)}
	if err := f.repo.PutSession(context.Background(), f.s.adminTokenHash(grant), session); err != nil {
		t.Fatal(err)
	}
	readResponse[map[string]string](t, f.requestWithGrant("GET", sessionPath, f.admin, grant, nil), 423)
	for range 2 {
		readResponse[map[string]string](t, f.request("POST", sessionPath, f.admin, map[string]string{"password": "wrong"}), 403)
	}
	readResponse[map[string]string](t, f.request("POST", sessionPath, f.admin, password), 429)
}

func TestDevelopmentWorkbenchUnlockWithoutAdminRole(t *testing.T) {
	f := setup(t)
	dev, devID := f.login("dev-customer")
	other, _ := f.login("dev-other")
	const sessionPath = "/api/admin/session"
	const settingsPath = "/api/admin/settings"
	settings := domain.DefaultSettings()
	settings.Name = "工作台调试"
	readResponse[map[string]string](t, f.request("PUT", settingsPath, dev, settings), 423)
	wrong := readResponse[map[string]string](t, f.request("POST", sessionPath, dev, map[string]string{"password": "wrong"}), 403)
	if wrong["error"] != "密码不正确" {
		t.Fatal("development user did not reach the password check")
	}
	password := map[string]string{"password": testAdminPassword}
	grant := readResponse[struct{ Token string }](t, f.request("POST", sessionPath, dev, password), 200).Token
	readResponse[domain.Settings](t, f.requestWithGrant("PUT", settingsPath, dev, grant, settings), 200)
	user := readResponse[domain.User](t, f.request("GET", "/api/me", dev, nil), 200)
	if user.ID != devID || user.Role != "customer" {
		t.Fatalf("development unlock changed the user role: %+v", user)
	}
	readResponse[map[string]string](t, f.requestWithGrant("GET", sessionPath, other, grant, nil), 423)
	f.s.Config.DevLogin = false
	readResponse[map[string]string](t, f.requestWithGrant("GET", sessionPath, dev, grant, nil), 401)
	f.s.Config.Env, f.s.Config.DevLogin = "production", true
	readResponse[map[string]string](t, f.request("POST", sessionPath, dev, password), 401)
	readResponse[map[string]string](t, f.request("POST", sessionPath, f.customer, password), 403)
}

func TestCarouselPublication(t *testing.T) {
	f := setup(t)
	const public = "/api/home-carousel"
	const edit = "/api/admin/home-carousel"
	if got := readResponse[[]carouselItem](t, f.request("GET", public, "", nil), 200); len(got) != 0 {
		t.Fatal("new shop should use automatic carousel")
	}
	var pngFile bytes.Buffer
	if err := png.Encode(&pngFile, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	picture := readResponse[domain.Media](t, f.upload(f.admin, "carousel", pngFile.Bytes()), 201)
	cover := readResponse[domain.Media](t, f.upload(f.admin, "case", pngFile.Bytes()), 201)
	private := readResponse[domain.Media](t, f.upload(f.customer, "consultation", pngFile.Bytes()), 201)
	item := domain.Content{Title: "米白三人位", Kind: "case", MediaIDs: []string{cover.ID}, Published: true}
	item = readResponse[domain.Content](t, f.request("PUT", "/api/admin/content/new", f.admin, item), 200)
	slides := []domain.CarouselSlide{{CaseID: item.ID}, {MediaID: picture.ID, CaseID: item.ID, Title: "  店铺展示  "}}
	invalid := map[string]any{"slides": []domain.CarouselSlide{{MediaID: private.ID}}}
	readResponse[map[string]string](t, f.request("PUT", edit, f.admin, invalid), 403)
	body := map[string]any{"slides": slides}
	readResponse[map[string]string](t, f.request("PUT", edit, f.customer, body), 403)
	readResponse[[]domain.CarouselSlide](t, f.request("PUT", edit, f.admin, body), 200)
	got := readResponse[[]carouselItem](t, f.request("GET", public, "", nil), 200)
	if len(got) != 2 || got[0].Title != item.Title || got[0].Image == nil || got[0].Image.ID != cover.ID ||
		got[1].Title != "店铺展示" || got[1].Image == nil || got[1].Image.ID != picture.ID || got[1].CaseID != item.ID {
		t.Fatalf("carousel order, cover or caption incorrect: %+v", got)
	}
	item.Published = false
	readResponse[domain.Content](t, f.request("PUT", "/api/admin/content/"+item.ID, f.admin, item), 200)
	got = readResponse[[]carouselItem](t, f.request("GET", public, "", nil), 200)
	if len(got) != 1 || got[0].MediaID != picture.ID || got[0].CaseID != "" {
		t.Fatalf("public carousel retained unpublished case: %+v", got)
	}
	if got := readResponse[[]carouselItem](t, f.request("GET", edit, f.admin, nil), 200); len(got) != 2 {
		t.Fatal("editor lost the saved slide configuration")
	}
	readResponse[[]domain.CarouselSlide](t, f.request("PUT", edit, f.admin, map[string]any{"slides": []domain.CarouselSlide{}}), 200)
	if got := readResponse[[]carouselItem](t, f.request("GET", public, "", nil), 200); len(got) != 0 {
		t.Fatal("clearing the carousel should restore automatic selection")
	}
	eight := make([]domain.CarouselSlide, 8)
	for i := range eight {
		eight[i] = domain.CarouselSlide{MediaID: picture.ID}
	}
	eight[7].Title = "第八张"
	readResponse[[]domain.CarouselSlide](t, f.request("PUT", edit, f.admin, map[string]any{"slides": eight}), 200)
	nine := append(eight, eight[0])
	readResponse[map[string]string](t, f.request("PUT", edit, f.admin, map[string]any{"slides": nine}), 400)
	if got := readResponse[[]carouselItem](t, f.request("GET", public, "", nil), 200); len(got) != 8 || got[7].Title != "第八张" {
		t.Fatalf("expected all eight ordered slides after rejecting the ninth: %+v", got)
	}
}

type redirectingPhotos struct{ storage.Storage }

func (redirectingPhotos) SignedURL(context.Context, string, bool) (string, error) {
	return "https://example.test/oss-photo", nil
}

func TestPublicPhotoPreviewStaysOnAPIOrigin(t *testing.T) {
	f := setup(t)
	f.s.Storage = redirectingPhotos{f.s.Storage}
	var file bytes.Buffer
	if err := png.Encode(&file, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	photo := readResponse[domain.Media](t, f.upload(f.admin, "case", file.Bytes()), 201)
	preview := strings.TrimPrefix(photo.PreviewURL, "http://local")
	if !strings.Contains(preview, "variant=preview") {
		t.Fatalf("missing signed preview: %q", preview)
	}
	if original := f.request("GET", strings.TrimPrefix(photo.URL, "http://local"), "", nil); original.Code != 307 {
		t.Fatalf("regular image URL should still redirect, got %d", original.Code)
	}
	if direct := f.request("GET", preview, "", nil); direct.Code != 200 || direct.Header().Get("Location") != "" || !bytes.Equal(direct.Body.Bytes(), file.Bytes()) {
		t.Fatalf("preview did not stream the original directly: status=%d", direct.Code)
	}
	readResponse[map[string]string](t, f.request("GET", preview+"0", "", nil), 403)
	private := readResponse[domain.Media](t, f.upload(f.customer, "consultation", file.Bytes()), 201)
	if private.PreviewURL != "" {
		t.Fatal("private photo got a public preview URL")
	}
}

func TestUploadAndPreviewPreservePhotoGeometry(t *testing.T) {
	encodeJPEG := func(w io.Writer, img image.Image) error { return jpeg.Encode(w, img, nil) }
	for _, tc := range []struct {
		name          string
		width, height int
		mime          string
		encode        func(io.Writer, image.Image) error
	}{
		{"landscape", 1600, 580, "image/jpeg", encodeJPEG},
		{"portrait", 520, 1300, "image/png", png.Encode},
		{"square", 800, 800, "image/jpeg", encodeJPEG},
		{"panorama", 1800, 300, "image/png", png.Encode},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			var file bytes.Buffer
			if err := tc.encode(&file, image.NewRGBA(image.Rect(0, 0, tc.width, tc.height))); err != nil {
				t.Fatal(err)
			}
			photo := readResponse[domain.Media](t, f.upload(f.admin, "case", file.Bytes()), 201)
			if photo.Width != tc.width || photo.Height != tc.height || photo.MIME != tc.mime || photo.Size != int64(file.Len()) {
				t.Fatalf("incorrect dimensions or media type after upload: %+v", photo)
			}
			preview := strings.TrimPrefix(photo.PreviewURL, "http://local")
			result := f.request("GET", preview, "", nil)
			if result.Code != 200 || result.Header().Get("Content-Type") != tc.mime || !bytes.Equal(result.Body.Bytes(), file.Bytes()) {
				t.Fatalf("preview did not preserve the uploaded original: status=%d", result.Code)
			}
		})
	}
}

func TestDeleteCaseRequiresUnlockedAdmin(t *testing.T) {
	f := setup(t)
	for _, content := range []domain.Content{
		{ID: "case-delete", Kind: "case", Title: "待删除案例", Published: true},
		{ID: "fabric-keep", Kind: "fabric", Title: "布料", Published: true},
	} {
		if err := f.repo.PutContent(context.Background(), content); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := readResponse[domain.Order](t, f.request("POST", "/api/orders", f.customer,
		map[string]any{"name": "owner", "phone": "13800000000", "village": "v", "requestKey": "with-case", "privacyAccepted": true, "referenceId": "case-delete"}), 200)
	const path = "/api/admin/content/case-delete"
	readResponse[map[string]string](t, f.request("DELETE", path, f.customer, nil), 403)
	readResponse[map[string]string](t, f.requestWithGrant("DELETE", path, f.admin, "", nil), 423)
	readResponse[map[string]string](t, f.request("DELETE", "/api/admin/content/fabric-keep", f.admin, nil), 404)
	readResponse[map[string]bool](t, f.request("DELETE", path, f.admin, nil), 200)
	readResponse[map[string]bool](t, f.request("DELETE", path, f.admin, nil), 200)
	for _, url := range []string{path, "/api/content/case-delete"} {
		readResponse[map[string]string](t, f.request("GET", url, f.admin, nil), 404)
	}
	if got := readResponse[[]domain.Content](t, f.request("GET", "/api/admin/content?kind=case", f.admin, nil), 200); len(got) != 0 {
		t.Fatal("deleted case is still in the editor list")
	}
	order := readResponse[domain.Order](t, f.request("GET", "/api/orders/"+snapshot.ID, f.customer, nil), 200)
	if order.ReferenceID != "case-delete" || order.ReferenceTitle != "待删除案例" {
		t.Fatal("deleting the case removed the reference information from an existing order")
	}
}
