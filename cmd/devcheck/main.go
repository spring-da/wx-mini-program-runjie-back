// Devcheck uses an isolated PostgreSQL schema and cleans up its test uploads.
// It exports optional demo SQL for manual import; it never seeds public tables.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"runjie-sofa-interface/internal/api"
	"runjie-sofa-interface/internal/config"
	"runjie-sofa-interface/internal/domain"
	"runjie-sofa-interface/internal/storage"
	"runjie-sofa-interface/internal/store"
)

func main() {
	if err := run(); err != nil {
		message := err.Error()
		for _, key := range []string{"DATABASE_URL", "PGPASSWORD", "OSS_ACCESS_KEY_ID", "OSS_ACCESS_KEY_SECRET", "DEV_LOGIN_KEY"} {
			if secret := os.Getenv(key); secret != "" {
				message = strings.ReplaceAll(message, secret, "<redacted>")
			}
		}
		message = regexp.MustCompile(`https?://\S+`).ReplaceAllString(message, "<request-url>")
		fmt.Fprintln(os.Stderr, "FAIL:", message)
		os.Exit(1)
	}
}

func run() (err error) {
	defer func() {
		if failure := recover(); failure != nil {
			err = fmt.Errorf("%v", failure)
		}
	}()
	assets := flag.String("assets", filepath.Join("..", "..", "mini-program", "runjie-sofa", "miniprogram", "assets"), "mini-program assets directory")
	seedOutput := flag.String("seed-output", "", "optional SQL output; uploads labelled demo images to OSS")
	flag.Parse()
	must(config.LoadDotEnv(".env"))
	c, err := config.Load()
	must(err)
	ensure(c.Env == "development" && c.DatabaseURL != "" && c.Storage == "oss", "requires development, PostgreSQL and OSS")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	connection, err := pgx.ParseConfig(c.DatabaseURL)
	must(err)
	base := stdlib.OpenDB(*connection)
	defer base.Close()
	must(base.PingContext(ctx))
	fmt.Printf("Connected: %s:%d database=%s\n", connection.Host, connection.Port, connection.Database)
	random := make([]byte, 8)
	_, err = rand.Read(random)
	must(err)
	schemaName := "rj_check_" + hex.EncodeToString(random)
	quotedSchema := pgx.Identifier{schemaName}.Sanitize()
	_, err = base.ExecContext(ctx, "CREATE SCHEMA "+quotedSchema)
	must(err)
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 20*time.Second)
		defer done()
		_, cleanupErr := base.ExecContext(cleanup, "DROP SCHEMA "+quotedSchema+" CASCADE")
		if cleanupErr != nil {
			err = fmt.Errorf("cleanup schema %s: %w", schemaName, cleanupErr)
		} else {
			fmt.Println("PASS: isolated schema cleaned up")
		}
	}()
	testConnection := connection.Copy()
	testConnection.RuntimeParams["search_path"] = schemaName
	registered := stdlib.RegisterConnConfig(testConnection)
	defer stdlib.UnregisterConnConfig(registered)
	repo, err := store.OpenPostgres(ctx, registered)
	must(err)
	defer repo.Close()
	second, err := store.OpenPostgres(ctx, registered)
	must(err)
	must(second.Close())
	fmt.Println("PASS: empty-schema initialization and repeat startup DDL")
	files := storage.New(c)
	var temporaryKeys []string
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 30*time.Second)
		defer done()
		for _, key := range temporaryKeys {
			if e := files.Delete(cleanup, key); e != nil {
				err = fmt.Errorf("cleanup test object %s: %w", key, e)
			}
		}
		if len(temporaryKeys) > 0 && err == nil {
			fmt.Println("PASS: temporary OSS objects cleaned up")
		}
	}()
	c.BaseURL, c.DevKey, c.DevLogin, c.DevAdmins = "http://dependency-check.invalid", "isolated-"+hex.EncodeToString(random), true, []string{"dev-check-admin"}
	s := &suite{ctx: ctx, handler: api.New(c, repo, files).Handler(), key: c.DevKey}
	customer, other, admin := s.login("dev-check-customer"), s.login("dev-check-other"), s.login("dev-check-admin")
	var grant struct{ Token string }
	decode(s.request("POST", "/api/admin/session", admin, map[string]string{"password": c.AdminPassword}, 200), &grant)
	s.admin, s.adminGrant = admin, grant.Token
	settings := domain.DefaultSettings()
	settings.Phone = "19999999999"
	s.request("PUT", "/api/admin/settings", customer, settings, 423)
	s.request("PUT", "/api/admin/settings", admin, settings, 200)
	var savedSettings domain.Settings
	decode(s.request("GET", "/api/settings", "", nil, 200), &savedSettings)
	ensure(savedSettings.Phone == settings.Phone, "PostgreSQL settings persistence failed")
	picture := swatch(color.NRGBA{R: 210, G: 193, B: 166, A: 255})
	photo := s.upload(customer, "consultation", picture, 201)
	media, err := repo.Media(ctx, photo.ID)
	must(err)
	temporaryKeys = append(temporaryKeys, media.Key)
	casePhoto := s.upload(admin, "case", picture, 201)
	media, err = repo.Media(ctx, casePhoto.ID)
	must(err)
	temporaryKeys = append(temporaryKeys, media.Key)
	s.upload(customer, "case", picture, 423)
	s.upload(customer, "consultation", []byte("invalid image"), 400)
	s.request("GET", photo.URL, "", nil, 401)
	original := s.request("GET", photo.URL, customer, nil, 200)
	ensure(bytes.Equal(original.Body.Bytes(), picture), "private image differs from upload")
	thumbnail := s.request("GET", photo.ThumbnailURL, customer, nil, 200)
	info, _, err := image.DecodeConfig(bytes.NewReader(thumbnail.Body.Bytes()))
	must(err)
	ensure(info.Width == 600, "private thumbnail width: got %d, expected 600", info.Width)
	s.checkImage(casePhoto.URL, picture, false)
	s.checkImage(casePhoto.ThumbnailURL, nil, true)
	fmt.Println("PASS: real OSS upload, authenticated consultation preview, and signed public-content preview")
	content := domain.Content{Kind: "case", Title: "【调试】接口测试案例", Category: "三人", Published: true, MediaIDs: []string{casePhoto.ID}, BeforeMediaIDs: []string{}}
	var savedContent domain.Content
	decode(s.request("PUT", "/api/admin/content/new", admin, content, 200), &savedContent)
	var contents []domain.Content
	decode(s.request("GET", "/api/content?kind=case", "", nil, 200), &contents)
	ensure(len(contents) == 1 && len(contents[0].Images) == 1, "content persistence/media hydration failed")
	input := map[string]any{"name": "接口测试客户", "phone": "19999999999", "village": "联调测试村", "sofaType": "三人", "needs": "米色布料测试", "requestKey": "cloud-check-order", "mediaIds": []string{photo.ID}, "referenceId": savedContent.ID, "privacyAccepted": false}
	s.request("POST", "/api/orders", customer, input, 400)
	input["privacyAccepted"] = true
	var order, repeated domain.Order
	decode(s.request("POST", "/api/orders", customer, input, 200), &order)
	decode(s.request("POST", "/api/orders", customer, input, 200), &repeated)
	ensure(order.ID == repeated.ID && order.Phone == "19999999999" && len(order.Images) == 1, "order persistence/idempotency failed")
	s.request("GET", "/api/orders/"+order.ID, other, nil, 404)
	s.request("GET", "/api/admin/orders", customer, nil, 423)
	adminPath := "/api/admin/orders/" + order.ID + "/action"
	decode(s.request("POST", adminPath, admin, map[string]any{"action": "status", "version": order.Version, "status": "discussing"}, 200), &order)
	quote := domain.Quote{Scope: "三人位沙发套", Dimensions: "联调测试尺寸", Fabric: "TEST-A01", Pieces: "1套", DueDate: time.Now().AddDate(0, 0, 14).Format("2006-01-02"), Delivery: "测试自取", Items: []domain.QuoteItem{{Name: "测试材料费", Amount: 50000}, {Name: "测试制作费", Amount: 30000}}}
	decode(s.request("POST", adminPath, admin, map[string]any{"action": "quote", "version": order.Version, "quote": quote}, 200), &order)
	ensure(order.Quotes[0].Total == 80000, "quote total incorrect")
	decode(s.request("POST", "/api/orders/"+order.ID+"/action", customer, map[string]any{"action": "confirm", "version": order.Version, "quoteId": order.Quotes[0].ID}, 200), &order)
	s.request("POST", adminPath, admin, map[string]any{"action": "status", "version": order.Version - 1, "status": "making"}, 409)
	for _, status := range []string{"making", "ready", "completed"} {
		decode(s.request("POST", adminPath, admin, map[string]any{"action": "status", "version": order.Version, "status": status}, 200), &order)
		ensure(order.Status == status, "order status transition failed")
	}
	fmt.Println("PASS: authentication, roles, consent, content, order ownership/idempotency, quote, confirmation, stale version and completed workflow")
	if *seedOutput != "" {
		script := generateSeed(ctx, c, files, *assets, filepath.Dir(*seedOutput))
		seedDB, e := sql.Open("pgx", registered)
		must(e)
		defer seedDB.Close()
		isolated := strings.Replace(script, "SET LOCAL search_path = public;", "SET LOCAL search_path = "+quotedSchema+";", 1)
		for range 2 {
			_, e = seedDB.ExecContext(ctx, isolated)
			must(e)
		}
		var count int
		must(seedDB.QueryRowContext(ctx, "SELECT count(*) FROM rj_content WHERE id LIKE 'c_debug_%'").Scan(&count))
		ensure(count == 6, "demo SQL has wrong content count")
		must(os.MkdirAll(filepath.Dir(*seedOutput), 0755))
		must(os.WriteFile(*seedOutput, []byte(script), 0644))
		fmt.Println("PASS: demo SQL imported twice in isolated schema; 6 content records, 3 orders, 6 labelled OSS demo images")
		fmt.Println("SQL for MANUAL import:", *seedOutput)
	}
	return nil
}

