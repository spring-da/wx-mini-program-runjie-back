// importcases retains only exact crops of reviewed real photos in OSS.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss"
	"github.com/aliyun/alibabacloud-oss-go-sdk-v2/oss/credentials"
	_ "github.com/jackc/pgx/v5/stdlib"
	"image"
	_ "image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runjie-sofa-interface/internal/api"
	"runjie-sofa-interface/internal/config"
	"runjie-sofa-interface/internal/domain"
	"runjie-sofa-interface/internal/storage"
	"runjie-sofa-interface/internal/store"
	"strings"
	"time"
)

type photo struct {
	Source string `json:"source"`
	Crop   [4]int `json:"crop"`
}
type entry struct {
	ID          string  `json:"id"`
	Title       string  `json:"title"`
	Category    string  `json:"category"`
	Style       string  `json:"style"`
	Location    string  `json:"location"`
	Dimensions  string  `json:"dimensions"`
	Color       string  `json:"color"`
	Description string  `json:"description"`
	Sort        int     `json:"sort"`
	Photos      []photo `json:"photos"`
}
type prepared struct {
	CaseID  string `json:"caseId"`
	File    string `json:"file"`
	MediaID string `json:"mediaId"`
	Key     string `json:"key"`
	SHA256  string `json:"sha256"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Size    int64  `json:"size"`
}

func main() {
	stage := flag.String("stage", "audit", "audit | prepare | apply | verify")
	manifest := flag.String("manifest", "content/cases-2026-11/manifest.json", "reviewed manifest")
	input := flag.String("input", "images", "source directory")
	output := flag.String("output", "data/cases-2026-11", "prepared directory")
	flag.Parse()
	if err := run(*stage, *manifest, *input, *output); err != nil {
		msg := err.Error()
		for _, k := range []string{"PGPASSWORD", "DATABASE_URL", "OSS_ACCESS_KEY_ID", "OSS_ACCESS_KEY_SECRET", "MEDIA_SIGNING_KEY"} {
			if v := os.Getenv(k); v != "" {
				msg = strings.ReplaceAll(msg, v, "[redacted]")
			}
		}
		fmt.Fprintln(os.Stderr, msg)
		os.Exit(1)
	}
}
func run(stage, manifest, input, output string) error {
	if err := config.LoadDotEnv(".env"); err != nil {
		return err
	}
	c, err := config.Load()
	if err != nil {
		return err
	}
	if c.DatabaseURL == "" || c.Storage != "oss" {
		return errors.New("PostgreSQL and OSS configuration required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	db, err := sql.Open("pgx", c.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	if err = db.PingContext(ctx); err != nil {
		return err
	}
	if stage == "audit" {
		rows, err := db.QueryContext(ctx, `SELECT id,data->>'title',published FROM public.rj_content WHERE kind='case' ORDER BY sort_order`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, title string
			var published bool
			if err = rows.Scan(&id, &title, &published); err != nil {
				return err
			}
			fmt.Printf("Existing case %s %s published=%v\n", id, title, published)
		}
		var admins int
		if err = db.QueryRowContext(ctx, `SELECT count(*) FROM public.rj_users WHERE role='admin' AND appid=$1`, c.AppID).Scan(&admins); err != nil {
			return err
		}
		fmt.Printf("Connected database; existing admins=%d\n", admins)
		return rows.Err()
	}
	raw, err := os.ReadFile(manifest)
	if err != nil {
		return err
	}
	var entries []entry
	if err = json.Unmarshal(raw, &entries); err != nil {
		return err
	}
	if err = validate(entries); err != nil {
		return err
	}
	files := storage.New(c)
	if stage == "apply" {
		before, err := db.QueryContext(ctx, `SELECT data FROM public.rj_content WHERE kind='case'`)
		if err != nil {
			return err
		}
		backup := []json.RawMessage{}
		for before.Next() {
			var data json.RawMessage
			if err = before.Scan(&data); err != nil {
				before.Close()
				return err
			}
			backup = append(backup, data)
		}
		err = before.Err()
		before.Close()
		if err != nil {
			return err
		}
		data, err := json.MarshalIndent(backup, "", "  ")
		if err != nil {
			return err
		}
		f, err := os.OpenFile(filepath.Join(output, "before-import.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil && !os.IsExist(err) {
			return err
		}
		if err == nil {
			_, err = f.Write(data)
			f.Close()
			if err != nil {
				return err
			}
		}
	}
	cfg := oss.LoadDefaultConfig().WithRegion(c.OSSRegion).WithEndpoint(c.OSSEndpoint).WithCredentialsProvider(credentials.NewStaticCredentialsProvider(c.OSSKeyID, c.OSSSecret))
	client := oss.NewClient(cfg)
	if stage == "prepare" {
		if err = os.MkdirAll(output, 0755); err != nil {
			return err
		}
		assets := []prepared{}
		for _, e := range entries {
			for i, p := range e.Photos {
				a, err := prepare(ctx, c, client, files, e.ID, i, p, input, output)
				if err != nil {
					return fmt.Errorf("%s: %w", e.ID, err)
				}
				assets = append(assets, a)
			}
			fmt.Printf("Prepared %s %s (%d photos)\n", e.ID, e.Title, len(e.Photos))
		}
		raw, err = json.MarshalIndent(assets, "", "  ")
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(output, "prepared.json"), raw, 0644)
	}
	raw, err = os.ReadFile(filepath.Join(output, "prepared.json"))
	if err != nil {
		return err
	}
	var assets []prepared
	if err = json.Unmarshal(raw, &assets); err != nil {
		return err
	}
	if stage == "apply" {
		if err = apply(ctx, db, c, files, entries, assets, output); err != nil {
			return err
		}
	} else if stage != "verify" {
		return errors.New("unknown stage")
	}
	if err = verify(ctx, c, entries, assets); err != nil {
		return err
	}
	report, err := json.MarshalIndent(map[string]any{"verifiedAt": time.Now().UTC(), "cases": len(entries), "photos": len(assets), "detailAPI": "passed", "signedOriginalAndThumbnail": "passed", "anonymousAccess": "denied", "missingDimensions": "left blank"}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(output, "verification.json"), report, 0644)
}
func validate(entries []entry) error {
	seen := map[string]bool{}
	for _, e := range entries {
		if !strings.HasPrefix(e.ID, "c_real_") || seen[e.ID] || len(e.Photos) == 0 || len(e.Photos) > 12 || strings.TrimSpace(e.Title) == "" || e.Style == "" {
			return errors.New("invalid or duplicate manifest case")
		}
		seen[e.ID] = true
		for _, p := range e.Photos {
			if filepath.Base(p.Source) != p.Source || !strings.HasSuffix(p.Source, ".jpg") || p.Crop[0] < 0 || p.Crop[1] < 0 || p.Crop[2] <= 0 || p.Crop[3] <= 0 {
				return errors.New("invalid crop or source")
			}
		}
	}
	if len(entries) == 0 {
		return errors.New("empty manifest")
	}
	return nil
}
func prepare(ctx context.Context, c config.Config, client *oss.Client, files storage.Storage, id string, index int, p photo, input, output string) (prepared, error) {
	a := prepared{CaseID: id}
	raw, err := os.ReadFile(filepath.Join(input, p.Source))
	if err != nil {
		return a, err
	}
	info, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return a, err
	}
	x, y, w, h := p.Crop[0], p.Crop[1], p.Crop[2], p.Crop[3]
	if x+w > info.Width || y+h > info.Height {
		return a, errors.New("crop exceeds original dimensions")
	}
	nonce := make([]byte, 12)
	if _, err = rand.Read(nonce); err != nil {
		return a, err
	}
	tempKey := "runjie-sofa/cases/_processing/" + hex.EncodeToString(nonce) + ".jpg"
	if err = files.Put(ctx, tempKey, "image/jpeg", bytes.NewReader(raw)); err != nil {
		return a, err
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if e := files.Delete(cleanup, tempKey); e != nil {
			fmt.Fprintf(os.Stderr, "Temporary cleanup failed: %s\n", tempKey)
		}
	}()
	process := fmt.Sprintf("image/crop,x_%d,y_%d,w_%d,h_%d/resize,w_1440,limit_1/quality,q_90/format,jpg", x, y, w, h)
	result, err := client.GetObject(ctx, &oss.GetObjectRequest{Bucket: oss.Ptr(c.OSSBucket), Key: oss.Ptr(tempKey), Process: oss.Ptr(process)})
	if err != nil {
		return a, err
	}
	clean, err := io.ReadAll(io.LimitReader(result.Body, 8*1024*1024+1))
	result.Body.Close()
	if err != nil {
		return a, err
	}
	if len(clean) > 8*1024*1024 {
		return a, errors.New("prepared photo exceeds 8 MB")
	}
	info, _, err = image.DecodeConfig(bytes.NewReader(clean))
	if err != nil {
		return a, err
	}
	if info.Width != w || info.Height != h {
		return a, errors.New("unexpected OSS crop dimensions")
	}
	sum := sha256.Sum256(clean)
	a.SHA256 = hex.EncodeToString(sum[:])
	a.File = fmt.Sprintf("%s-%02d.jpg", id, index+1)
	a.MediaID = "m_real_" + a.SHA256[:24]
	a.Key = "runjie-sofa/cases/2026-11/" + a.SHA256 + ".jpg"
	a.Width = info.Width
	a.Height = info.Height
	a.Size = int64(len(clean))
	if err = os.WriteFile(filepath.Join(output, a.File), clean, 0644); err != nil {
		return a, err
	}
	if err = files.Put(ctx, a.Key, "image/jpeg", bytes.NewReader(clean)); err != nil {
		return a, err
	}
	return a, nil
}
func apply(ctx context.Context, db *sql.DB, c config.Config, files storage.Storage, entries []entry, assets []prepared, output string) error {
	grouped := map[string][]prepared{}
	for _, a := range assets {
		if filepath.Base(a.File) != a.File {
			return errors.New("invalid prepared path")
		}
		raw, err := os.ReadFile(filepath.Join(output, a.File))
		if err != nil {
			return err
		}
		sum := sha256.Sum256(raw)
		if hex.EncodeToString(sum[:]) != a.SHA256 {
			return errors.New("prepared photo changed since review")
		}
		remote, err := files.Open(ctx, a.Key)
		if err != nil {
			return err
		}
		hash := sha256.New()
		_, err = io.Copy(hash, io.LimitReader(remote, 8*1024*1024+1))
		remote.Close()
		if err != nil {
			return err
		}
		if hex.EncodeToString(hash.Sum(nil)) != a.SHA256 {
			return errors.New("OSS differs from reviewed photo")
		}
		grouped[a.CaseID] = append(grouped[a.CaseID], a)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "SET LOCAL search_path=public"); err != nil {
		return err
	}
	var owner string
	if err = tx.QueryRowContext(ctx, `SELECT id FROM rj_users WHERE appid=$1 AND role='admin' ORDER BY created_at LIMIT 1`, c.AppID).Scan(&owner); err != nil {
		return fmt.Errorf("existing admin owner required: %w", err)
	}
	now := time.Now().UTC()
	for _, e := range entries {
		photos := grouped[e.ID]
		if len(photos) != len(e.Photos) {
			return fmt.Errorf("photo count mismatch: %s", e.ID)
		}
		item := domain.Content{ID: e.ID, Kind: "case", Title: e.Title, Category: e.Category, Style: e.Style, Location: e.Location, Dimensions: e.Dimensions, Color: e.Color, Description: e.Description, Available: true, Published: true, Sort: e.Sort, MediaIDs: []string{}, BeforeMediaIDs: []string{}, Images: []domain.Media{}, BeforeImages: []domain.Media{}, UpdatedAt: now}
		for _, a := range photos {
			m := domain.Media{ID: a.MediaID, OwnerID: owner, Purpose: "case", Key: a.Key, MIME: "image/jpeg", Size: a.Size, Width: a.Width, Height: a.Height, CreatedAt: now}
			data, err := json.Marshal(m)
			if err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO rj_media(id,owner_id,purpose,object_key,created_at,data) VALUES($1,$2,'case',$3,$4,$5) ON CONFLICT(id) DO NOTHING`, m.ID, owner, m.Key, now, data); err != nil {
				return err
			}
			item.MediaIDs = append(item.MediaIDs, m.ID)
		}
		data, err := json.Marshal(item)
		if err != nil {
			return err
		}
		// A repeated import preserves any subsequent edits from the admin editor.
		if _, err = tx.ExecContext(ctx, `INSERT INTO rj_content(id,kind,published,sort_order,updated_at,data) VALUES($1,'case',true,$2,$3,$4) ON CONFLICT(id) DO NOTHING`, e.ID, e.Sort, now, data); err != nil {
			return err
		}
	}
	// Hide only the three known generated demo cases; keep their rows for rollback.
	if _, err = tx.ExecContext(ctx, `UPDATE rj_content SET published=false,data=jsonb_set(data,'{published}','false'::jsonb) WHERE kind='case' AND id IN ('c_debug_case_cream','c_debug_case_modern','c_debug_case_retro') AND data->>'title' LIKE '【调试】%'`); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	fmt.Printf("Imported %d cases, %d photos (existing records preserved)\n", len(entries), len(assets))
	return nil
}
func verify(ctx context.Context, c config.Config, entries []entry, assets []prepared) error {
	repo, err := store.OpenPostgres(ctx, c.DatabaseURL)
	if err != nil {
		return err
	}
	defer repo.Close()
	handler := api.New(c, repo, storage.New(c)).Handler()
	for _, e := range entries {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/content/"+e.ID, nil))
		if w.Code != 200 {
			return fmt.Errorf("detail API failed: %s (%d)", e.ID, w.Code)
		}
		var item domain.Content
		if err = json.Unmarshal(w.Body.Bytes(), &item); err != nil {
			return err
		}
		if item.Style == "" || item.Location == "" || len(item.Images) != len(e.Photos) || item.Images[0].URL == "" || item.Images[0].ThumbnailURL == "" {
			return fmt.Errorf("incomplete case: %s", e.ID)
		}
	}
	list := httptest.NewRecorder()
	handler.ServeHTTP(list, httptest.NewRequest(http.MethodGet, "/api/content?kind=case", nil))
	if list.Code != 200 {
		return errors.New("case list API failed")
	}
	client := &http.Client{Timeout: 30 * time.Second}
	for _, a := range assets {
		for _, thumb := range []bool{false, true} {
			url, err := storage.New(c).SignedURL(ctx, a.Key, thumb)
			if err != nil {
				return err
			}
			r, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
			if err != nil {
				return err
			}
			response, err := client.Do(r)
			if err != nil {
				return err
			}
			data, readErr := io.ReadAll(io.LimitReader(response.Body, 8*1024*1024+1))
			response.Body.Close()
			cfg, _, decodeErr := image.DecodeConfig(bytes.NewReader(data))
			if response.StatusCode != 200 || readErr != nil || decodeErr != nil || cfg.Width <= 0 {
				return fmt.Errorf("signed photo or thumbnail failed: %s", a.MediaID)
			}
			if !thumb {
				// A RAM account may upload private objects without permission to read ACLs.
				// Check anonymous access directly instead of requesting wider permissions.
				u, err := unsignedURL(url)
				if err != nil {
					return err
				}
				request, err := http.NewRequestWithContext(ctx, http.MethodHead, u, nil)
				if err != nil {
					return err
				}
				unsigned, err := client.Do(request)
				if err != nil {
					return err
				}
				unsigned.Body.Close()
				if unsigned.StatusCode != http.StatusForbidden {
					return fmt.Errorf("anonymous image access not denied: %s (%d)", a.MediaID, unsigned.StatusCode)
				}
			}
		}
	}
	fmt.Printf("PASS: %d case detail APIs; %d private OSS photos and thumbnails\n", len(entries), len(assets))
	return nil
}

func unsignedURL(signed string) (string, error) {
	u, err := url.Parse(signed)
	if err != nil {
		return "", err
	}
	u.RawQuery = ""
	return u.String(), nil
}
