package store

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	_ "github.com/jackc/pgx/v5/stdlib"
	"runjie-sofa-interface/internal/domain"
	"strings"
	"time"
)

//go:embed schema.sql
var schema string

type Postgres struct{ db *sql.DB }

func OpenPostgres(ctx context.Context, url string) (*Postgres, error) {
	return openPostgres(ctx, url, true)
}

// OpenRuntimePostgres uses a pre-migrated database and rejects elevated roles.
func OpenRuntimePostgres(ctx context.Context, url string) (*Postgres, error) {
	return openPostgres(ctx, url, false)
}

func openPostgres(ctx context.Context, url string, migrate bool) (*Postgres, error) {
	db, e := sql.Open("pgx", url)
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(30 * time.Minute)
	if e = db.PingContext(ctx); e != nil {
		db.Close()
		return nil, e
	}
	if migrate {
		_, e = db.ExecContext(ctx, schema)
	} else {
		e = verifyRuntimeRole(ctx, db)
	}
	if e != nil {
		db.Close()
		return nil, e
	}
	return &Postgres{db}, nil
}
func verifyRuntimeRole(ctx context.Context, db *sql.DB) error {
	var elevated, ready bool
	const query = `SELECT rolsuper OR rolcreaterole OR rolcreatedb OR rolreplication OR rolbypassrls,
		to_regclass('rj_orders') IS NOT NULL AND to_regclass('rj_media_upload_usage') IS NOT NULL
		AND to_regclass('rj_case_reactions') IS NOT NULL AND to_regclass('rj_case_comments') IS NOT NULL
		AND to_regclass('rj_blocked_users') IS NOT NULL AND to_regclass('rj_moderation_logs') IS NOT NULL
		FROM pg_roles WHERE rolname = current_user`
	if err := db.QueryRowContext(ctx, query).Scan(&elevated, &ready); err != nil {
		return err
	}
	if elevated {
		return errors.New("production database connection must use a restricted application role")
	}
	if !ready {
		return errors.New("production database schema has not been migrated")
	}
	if err := db.QueryRowContext(ctx, `SELECT has_schema_privilege(current_user, current_schema(), 'CREATE')
		OR has_column_privilege(current_user, 'rj_users', 'role', 'UPDATE')`).Scan(&elevated); err != nil {
		return err
	}
	if elevated {
		return errors.New("production database role cannot create tables or change application user roles")
	}
	return nil
}

func (p *Postgres) Ready(ctx context.Context) error { return p.db.PingContext(ctx) }
func (p *Postgres) Close() error                    { return p.db.Close() }
func translate(e error) error {
	if errors.Is(e, sql.ErrNoRows) {
		return ErrNotFound
	}
	return e
}
func scanUser(row *sql.Row) (domain.User, error) {
	var u domain.User
	var union sql.NullString
	e := row.Scan(&u.ID, &u.AppID, &u.OpenID, &union, &u.Role, &u.CreatedAt)
	u.UnionID = union.String
	return u, translate(e)
}
func (p *Postgres) Login(ctx context.Context, u domain.User) (domain.User, error) {
	return scanUser(p.db.QueryRowContext(ctx, `INSERT INTO rj_users(id,appid,openid,unionid) VALUES($1,$2,$3,NULLIF($4,'')) ON CONFLICT(appid,openid) DO UPDATE SET unionid=COALESCE(NULLIF(EXCLUDED.unionid,''),rj_users.unionid),last_login_at=now() RETURNING id,appid,openid,unionid,role,created_at`, u.ID, u.AppID, u.OpenID, u.UnionID))
}
func (p *Postgres) User(ctx context.Context, id string) (domain.User, error) {
	return scanUser(p.db.QueryRowContext(ctx, `SELECT id,appid,openid,unionid,role,created_at FROM rj_users WHERE id=$1`, id))
}
func (p *Postgres) SetRole(ctx context.Context, id, role string) error {
	r, e := p.db.ExecContext(ctx, `UPDATE rj_users SET role=$1 WHERE id=$2`, role, id)
	if e != nil {
		return e
	}
	n, _ := r.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}
