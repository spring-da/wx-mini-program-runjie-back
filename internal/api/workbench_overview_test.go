package api

import (
	"runjie-sofa-interface/internal/domain"
	"testing"
	"time"
)

func TestAdminOverviewAndPopularityRanking(t *testing.T) {
	f := setup(t)
	readResponse[map[string]string](t, f.request("GET", "/api/admin/overview", f.customer, nil), 403)

	raw := pngBytes(t)
	photoA := readResponse[domain.Media](t, f.upload(f.admin, "case", raw), 201)
	photoB := readResponse[domain.Media](t, f.upload(f.admin, "case", raw), 201)

	now := time.Now()
	seed := []domain.Content{
		{ID: "case-pop-a", Kind: "case", Title: "米白裙边", Category: "三人", Published: true, Sort: 10, MediaIDs: []string{photoA.ID}, UpdatedAt: now},
		{ID: "case-pop-b", Kind: "case", Title: "灰绿包边", Category: "转角", Published: true, Sort: 20, MediaIDs: []string{photoB.ID}, UpdatedAt: now},
		{ID: "case-pop-c", Kind: "case", Title: "暖灰直排", Category: "双人", Published: true, Sort: 30, UpdatedAt: now},
		{ID: "case-draft", Kind: "case", Title: "未发布草稿", Category: "单人", Published: false, Sort: 40, UpdatedAt: now},
		{ID: "fab-1", Kind: "fabric", Title: "亚麻米", FabricCode: "YM-01", Published: true, Available: true, Sort: 10, UpdatedAt: now},
	}
	for _, c := range seed {
		if err := f.repo.PutContent(t.Context(), c); err != nil {
			t.Fatal(err)
		}
	}

	readResponse[domain.Order](t, f.request("POST", "/api/orders", f.customer, map[string]any{
		"name": "李女士", "phone": "13800138000", "village": "大张庄", "sofaType": "转角", "needs": "想看看米白亚麻", "requestKey": "ord-ov-1", "privacyAccepted": true,
	}), 200)

	// case-pop-b gets 2 favorites + 1 like + 1 active comment = score 6
	readResponse[domain.CaseActivity](t, f.request("PUT", "/api/cases/case-pop-b/reaction", f.customer, map[string]any{"kind": "favorite", "active": true}), 200)
	readResponse[domain.CaseActivity](t, f.request("PUT", "/api/cases/case-pop-b/reaction", f.other, map[string]any{"kind": "favorite", "active": true}), 200)
	readResponse[domain.CaseActivity](t, f.request("PUT", "/api/cases/case-pop-b/reaction", f.customer, map[string]any{"kind": "like", "active": true}), 200)
	readResponse[domain.CaseComment](t, f.request("POST", "/api/cases/case-pop-b/comments", f.customer, map[string]any{"text": "真好看", "requestKey": "ov-cm-key-1"}), 201)

	// case-pop-a gets 1 like + 1 visitor comment + 1 merchant reply = score 3
	readResponse[domain.CaseActivity](t, f.request("PUT", "/api/cases/case-pop-a/reaction", f.customer, map[string]any{"kind": "like", "active": true}), 200)
	visComment := readResponse[domain.CaseComment](t, f.request("POST", "/api/cases/case-pop-a/comments", f.other, map[string]any{"text": "配色真清爽", "requestKey": "ov-cm-key-2"}), 201)
	readResponse[domain.CaseComment](t, f.request("POST", "/api/admin/cases/case-pop-a/comments", f.admin, map[string]any{"text": "感谢喜欢", "parentId": visComment.ID, "requestKey": "ov-cm-key-3"}), 201)

	// Deleted comment must be ignored by recentVisitorComments and TopCases
	delComment := readResponse[domain.CaseComment](t, f.request("POST", "/api/cases/case-pop-c/comments", f.customer, map[string]any{"text": "误发", "requestKey": "ov-cm-key-del"}), 201)
	readResponse[map[string]bool](t, f.request("DELETE", "/api/cases/case-pop-c/comments/"+delComment.ID, f.customer, nil), 200)

	ov := readResponse[domain.AdminOverview](t, f.request("GET", "/api/admin/overview", f.admin, nil), 200)
	if ov.PendingOrders != 1 || ov.PublishedCases != 3 || ov.DraftCases != 1 || ov.PublishedFabrics != 1 {
		t.Fatalf("unexpected overview counts: %+v", ov)
	}
	if ov.RecentVisitorComments != 2 {
		t.Fatalf("expected 2 recent visitor comments (excluding merchant reply & deleted), got %d", ov.RecentVisitorComments)
	}
	if ov.TotalLikes != 2 || ov.TotalFavorites != 2 {
		t.Fatalf("unexpected reaction totals: likes=%d favorites=%d", ov.TotalLikes, ov.TotalFavorites)
	}
	if len(ov.TopCases) != 2 {
		t.Fatalf("expected 2 popular cases with engagement, got %+v", ov.TopCases)
	}
	if ov.TopCases[0].ID != "case-pop-b" || ov.TopCases[0].CoverURL == "" || ov.TopCases[1].ID != "case-pop-a" {
		t.Fatalf("unexpected top cases order or cover hydration: %+v", ov.TopCases)
	}
}

