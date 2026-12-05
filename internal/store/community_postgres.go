package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"runjie-sofa-interface/internal/domain"
	"strings"
	"time"
)

func (p *Postgres) AdminComments(ctx context.Context, page Page) ([]domain.AdminCaseComment, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT c.id,c.case_id,c.user_id,c.request_key,COALESCE(c.parent_id,''),
		c.author,c.merchant,c.body,c.created_at,c.deleted_at IS NOT NULL,COALESCE(k.data->>'title','')
		FROM rj_case_comments c
		JOIN rj_content k ON k.id=c.case_id AND k.data->>'deletedAt' IS NULL
		WHERE c.deleted_at IS NULL AND k.kind='case'
		AND ($3='' OR ($3='merchant' AND c.merchant) OR ($3='visitor' AND NOT c.merchant))
		AND NOT EXISTS (SELECT 1 FROM unnest($4::text[]) AS words(word)
			WHERE strpos(lower(concat_ws(' ', c.body, c.author, COALESCE(k.data->>'title',''))), words.word)=0)
		ORDER BY c.created_at DESC,c.id DESC LIMIT $1 OFFSET $2`,
		page.Limit, page.Offset, page.CommentRole, strings.Fields(strings.ToLower(page.Search)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	comments := []domain.AdminCaseComment{}
	for rows.Next() {
		var c domain.CaseComment
		var caseTitle string
		if err := rows.Scan(&c.ID, &c.CaseID, &c.UserID, &c.RequestKey, &c.ParentID, &c.Author, &c.Merchant, &c.Text, &c.CreatedAt, &c.Deleted, &caseTitle); err != nil {
			return nil, translate(err)
		}
		comments = append(comments, domain.AdminCaseComment{
			CaseComment: c,
			CaseID:      c.CaseID,
			CaseTitle:   caseTitle,
			UserID:      c.UserID,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	parents := []string{}
	for _, item := range comments {
		if item.ParentID != "" {
			parents = append(parents, item.ParentID)
		}
	}
	if len(parents) == 0 {
		return comments, nil
	}
	parentRows, err := p.db.QueryContext(ctx, `SELECT id,CASE WHEN deleted_at IS NULL THEN author ELSE '已删除的评论' END
		FROM rj_case_comments WHERE id=ANY($1::text[])`, parents)
	if err != nil {
		return nil, err
	}
	defer parentRows.Close()
	names := map[string]string{}
	for parentRows.Next() {
		var id, name string
		if err := parentRows.Scan(&id, &name); err != nil {
			return nil, err
		}
		names[id] = name
	}
	for i := range comments {
		comments[i].ReplyTo = names[comments[i].ParentID]
	}
	return comments, parentRows.Err()
}

func (p *Postgres) CaseActivity(ctx context.Context, id, user string) (domain.CaseActivity, error) {
	a := domain.CaseActivity{}
	err := p.db.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM rj_case_reactions WHERE case_id=$1 AND liked),
		(SELECT count(*) FROM rj_case_reactions WHERE case_id=$1 AND favorited),
		(SELECT count(*) FROM rj_case_comments WHERE case_id=$1 AND deleted_at IS NULL),
		EXISTS(SELECT FROM rj_case_reactions WHERE case_id=$1 AND user_id=$2 AND liked),
		EXISTS(SELECT FROM rj_case_reactions WHERE case_id=$1 AND user_id=$2 AND favorited)`, id, user).
		Scan(&a.LikeCount, &a.FavoriteCount, &a.CommentCount, &a.Liked, &a.Favorited)
	return a, err
}

func (p *Postgres) beginPublicCase(ctx context.Context, id string) (*sql.Tx, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	var found string
	err = tx.QueryRowContext(ctx, `SELECT id FROM rj_content WHERE id=$1 AND kind='case' AND published
		AND data->>'deletedAt' IS NULL FOR SHARE`, id).Scan(&found)
	if err != nil {
		tx.Rollback()
		return nil, translate(err)
	}
	return tx, nil
}