func (p *Postgres) PutSession(ctx context.Context, h string, s domain.Session) error {
	_, e := p.db.ExecContext(ctx, `INSERT INTO rj_sessions VALUES($1,$2,$3)`, h, s.UserID, s.ExpiresAt)
	return e
}
func (p *Postgres) DeleteExpiredSessions(ctx context.Context) error {
	_, err := p.db.ExecContext(ctx, `DELETE FROM rj_sessions WHERE token_hash IN
		(SELECT token_hash FROM rj_sessions WHERE expires_at < now() ORDER BY expires_at LIMIT 1000)`)
	return err
}
func (p *Postgres) Session(ctx context.Context, h string) (domain.Session, error) {
	var s domain.Session
	e := p.db.QueryRowContext(ctx, `SELECT user_id,expires_at FROM rj_sessions WHERE token_hash=$1`, h).Scan(&s.UserID, &s.ExpiresAt)
	return s, translate(e)
}
func (p *Postgres) DeleteSession(ctx context.Context, hash string) error {
	_, e := p.db.ExecContext(ctx, `DELETE FROM rj_sessions WHERE token_hash=$1`, hash)
	return e
}
func readJSON[T any](row *sql.Row) (T, error) {
	var v T
	var b []byte
	if e := row.Scan(&b); e != nil {
		return v, translate(e)
	}
	e := json.Unmarshal(b, &v)
	return v, e
}
func readList[T any](rows *sql.Rows, e error) ([]T, error) {
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	list := []T{}
	for rows.Next() {
		var b []byte
		var v T
		if e = rows.Scan(&b); e != nil {
			return nil, e
		}
		if e = json.Unmarshal(b, &v); e != nil {
			return nil, e
		}
		list = append(list, v)
	}
	return list, rows.Err()
}
func (p *Postgres) Settings(ctx context.Context) (domain.Settings, error) {
	v, e := readJSON[domain.Settings](p.db.QueryRowContext(ctx, `SELECT data FROM rj_settings WHERE id=1`))
	if errors.Is(e, ErrNotFound) {
		return domain.DefaultSettings(), nil
	}
	return v, e
}
func (p *Postgres) PutSettings(ctx context.Context, v domain.Settings) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	_, e = p.db.ExecContext(ctx, `INSERT INTO rj_settings VALUES(1,$1) ON CONFLICT(id) DO UPDATE SET data=EXCLUDED.data`, b)
	return e
}
func (p *Postgres) Carousel(ctx context.Context) ([]domain.CarouselSlide, error) {
	slides, e := readJSON[[]domain.CarouselSlide](p.db.QueryRowContext(ctx, `SELECT data FROM rj_home_carousel WHERE id=1`))
	if errors.Is(e, ErrNotFound) {
		return []domain.CarouselSlide{}, nil
	}
	return slides, e
}
func (p *Postgres) PutCarousel(ctx context.Context, slides []domain.CarouselSlide) error {
	data, e := json.Marshal(slides)
	if e != nil {
		return e
	}
	_, e = p.db.ExecContext(ctx, `INSERT INTO rj_home_carousel VALUES(1,$1) ON CONFLICT(id) DO UPDATE SET data=EXCLUDED.data`, data)
	return e
}
func (p *Postgres) Contents(ctx context.Context, kind string, all bool) ([]domain.Content, error) {
	return p.ContentPage(ctx, kind, all, false, Page{})
}
func (p *Postgres) ContentPage(ctx context.Context, kind string, all, hideFixtures bool, page Page) ([]domain.Content, error) {
	f := page.Content
	source := "SELECT data FROM rj_content"
	order := "sort_order, updated_at DESC, id"
	if kind == "case" && !all {
		source = `SELECT data || jsonb_build_object('likeCount', COALESCE(likes.total, 0))
			FROM rj_content LEFT JOIN (
				SELECT case_id, count(*) AS total FROM rj_case_reactions WHERE liked GROUP BY case_id
			) likes ON likes.case_id = rj_content.id`
		// Negative sort values retain their pin order. Only ordinary cases compete on likes.
		order = `(sort_order < 0) DESC, CASE WHEN sort_order >= 0 THEN COALESCE(likes.total, 0) END DESC, ` + order
	}
	rows, err := p.db.QueryContext(ctx, source+`
		WHERE kind=$1 AND ($2 OR published) AND data->>'deletedAt' IS NULL AND (NOT $3 OR left(id, 8) <> 'c_debug_')
		AND ($6='' OR data->>'category'=$6) AND ($7='' OR data->>'style'=$7)
		AND ($8='' OR published=($8='published'))
		AND NOT EXISTS (SELECT 1 FROM unnest($9::text[]) AS words(word)
			WHERE strpos(lower(concat_ws(' ', data->>'title', data->>'category', data->>'style', data->>'color',
				data->>'fabricCode', data->>'material', CASE WHEN $2 THEN data->>'location' END)), words.word)=0)
		ORDER BY `+order+` LIMIT NULLIF($4, 0) OFFSET $5`, kind, all, hideFixtures, page.Limit, page.Offset,
		f.Category, f.Style, f.Publication, strings.Fields(strings.ToLower(page.Search)))
	return readList[domain.Content](rows, err)
}
func (p *Postgres) ContentStyles(ctx context.Context, hideFixtures bool) ([]string, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT DISTINCT data->>'style' AS style FROM rj_content
		WHERE kind='case' AND published AND data->>'deletedAt' IS NULL AND (NOT $1 OR left(id,8)<>'c_debug_')
		AND COALESCE(data->>'style','') <> '' ORDER BY style`, hideFixtures)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	styles := []string{}
	for rows.Next() {
		var style string
		if err := rows.Scan(&style); err != nil {
			return nil, err
		}
		styles = append(styles, style)
	}
	return styles, rows.Err()
}
func (p *Postgres) Content(ctx context.Context, id string) (domain.Content, error) {
	return readJSON[domain.Content](p.db.QueryRowContext(ctx, `SELECT data FROM rj_content WHERE id=$1 AND data->>'deletedAt' IS NULL`, id))
}
func (p *Postgres) PutContent(ctx context.Context, v domain.Content) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	result, e := p.db.ExecContext(ctx, `INSERT INTO rj_content VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT(id) DO UPDATE
		SET kind=EXCLUDED.kind,published=EXCLUDED.published,sort_order=EXCLUDED.sort_order,updated_at=EXCLUDED.updated_at,data=EXCLUDED.data
		WHERE rj_content.data->>'deletedAt' IS NULL`, v.ID, v.Kind, v.Published, v.Sort, v.UpdatedAt, b)
	if e != nil {
		return e
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
func (p *Postgres) DeleteCase(ctx context.Context, id string) error {
	result, err := p.db.ExecContext(ctx, `UPDATE rj_content SET published=false,
		data=data || jsonb_build_object('published',false,'deletedAt',COALESCE(data->>'deletedAt',now()::text))
		WHERE id=$1 AND kind='case'`, id)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Provider key and owner are separate columns: the public JSON model intentionally omits them.
func (p *Postgres) Media(ctx context.Context, id string) (domain.Media, error) {
	return scanMedia(p.db.QueryRowContext(ctx, `SELECT data,owner_id,object_key FROM rj_media WHERE id=$1`, id))
}
func scanMedia(row interface{ Scan(...any) error }) (domain.Media, error) {
	var m domain.Media
	var b []byte
	var owner, key string
	e := row.Scan(&b, &owner, &key)
	if e != nil {
		return m, translate(e)
	}
	e = json.Unmarshal(b, &m)
	m.OwnerID = owner
	m.Key = key
	return m, e
}
func (p *Postgres) MediaByIDs(ctx context.Context, ids []string) (map[string]domain.Media, error) {
	result := make(map[string]domain.Media, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	rows, err := p.db.QueryContext(ctx, `SELECT data,owner_id,object_key FROM rj_media WHERE id=ANY($1::text[])`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		m, err := scanMedia(rows)
		if err != nil {
			return nil, err
		}
		result[m.ID] = m
	}
	return result, rows.Err()
}
func (p *Postgres) PutMedia(ctx context.Context, v domain.Media) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	_, e = p.db.ExecContext(ctx, `INSERT INTO rj_media VALUES($1,$2,$3,$4,$5,$6)`, v.ID, v.OwnerID, v.Purpose, v.Key, v.CreatedAt, b)
	return e
}
func (p *Postgres) UploadUsage(ctx context.Context, owner, purpose string, since time.Time) (int, int64, error) {
	var count int
	var size int64
	err := p.db.QueryRowContext(ctx, `SELECT count(*), coalesce(sum((data->>'size')::bigint), 0)::bigint
		FROM rj_media WHERE owner_id=$1 AND purpose=$2 AND created_at >= $3`, owner, purpose, since).Scan(&count, &size)
	return count, size, err
}
func (p *Postgres) DeleteMedia(ctx context.Context, id string) error {
	_, e := p.db.ExecContext(ctx, `DELETE FROM rj_media WHERE id=$1`, id)
	return e
}
func (p *Postgres) Orders(ctx context.Context, user string) ([]domain.Order, error) {
	rows, e := p.db.QueryContext(ctx, `SELECT data FROM rj_orders WHERE ($1='' OR user_id=$1) ORDER BY created_at DESC`, user)
	return readList[domain.Order](rows, e)
}

const orderFollowUp = `COALESCE(data->>'followUp','')`
const orderHasReply = `COALESCE(data->'replies'->(-1) <> 'null'::jsonb, false)`
const orderNeedsFollowUp = `(` + orderFollowUp + `='customer_updated' OR (` + orderFollowUp + `='' AND NOT ` + orderHasReply + `))`

func (p *Postgres) PendingOrderCount(ctx context.Context) (int, error) {
	var count int
	err := p.db.QueryRowContext(ctx, `SELECT count(*) FROM rj_orders WHERE `+orderNeedsFollowUp).Scan(&count)
	return count, err
}

func (p *Postgres) OrderPage(ctx context.Context, user string, page Page, compact bool) ([]domain.Order, error) {
	const summary = `SELECT (data - ARRAY['quotes','events','replies','images','location']) ||
		jsonb_build_object('replies', CASE WHEN data->'replies'->(-1) IS NULL
			THEN '[]'::jsonb ELSE jsonb_build_array(data->'replies'->(-1)) END)
		FROM rj_orders`
	query := `SELECT data FROM rj_orders`
	if compact {
		query = summary
	}
	return readList[domain.Order](p.db.QueryContext(ctx, query+`
		WHERE ($1='' OR user_id=$1)
		AND CASE $4 WHEN '' THEN true WHEN 'follow-up' THEN `+orderNeedsFollowUp+`
			WHEN 'replied' THEN `+orderHasReply+` WHEN 'unreplied' THEN NOT `+orderHasReply+`
			ELSE `+orderFollowUp+`=$4 END
		AND NOT EXISTS (SELECT 1 FROM unnest($5::text[]) AS words(word)
			WHERE strpos(lower(concat_ws(' ', data->>'name', data->>'phone', data->>'village', id, data->>'needs',
				CASE WHEN $1='' THEN data->>'internalNote' END)), words.word)=0)
		ORDER BY created_at DESC,id DESC LIMIT $2 OFFSET $3`, user, page.Limit, page.Offset, page.FollowUp,
		strings.Fields(strings.ToLower(page.Search))))
}
func (p *Postgres) OrderHasMedia(ctx context.Context, orderID, mediaID string) (bool, error) {
	var found bool
	err := p.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM rj_orders WHERE id=$1 AND data->'mediaIds' ? $2)`, orderID, mediaID).Scan(&found)
	return found, err
}
func (p *Postgres) Order(ctx context.Context, id string) (domain.Order, error) {
	return readJSON[domain.Order](p.db.QueryRowContext(ctx, `SELECT data FROM rj_orders WHERE id=$1`, id))
}
func (p *Postgres) OrderByRequestKey(ctx context.Context, userID, requestKey string) (domain.Order, error) {
	return readJSON[domain.Order](p.db.QueryRowContext(ctx, `SELECT data FROM rj_orders WHERE user_id=$1 AND request_key=$2`, userID, requestKey))
}
func (p *Postgres) CreateOrder(ctx context.Context, v domain.Order) (domain.Order, error) {
	b, e := json.Marshal(v)
	if e != nil {
		return v, e
	}
	saved, e := readJSON[domain.Order](p.db.QueryRowContext(ctx, `INSERT INTO rj_orders VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT(user_id,request_key) DO UPDATE SET request_key=EXCLUDED.request_key RETURNING data`, v.ID, v.UserID, v.RequestKey, v.Status, v.Version, v.CreatedAt, b))
	return saved, e
}
func (p *Postgres) UpdateOrder(ctx context.Context, v domain.Order, expected int) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	r, e := p.db.ExecContext(ctx, `UPDATE rj_orders SET status=$1,version=$2,data=$3 WHERE id=$4 AND version=$5`, v.Status, v.Version, b, v.ID, expected)
	if e != nil {
		return e
	}
	n, _ := r.RowsAffected()
	if n == 0 {
		return ErrConflict
	}
	return nil
}
