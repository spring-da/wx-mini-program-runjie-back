package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"os"
	"runjie-sofa-interface/internal/domain"
	"testing"
	"time"
)

// Set TEST_DATABASE_URL to an isolated test database; the test creates and drops
// its own schema and never uses or removes the application's tables.
func TestPostgresRoundTrip(t *testing.T) {
	raw := os.Getenv("TEST_DATABASE_URL")
	if raw == "" {
		t.Skip("TEST_DATABASE_URL not configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	base, e := sql.Open("pgx", raw)
	if e != nil {
		t.Fatal(e)
	}
	defer base.Close()
	b := randomTestID()
	schemaName := "rj_test_" + hex.EncodeToString(b)
	if _, e = base.ExecContext(ctx, "CREATE SCHEMA "+schemaName); e != nil {
		t.Fatal(e)
	}
	defer base.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE")
	cfg, e := pgx.ParseConfig(raw)
	if e != nil {
		t.Fatal(e)
	}
	cfg.RuntimeParams["search_path"] = schemaName
	registered := stdlib.RegisterConnConfig(cfg)
	defer stdlib.UnregisterConnConfig(registered)
	repo, e := OpenPostgres(ctx, registered)
	if e != nil {
		t.Fatal(e)
	}
	defer repo.Close()
	u, e := repo.Login(ctx, domain.User{ID: "u_test", AppID: "app", OpenID: "open"})
	if e != nil {
		t.Fatal(e)
	}
	same, e := repo.Login(ctx, domain.User{ID: "u_other", AppID: "app", OpenID: "open", UnionID: "union"})
	if e != nil || same.ID != u.ID || same.UnionID != "union" {
		t.Fatalf("user upsert: %v", e)
	}
	if e = repo.SetRole(ctx, u.ID, "admin"); e != nil {
		t.Fatal(e)
	}
	repo.PutSession(ctx, "hash", domain.Session{UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour)})
	if _, e = repo.Session(ctx, "hash"); e != nil {
		t.Fatal(e)
	}
	settings := domain.DefaultSettings()
	settings.Phone = "13800000000"
	if e = repo.PutSettings(ctx, settings); e != nil {
		t.Fatal(e)
	}
	if s, e := repo.Settings(ctx); e != nil || s.Phone != settings.Phone {
		t.Fatalf("settings: %v", e)
	}
	m := domain.Media{ID: "m_test", OwnerID: u.ID, Purpose: "case", Key: "case/test.png", CreatedAt: time.Now()}
	if e = repo.PutMedia(ctx, m); e != nil {
		t.Fatal(e)
	}
	loaded, e := repo.Media(ctx, m.ID)
	if e != nil || loaded.Key != m.Key || loaded.OwnerID != u.ID {
		t.Fatalf("media: %v", e)
	}
	batch, e := repo.MediaByIDs(ctx, []string{m.ID, "missing"})
	if e != nil || len(batch) != 1 || batch[m.ID].Key != m.Key {
		t.Fatalf("batch media lookup: %+v %v", batch, e)
	}
	c := domain.Content{ID: "c_test", Kind: "case", Title: "case 100%", Category: "转角", Style: "复古", Published: true, MediaIDs: []string{m.ID}, UpdatedAt: time.Now()}
	if e = repo.PutContent(ctx, c); e != nil {
		t.Fatal(e)
	}
	if list, e := repo.Contents(ctx, "case", false); e != nil || len(list) != 1 {
		t.Fatalf("content: %v", e)
	}
	if list, e := repo.ContentPage(ctx, "case", false, true, Page{Limit: 1}); e != nil || len(list) != 1 || list[0].ID != c.ID {
		t.Fatalf("paged content: %+v %v", list, e)
	}
	if list, e := repo.ContentPage(ctx, "case", false, true, Page{
		Limit: 1, Search: "100% CASE", Content: ContentFilter{Category: "转角", Style: "复古"},
	}); e != nil || len(list) != 1 || list[0].ID != c.ID {
		t.Fatalf("filtered content: %+v %v", list, e)
	}
	if styles, e := repo.ContentStyles(ctx, true); e != nil || len(styles) != 1 || styles[0] != "复古" {
		t.Fatalf("complete styles: %+v %v", styles, e)
	}
	if e = repo.DeleteCase(ctx, c.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = repo.Content(ctx, c.ID); !errors.Is(e, ErrNotFound) {
		t.Fatalf("deleted case remains accessible: %v", e)
	}
	if e = repo.PutContent(ctx, c); !errors.Is(e, ErrNotFound) {
		t.Fatalf("an open editor could restore a deleted case: %v", e)
	}
	if e = repo.DeleteCase(ctx, c.ID); e != nil {
		t.Fatalf("repeat deletion failed: %v", e)
	}
	if list, e := repo.ContentPage(ctx, "case", true, false, Page{Limit: 1}); e != nil || len(list) != 0 {
		t.Fatalf("deleted case remains in the management list: %+v %v", list, e)
	}
	for id, order := range map[string]int{"pin": -10, "plain": 0, "liked": 5} {
		if e = repo.PutContent(ctx, domain.Content{ID: id, Kind: "case", Sort: order, Published: true, UpdatedAt: time.Now()}); e != nil {
			t.Fatal(e)
		}
	}
	if e = repo.SetCaseReaction(ctx, "liked", u.ID, "like", true); e != nil {
		t.Fatal(e)
	}
	if list, e := repo.ContentPage(ctx, "case", false, true, Page{Limit: 2}); e != nil || len(list) != 2 ||
		list[0].ID != "pin" || list[0].LikeCount == nil || *list[0].LikeCount != 0 ||
		list[1].ID != "liked" || list[1].LikeCount == nil || *list[1].LikeCount != 1 {
		t.Fatalf("public case ranking before pagination: %+v %v", list, e)
	}
	if count, _, e := repo.UploadUsage(ctx, u.ID, "case", time.Now().Add(-time.Hour)); e != nil || count != 1 {
		t.Fatalf("upload usage: %d, %v", count, e)
	}
	o := domain.Order{ID: "o_test", UserID: u.ID, RequestKey: "idempotent", Status: "pending", Version: 1, CreatedAt: time.Now()}
	if _, e = repo.CreateOrder(ctx, o); e != nil {
		t.Fatal(e)
	}
	o.ID = "o_duplicate"
	sameOrder, e := repo.CreateOrder(ctx, o)
	if e != nil || sameOrder.ID != "o_test" {
		t.Fatalf("idempotency: %v", e)
	}
	retried, e := repo.OrderByRequestKey(ctx, u.ID, o.RequestKey)
	if e != nil || retried.ID != "o_test" {
		t.Fatalf("request key lookup: %+v %v", retried, e)
	}
	sameOrder.Version = 2
	sameOrder.Status = "discussing"
	sameOrder.MediaIDs = []string{m.ID}
	sameOrder.Location = &domain.InquiryLocation{Name: "地图测试点", Address: "测试村", Latitude: 36.19, Longitude: 118.17}
	sameOrder.Replies = []domain.Reply{{ID: "first", Text: "first"}, {ID: "latest", Text: "latest"}}
	if e = repo.UpdateOrder(ctx, sameOrder, 1); e != nil {
		t.Fatal(e)
	}
	if e = repo.UpdateOrder(ctx, sameOrder, 1); e != ErrConflict {
		t.Fatalf("CAS: %v", e)
	}
	if list, e := repo.Orders(ctx, u.ID); e != nil || len(list) != 1 || list[0].Status != "discussing" ||
		list[0].Location == nil || *list[0].Location != *sameOrder.Location {
		t.Fatalf("orders: %v", e)
	}
	if list, e := repo.OrderPage(ctx, u.ID, Page{Limit: 1}, true); e != nil || len(list) != 1 || len(list[0].Replies) != 1 || list[0].Replies[0].ID != "latest" || list[0].Location != nil {
		t.Fatalf("order summary: %+v %v", list, e)
	}
	if list, e := repo.OrderPage(ctx, "", Page{Limit: 1, Search: "O_TEST", FollowUp: "replied"}, true); e != nil || len(list) != 1 {
		t.Fatalf("filtered order summary: %+v %v", list, e)
	}
	if count, e := repo.PendingOrderCount(ctx); e != nil || count != 0 {
		t.Fatalf("count after reply: %d %v", count, e)
	}
	if exists, e := repo.OrderHasMedia(ctx, sameOrder.ID, m.ID); e != nil || !exists {
		t.Fatalf("order photo association: %t %v", exists, e)
	}
}

// TEST_RUNTIME_DATABASE_URL points to a disposable runjie database migrated as in compose.yaml.
func TestPostgresRuntimeRole(t *testing.T) {
	raw := os.Getenv("TEST_RUNTIME_DATABASE_URL")
	if raw == "" {
		t.Skip("TEST_RUNTIME_DATABASE_URL not configured")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	repo, err := OpenRuntimePostgres(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	id := "runtime_" + hex.EncodeToString(randomTestID())
	user, err := repo.Login(ctx, domain.User{ID: id, AppID: "test", OpenID: id})
	if err != nil || user.Role != "customer" {
		t.Fatalf("runtime must sign in customers: %+v %v", user, err)
	}
	if _, err = repo.Login(ctx, domain.User{ID: id, AppID: "test", OpenID: id, UnionID: "added"}); err != nil {
		t.Fatal(err)
	}
	if err = repo.PutSession(ctx, id, domain.Session{UserID: id, ExpiresAt: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err = repo.DeleteExpiredSessions(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err = repo.Session(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired session remained: %v", err)
	}
	order, err := repo.CreateOrder(ctx, domain.Order{ID: id, UserID: id, RequestKey: id, Status: "pending", Version: 1, CreatedAt: time.Now()})
	if err != nil || order.ID != id {
		t.Fatalf("runtime must persist orders: %+v %v", order, err)
	}
	caseRecord := domain.Content{ID: "c_" + id, Kind: "case", Title: "Runtime case", Published: true, UpdatedAt: time.Now()}
	if err := repo.PutContent(ctx, caseRecord); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetCaseReaction(ctx, caseRecord.ID, id, "favorite", true); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetCaseReaction(ctx, caseRecord.ID, id, "like", true); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetCaseReaction(ctx, caseRecord.ID, id, "like", true); err != nil {
		t.Fatal(err)
	}
	activity, err := repo.CaseActivity(ctx, caseRecord.ID, id)
	if err != nil || activity.LikeCount != 1 || !activity.Favorited {
		t.Fatalf("runtime reactions: %+v %v", activity, err)
	}
	favorites, err := repo.FavoriteCases(ctx, id, Page{Limit: 12})
	if err != nil || len(favorites) != 1 {
		t.Fatalf("runtime favorites: %+v %v", favorites, err)
	}
	comment := domain.CaseComment{ID: "comment_" + id, CaseID: caseRecord.ID, UserID: id, RequestKey: "comment_" + id, Author: "访客", Text: "很喜欢这个颜色", CreatedAt: time.Now()}
	saved, err := repo.CreateCaseComment(ctx, comment)
	if err != nil || saved.ID != comment.ID {
		t.Fatalf("runtime comment: %+v %v", saved, err)
	}
	retried, err := repo.CreateCaseComment(ctx, comment)
	if err != nil || retried.ID != comment.ID {
		t.Fatalf("runtime comment retry: %+v %v", retried, err)
	}
	reply := comment
	reply.ID = "reply_" + id
	reply.RequestKey = reply.ID
	reply.ParentID = comment.ID
	if _, err = repo.CreateCaseComment(ctx, reply); err != nil {
		t.Fatal(err)
	}
	if err = repo.DeleteCaseComment(ctx, caseRecord.ID, comment.ID, id, false); err != nil {
		t.Fatal(err)
	}
	comments, err := repo.CaseComments(ctx, caseRecord.ID, Page{Limit: 10})
	if err != nil || len(comments) != 1 || comments[0].ReplyTo != "已删除的评论" {
		t.Fatalf("runtime comment deletion: %+v %v", comments, err)
	}
	if err := repo.DeleteCase(ctx, caseRecord.ID); err != nil {
		t.Fatalf("runtime must be able to delete cases: %v", err)
	}
	if _, err := repo.Content(ctx, caseRecord.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted case remains accessible to the runtime role: %v", err)
	}
	var denied *pgconn.PgError
	if err = repo.SetRole(ctx, id, "admin"); !errors.As(err, &denied) || denied.Code != "42501" {
		t.Fatalf("runtime must not change roles: %v", err)
	}
}

func randomTestID() []byte {
	var id [8]byte
	rand.Read(id[:])
	return id[:]
}