func (p *Postgres) SetCaseReaction(ctx context.Context, id, user, kind string, active bool) error {
	tx, err := p.beginPublicCase(ctx, id)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if kind == "like" {
		_, err = tx.ExecContext(ctx, `INSERT INTO rj_case_reactions(case_id,user_id,liked) VALUES($1,$2,$3)
			ON CONFLICT(case_id,user_id) DO UPDATE SET liked=EXCLUDED.liked`, id, user, active)
	} else {
		_, err = tx.ExecContext(ctx, `INSERT INTO rj_case_reactions(case_id,user_id,favorited,favorited_at)
			VALUES($1,$2,$3,CASE WHEN $3 THEN now() END)
			ON CONFLICT(case_id,user_id) DO UPDATE SET favorited=EXCLUDED.favorited,
			favorited_at=CASE WHEN EXCLUDED.favorited AND NOT rj_case_reactions.favorited
				THEN now() ELSE rj_case_reactions.favorited_at END`, id, user, active)
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (p *Postgres) FavoriteCases(ctx context.Context, user string, page Page) ([]domain.Content, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT c.data FROM rj_case_reactions r
		JOIN rj_content c ON c.id=r.case_id WHERE r.user_id=$1 AND r.favorited
		AND c.published AND c.kind='case' AND c.data->>'deletedAt' IS NULL
		ORDER BY r.favorited_at DESC,r.case_id LIMIT $2 OFFSET $3`, user, page.Limit, page.Offset)
	return readList[domain.Content](rows, err)
}

const commentColumns = `id,case_id,user_id,request_key,COALESCE(parent_id,''),author,merchant,body,created_at,deleted_at IS NOT NULL`

type commentScanner interface{ Scan(...any) error }

func scanComment(row commentScanner) (domain.CaseComment, error) {
	c := domain.CaseComment{}
	err := row.Scan(&c.ID, &c.CaseID, &c.UserID, &c.RequestKey, &c.ParentID, &c.Author, &c.Merchant, &c.Text, &c.CreatedAt, &c.Deleted)
	return c, translate(err)
}

func (p *Postgres) CaseComments(ctx context.Context, id string, page Page) ([]domain.CaseComment, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT `+commentColumns+` FROM rj_case_comments
		WHERE case_id=$1 AND deleted_at IS NULL ORDER BY created_at DESC,id DESC LIMIT $2 OFFSET $3`, id, page.Limit, page.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	comments := []domain.CaseComment{}
	for rows.Next() {
		c, err := scanComment(rows)
		if err != nil {
			return nil, err
		}
		comments = append(comments, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Resolve the small page's reply labels in one query.
	parents := []string{}
	for _, c := range comments {
		if c.ParentID != "" {
			parents = append(parents, c.ParentID)
		}
	}
	if len(parents) == 0 {
		return comments, nil
	}
	parentRows, err := p.db.QueryContext(ctx, `SELECT id,CASE WHEN deleted_at IS NULL THEN author ELSE '已删除的评论' END
		FROM rj_case_comments WHERE case_id=$1 AND id=ANY($2::text[])`, id, parents)
	if err != nil {
		return nil, err
	}
	defer parentRows.Close()
	names := map[string]string{}
	for parentRows.Next() {
		var id, name string
		if err := parentRows.Scan(&id, &name); err != nil {
			return nil, err
		}
		names[id] = name
	}
	for i := range comments {
		comments[i].ReplyTo = names[comments[i].ParentID]
	}
	return comments, parentRows.Err()
}

func (p *Postgres) CaseComment(ctx context.Context, id, comment string) (domain.CaseComment, error) {
	return scanComment(p.db.QueryRowContext(ctx, `SELECT `+commentColumns+` FROM rj_case_comments WHERE case_id=$1 AND id=$2`, id, comment))
}

func (p *Postgres) CommentByRequestKey(ctx context.Context, user, key string) (domain.CaseComment, error) {
	return scanComment(p.db.QueryRowContext(ctx, `SELECT `+commentColumns+` FROM rj_case_comments WHERE user_id=$1 AND request_key=$2`, user, key))
}

func (p *Postgres) CreateCaseComment(ctx context.Context, c domain.CaseComment) (domain.CaseComment, error) {
	tx, err := p.beginPublicCase(ctx, c.CaseID)
	if err != nil {
		return c, err
	}
	defer tx.Rollback()
	if c.ParentID != "" {
		var found string
		err = tx.QueryRowContext(ctx, `SELECT id FROM rj_case_comments WHERE id=$1 AND case_id=$2
			AND deleted_at IS NULL FOR SHARE`, c.ParentID, c.CaseID).Scan(&found)
		if err != nil {
			return c, translate(err)
		}
	}
	saved, err := scanComment(tx.QueryRowContext(ctx, `INSERT INTO rj_case_comments
		(id,case_id,user_id,request_key,parent_id,author,merchant,body,created_at) VALUES($1,$2,$3,$4,NULLIF($5,''),$6,$7,$8,$9)
		ON CONFLICT(user_id,request_key) DO UPDATE SET request_key=EXCLUDED.request_key RETURNING `+commentColumns,
		c.ID, c.CaseID, c.UserID, c.RequestKey, c.ParentID, c.Author, c.Merchant, c.Text, c.CreatedAt))
	if err != nil {
		return c, err
	}
	return saved, tx.Commit()
}

func (p *Postgres) DeleteCaseComment(ctx context.Context, id, comment, user string, admin bool) error {
	result, err := p.db.ExecContext(ctx, `UPDATE rj_case_comments SET deleted_at=COALESCE(deleted_at,now())
		WHERE case_id=$1 AND id=$2 AND (user_id=$3 OR $4)`, id, comment, user, admin)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}

func (p *Postgres) AdminOverview(ctx context.Context, hideFixtures bool, recentSince time.Time, topLimit int) (domain.AdminOverview, error) {
	if topLimit <= 0 {
		topLimit = 3
	}
	pendingOrders, err := p.PendingOrderCount(ctx)
	if err != nil {
		return domain.AdminOverview{}, err
	}
	out := domain.AdminOverview{
		PendingOrders: pendingOrders,
		TopCases:      []domain.PopularCase{},
	}
	const statsQuery = `SELECT
		(SELECT count(*) FROM rj_content WHERE kind='case' AND published AND data->>'deletedAt' IS NULL AND (NOT $1 OR left(id, 8) <> 'c_debug_')),
		(SELECT count(*) FROM rj_content WHERE kind='case' AND NOT published AND data->>'deletedAt' IS NULL AND (NOT $1 OR left(id, 8) <> 'c_debug_')),
		(SELECT count(*) FROM rj_content WHERE kind='fabric' AND published AND data->>'deletedAt' IS NULL AND (NOT $1 OR left(id, 8) <> 'c_debug_')),
		(SELECT count(*) FROM rj_case_comments cm JOIN rj_content k ON k.id=cm.case_id
			WHERE cm.deleted_at IS NULL AND NOT cm.merchant AND cm.created_at >= $2
			AND k.kind='case' AND k.data->>'deletedAt' IS NULL AND (NOT $1 OR left(k.id, 8) <> 'c_debug_')),
		(SELECT count(*) FROM rj_case_reactions r JOIN rj_content k ON k.id=r.case_id
			WHERE r.liked AND k.kind='case' AND k.published AND k.data->>'deletedAt' IS NULL AND (NOT $1 OR left(k.id, 8) <> 'c_debug_')),
		(SELECT count(*) FROM rj_case_reactions r JOIN rj_content k ON k.id=r.case_id
			WHERE r.favorited AND k.kind='case' AND k.published AND k.data->>'deletedAt' IS NULL AND (NOT $1 OR left(k.id, 8) <> 'c_debug_'))`
	if err := p.db.QueryRowContext(ctx, statsQuery, hideFixtures, recentSince).Scan(
		&out.PublishedCases,
		&out.DraftCases,
		&out.PublishedFabrics,
		&out.RecentVisitorComments,
		&out.TotalLikes,
		&out.TotalFavorites,
	); err != nil {
		return domain.AdminOverview{}, err
	}
	const topQuery = `SELECT k.id, COALESCE(k.data->>'title',''), COALESCE(k.data->>'category',''),
		COALESCE(k.data->'mediaIds'->>0,''), k.sort_order,
		COALESCE(rx.likes, 0), COALESCE(rx.favorites, 0), COALESCE(cm.comments, 0)
		FROM rj_content k
		LEFT JOIN (
			SELECT case_id,
				count(*) FILTER (WHERE liked) AS likes,
				count(*) FILTER (WHERE favorited) AS favorites
			FROM rj_case_reactions GROUP BY case_id
		) rx ON rx.case_id = k.id
		LEFT JOIN (
			SELECT case_id, count(*) AS comments
			FROM rj_case_comments WHERE deleted_at IS NULL GROUP BY case_id
		) cm ON cm.case_id = k.id
		WHERE k.kind='case' AND k.published AND k.data->>'deletedAt' IS NULL
			AND (NOT $1 OR left(k.id, 8) <> 'c_debug_')
			AND (COALESCE(rx.likes, 0) + COALESCE(rx.favorites, 0) + COALESCE(cm.comments, 0)) > 0
		ORDER BY (COALESCE(rx.favorites, 0) * 2 + COALESCE(rx.likes, 0) + COALESCE(cm.comments, 0)) DESC,
			COALESCE(rx.favorites, 0) DESC, COALESCE(rx.likes, 0) DESC,
			k.sort_order ASC, k.updated_at DESC, k.id ASC
		LIMIT $2`
	rows, err := p.db.QueryContext(ctx, topQuery, hideFixtures, topLimit)
	if err != nil {
		return domain.AdminOverview{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var item domain.PopularCase
		if err := rows.Scan(
			&item.ID,
			&item.Title,
			&item.Category,
			&item.CoverMediaID,
			&item.Sort,
			&item.LikeCount,
			&item.FavoriteCount,
			&item.CommentCount,
		); err != nil {
			return domain.AdminOverview{}, err
		}
		out.TopCases = append(out.TopCases, item)
	}
	return out, rows.Err()
}

func (p *Postgres) SetContentPinned(ctx context.Context, id string, pinned bool) (domain.Content, error) {
	tx, err := p.db.BeginTx(ctx, nil)
	if err != nil {
		return domain.Content{}, err
	}
	defer tx.Rollback()
	c, err := readJSON[domain.Content](tx.QueryRowContext(ctx, `SELECT data FROM rj_content WHERE id=$1 AND data->>'deletedAt' IS NULL FOR UPDATE`, id))
	if err != nil {
		return domain.Content{}, err
	}
	if pinned {
		if c.Sort >= 0 {
			prev := c.Sort
			c.PinnedFromSort = &prev
		}
		var minSort int
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MIN(sort_order), 0) FROM rj_content WHERE kind=$1 AND data->>'deletedAt' IS NULL AND id<>$2`, c.Kind, id).Scan(&minSort); err != nil {
			return domain.Content{}, err
		}
		if minSort > 0 {
			minSort = 0
		}
		target := minSort - 10
		if minSort <= -2147483630 {
			target = -2147483640
		}
		c.Sort = target
	} else {
		target := 0
		if c.PinnedFromSort != nil && *c.PinnedFromSort >= 0 {
			target = *c.PinnedFromSort
		}
		c.Sort = target
		c.PinnedFromSort = nil
	}
	b, err := json.Marshal(c)
	if err != nil {
		return domain.Content{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE rj_content SET sort_order=$2, data=$3 WHERE id=$1`, id, c.Sort, b); err != nil {
		return domain.Content{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.Content{}, err
	}
	return c, nil
}