type suite struct {
	ctx               context.Context
	handler           http.Handler
	key               string
	admin, adminGrant string
}

func (s *suite) request(method, path, token string, payload any, status int) *httptest.ResponseRecorder {
	var body io.Reader
	if payload != nil {
		data, e := json.Marshal(payload)
		must(e)
		body = bytes.NewReader(data)
	}
	r := httptest.NewRequest(method, path, body).WithContext(s.ctx)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Dev-Key", s.key)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if token == s.admin && s.adminGrant != "" {
		r.Header.Set("X-Admin-Token", s.adminGrant)
	}
	w := httptest.NewRecorder()
	s.handler.ServeHTTP(w, r)
	ensure(w.Code == status, "%s %s: expected %d, got %d: %s", method, r.URL.Path, status, w.Code, w.Body.String())
	return w
}
func (s *suite) login(identity string) string {
	var result struct {
		Token string `json:"token"`
	}
	decode(s.request("POST", "/api/auth/development", "", map[string]string{"identity": identity}, 200), &result)
	ensure(result.Token != "", "login token missing")
	return result.Token
}
func (s *suite) upload(token, purpose string, data []byte, status int) domain.Media {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, e := writer.CreateFormFile("file", "dependency-check.png")
	must(e)
	_, e = part.Write(data)
	must(e)
	must(writer.Close())
	r := httptest.NewRequest("POST", "/api/media?purpose="+purpose, &body).WithContext(s.ctx)
	r.Header.Set("Content-Type", writer.FormDataContentType())
	r.Header.Set("Authorization", "Bearer "+token)
	if token == s.admin {
		r.Header.Set("X-Admin-Token", s.adminGrant)
	}
	w := httptest.NewRecorder()
	s.handler.ServeHTTP(w, r)
	ensure(w.Code == status, "upload: expected %d, got %d: %s", status, w.Code, w.Body.String())
	var result domain.Media
	if status == 201 {
		decode(w, &result)
	}
	return result
}
func (s *suite) checkImage(path string, expected []byte, thumbnail bool) {
	redirect := s.request("GET", path, "", nil, 307).Header().Get("Location")
	client := &http.Client{Timeout: 25 * time.Second}
	r, e := http.NewRequestWithContext(s.ctx, "GET", redirect, nil)
	must(e)
	response, e := client.Do(r)
	must(e)
	data, e := io.ReadAll(io.LimitReader(response.Body, 4<<20))
	response.Body.Close()
	must(e)
	ensure(response.StatusCode == 200, "signed OSS image returned %d", response.StatusCode)
	if thumbnail {
		info, _, e := image.DecodeConfig(bytes.NewReader(data))
		must(e)
		ensure(info.Width == 600, "thumbnail width: got %d, expected 600", info.Width)
	} else {
		ensure(bytes.Equal(data, expected), "OSS bytes differ from upload")
		unsigned, e := url.Parse(redirect)
		must(e)
		unsigned.RawQuery = ""
		r, e = http.NewRequestWithContext(s.ctx, "GET", unsigned.String(), nil)
		must(e)
		response, e = client.Do(r)
		must(e)
		response.Body.Close()
		ensure(response.StatusCode == 403, "anonymous OSS access should return 403, got %d", response.StatusCode)
	}
}
func swatch(base color.NRGBA) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, 960, 640))
	for y := 0; y < 640; y++ {
		for x := 0; x < 960; x++ {
			pixel := base
			if x%6 == 0 || y%6 == 0 {
				pixel.R -= 18
				pixel.G -= 18
				pixel.B -= 18
			}
			img.SetNRGBA(x, y, pixel)
		}
	}
	var data bytes.Buffer
	must(png.Encode(&data, img))
	return data.Bytes()
}
func decode(w *httptest.ResponseRecorder, v any) { must(json.Unmarshal(w.Body.Bytes(), v)) }
func must(e error) {
	if e != nil {
		panic(e)
	}
}
func ensure(ok bool, format string, args ...any) {
	if !ok {
		panic(fmt.Errorf(format, args...))
	}
}
