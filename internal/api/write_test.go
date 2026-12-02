package api

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"strings"
	"testing"

	"runjie-sofa-interface/internal/domain"
	"runjie-sofa-interface/internal/store"
)

type failedPhotoLookup struct {
	store.Repository
}

func (failedPhotoLookup) MediaByIDs(context.Context, []string) (map[string]domain.Media, error) {
	return nil, errors.New("temporary media metadata lookup failure")
}

func TestPublishRetryAfterPhotoLookupFailure(t *testing.T) {
	f := setup(t)
	var photo bytes.Buffer
	if err := png.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	media := readResponse[domain.Media](t, f.upload(f.admin, "case", photo.Bytes()), 201)
	body := domain.Content{Kind: "case", Title: "实拍案例", Published: true, MediaIDs: []string{media.ID}}
	f.s.Repo = failedPhotoLookup{f.repo}
	readResponse[map[string]string](t, f.request("PUT", "/api/admin/content/new", f.admin, body), 500)
	f.s.Repo = f.repo
	published := readResponse[domain.Content](t, f.request("PUT", "/api/admin/content/new", f.admin, body), 200)
	list := readResponse[[]domain.Content](t, f.request("GET", "/api/content?kind=case", "", nil), 200)
	if len(list) != 1 || list[0].ID != published.ID || len(published.Images) != 1 {
		t.Fatalf("retry must publish exactly one complete case, got %d", len(list))
	}
}

func TestReplyRetryAfterPhotoLookupFailure(t *testing.T) {
	f := setup(t)
	var photo bytes.Buffer
	if err := png.Encode(&photo, image.NewRGBA(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	media := readResponse[domain.Media](t, f.upload(f.customer, "consultation", photo.Bytes()), 201)
	o := readResponse[domain.Order](t, f.request("POST", "/api/orders", f.customer, map[string]any{
		"name": "客户", "phone": "13800000000", "village": "测试村",
		"requestKey": "reply-photo-retry", "privacyAccepted": true, "mediaIds": []string{media.ID},
	}), 200)
	path := "/api/admin/orders/" + o.ID + "/action"
	reply := map[string]any{"action": "reply", "version": o.Version, "message": "照片看到了，可以电话聊聊。"}
	f.s.Repo = failedPhotoLookup{f.repo}
	readResponse[map[string]string](t, f.request("POST", path, f.admin, reply), 500)
	f.s.Repo = f.repo
	result := readResponse[domain.Order](t, f.request("POST", path, f.admin, reply), 200)
	if result.Version != o.Version+1 || len(result.Replies) != 1 || len(result.Images) != 1 {
		t.Fatal("retry must save the reply once and return its photo")
	}
}

func TestReplyLengthUsesCharacters(t *testing.T) {
	f := setup(t)
	o := f.create("unicode-reply")
	path := "/api/admin/orders/" + o.ID + "/action"
	message := strings.Repeat("🛋", 500)
	reply := map[string]any{"action": "reply", "version": o.Version, "message": message + "。"}
	readResponse[map[string]string](t, f.request("POST", path, f.admin, reply), 400)
	reply["message"] = message
	result := readResponse[domain.Order](t, f.request("POST", path, f.admin, reply), 200)
	if len(result.Replies) != 1 || result.Replies[0].Text != message {
		t.Fatal("reply content did not round trip")
	}
}