func TestContentPinUnpinAndEditPreservesOriginSort(t *testing.T) {
	f := setup(t)
	now := time.Now()
	for _, c := range []domain.Content{
		{ID: "case-1", Kind: "case", Title: "一号案例", Category: "三人", Published: true, Sort: 10, UpdatedAt: now},
		{ID: "case-2", Kind: "case", Title: "二号案例", Category: "转角", Published: true, Sort: 40, UpdatedAt: now},
		{ID: "case-3", Kind: "case", Title: "三号案例", Category: "双人", Published: true, Sort: 20, UpdatedAt: now},
	} {
		if err := f.repo.PutContent(t.Context(), c); err != nil {
			t.Fatal(err)
		}
	}

	readResponse[map[string]string](t, f.request("POST", "/api/admin/content/case-2/pin", f.customer, map[string]any{"pinned": true}), 403)
	readResponse[map[string]string](t, f.request("POST", "/api/admin/content/case-2/pin", f.admin, map[string]any{}), 400)
	readResponse[map[string]string](t, f.request("POST", "/api/admin/content/missing-id/pin", f.admin, map[string]any{"pinned": true}), 404)

	pinned2 := readResponse[domain.Content](t, f.request("POST", "/api/admin/content/case-2/pin", f.admin, map[string]any{"pinned": true}), 200)
	if pinned2.Sort >= 0 || pinned2.PinnedFromSort == nil || *pinned2.PinnedFromSort != 40 {
		t.Fatalf("unexpected pinned case-2 state: %+v", pinned2)
	}

	pubList := readResponse[[]domain.Content](t, f.request("GET", "/api/content?kind=case", "", nil), 200)
	if len(pubList) != 3 || pubList[0].ID != "case-2" || pubList[1].ID != "case-1" || pubList[2].ID != "case-3" {
		t.Fatalf("unexpected public order after pinning case-2: %+v", pubList)
	}

	pinned3 := readResponse[domain.Content](t, f.request("POST", "/api/admin/content/case-3/pin", f.admin, map[string]any{"pinned": true}), 200)
	if pinned3.Sort >= pinned2.Sort {
		t.Fatalf("expected second pin sort %d < first pin sort %d", pinned3.Sort, pinned2.Sort)
	}
	adminList := readResponse[[]domain.Content](t, f.request("GET", "/api/admin/content?kind=case", f.admin, nil), 200)
	if len(adminList) != 3 || adminList[0].ID != "case-3" || adminList[1].ID != "case-2" || adminList[2].ID != "case-1" {
		t.Fatalf("unexpected admin order after pinning case-3: %+v", adminList)
	}

	// Editing a pinned case without changing sort keeps pinnedFromSort intact.
	saved2 := readResponse[domain.Content](t, f.request("PUT", "/api/admin/content/case-2", f.admin, map[string]any{
		"kind": "case", "title": "二号案例 · 修订", "category": "转角", "published": false, "sort": pinned2.Sort,
		"mediaIds": []string{}, "beforeMediaIds": []string{},
	}), 200)
	if saved2.PinnedFromSort == nil || *saved2.PinnedFromSort != 40 {
		t.Fatalf("editing pinned case lost pinnedFromSort: %+v", saved2)
	}

	unpinned2 := readResponse[domain.Content](t, f.request("POST", "/api/admin/content/case-2/pin", f.admin, map[string]any{"pinned": false}), 200)
	if unpinned2.Sort != 40 || unpinned2.PinnedFromSort != nil {
		t.Fatalf("unpinning case-2 did not restore sort 40: %+v", unpinned2)
	}
	afterUnpin := readResponse[[]domain.Content](t, f.request("GET", "/api/admin/content?kind=case", f.admin, nil), 200)
	if len(afterUnpin) != 3 || afterUnpin[0].ID != "case-3" || afterUnpin[1].ID != "case-1" || afterUnpin[2].ID != "case-2" {
		t.Fatalf("unexpected order after unpinning case-2: %+v", afterUnpin)
	}
}
