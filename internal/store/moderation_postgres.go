package store

import (
	"context"
	"database/sql"
	"errors"
	"runjie-sofa-interface/internal/domain"
	"strings"
	"time"
)

func (p *Postgres) IsUserBlocked(ctx context.Context, userID string) (bool, string, error) {
	if userID == "" {
		return false, "", nil
	}
	var reason string
	err := p.db.QueryRowContext(ctx, `SELECT reason FROM rj_blocked_users WHERE user_id=$1`, userID).Scan(&reason)
	if errors.Is(err, sql.ErrNoRows) {
		return false, "", nil
	}
	if err != nil {
		return false, "", err
	}
	return true, reason, nil
}

func (p *Postgres) BlockedUserMap(ctx context.Context, userIDs []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(userIDs) == 0 {
		return out, nil
	}
	rows, err := p.db.QueryContext(ctx, `SELECT user_id FROM rj_blocked_users WHERE user_id=ANY($1::text[])`, userIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

func (p *Postgres) SetUserBlocked(ctx context.Context, userID string, blocked bool, reason, blockedBy string) error {
	if !blocked {
		_, err := p.db.ExecContext(ctx, `DELETE FROM rj_blocked_users WHERE user_id=$1`, userID)
		return err
	}
	tag := domain.VisitorTag(userID)
	_, err := p.db.ExecContext(ctx, `INSERT INTO rj_blocked_users(user_id,user_tag,reason,blocked_at,blocked_by)
		VALUES($1,$2,$3,now(),$4)
		ON CONFLICT(user_id) DO UPDATE SET user_tag=EXCLUDED.user_tag,reason=EXCLUDED.reason,blocked_at=now(),blocked_by=EXCLUDED.blocked_by`,
		userID, tag, reason, blockedBy)
	return err
}

func (p *Postgres) BlockedUsers(ctx context.Context, search string) ([]domain.BlockedUser, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT b.user_id,COALESCE(NULLIF(b.user_tag,''), ''),COALESCE(u.openid,''),b.reason,b.blocked_at,b.blocked_by
		FROM rj_blocked_users b
		LEFT JOIN rj_users u ON u.id=b.user_id
		WHERE NOT EXISTS (SELECT 1 FROM unnest($1::text[]) AS words(word)
			WHERE strpos(lower(concat_ws(' ', b.user_id, b.user_tag, COALESCE(u.openid,''), b.reason)), words.word)=0)
		ORDER BY b.blocked_at DESC, b.user_id ASC LIMIT 200`,
		strings.Fields(strings.ToLower(search)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []domain.BlockedUser{}
	for rows.Next() {
		var u domain.BlockedUser
		if err := rows.Scan(&u.UserID, &u.UserTag, &u.OpenID, &u.Reason, &u.BlockedAt, &u.BlockedBy); err != nil {
			return nil, err
		}
		if u.UserTag == "" {
			u.UserTag = domain.VisitorTag(u.UserID)
		}
		items = append(items, u)
	}
	return items, rows.Err()
}

func (p *Postgres) CreateModerationLog(ctx context.Context, entry domain.ModerationLog) error {
	if entry.UserTag == "" {
		entry.UserTag = domain.VisitorTag(entry.UserID)
	}
	_, err := p.db.ExecContext(ctx, `INSERT INTO rj_moderation_logs(id,user_id,user_tag,openid,client_ip,scene,reason,excerpt,created_at)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		entry.ID, entry.UserID, entry.UserTag, entry.OpenID, entry.ClientIP, entry.Scene, entry.Reason, entry.Excerpt, entry.CreatedAt)
	return err
}

func (p *Postgres) ModerationLogs(ctx context.Context, page Page) ([]domain.ModerationLog, error) {
	rows, err := p.db.QueryContext(ctx, `SELECT id,user_id,user_tag,openid,client_ip,scene,reason,excerpt,created_at
		FROM rj_moderation_logs
		WHERE NOT EXISTS (SELECT 1 FROM unnest($3::text[]) AS words(word)
			WHERE strpos(lower(concat_ws(' ', user_id, user_tag, openid, client_ip, scene, reason, excerpt)), words.word)=0)
		ORDER BY created_at DESC, id DESC LIMIT $1 OFFSET $2`,
		page.Limit, page.Offset, strings.Fields(strings.ToLower(page.Search)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []domain.ModerationLog{}
	for rows.Next() {
		var item domain.ModerationLog
		if err := rows.Scan(&item.ID, &item.UserID, &item.UserTag, &item.OpenID, &item.ClientIP, &item.Scene, &item.Reason, &item.Excerpt, &item.CreatedAt); err != nil {
			return nil, err
		}
		if item.UserTag == "" {
			item.UserTag = domain.VisitorTag(item.UserID)
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (p *Postgres) UserEvidence(ctx context.Context, userID string) (domain.UserEvidence, error) {
	u, err := p.User(ctx, userID)
	if err != nil {
		return domain.UserEvidence{}, err
	}
	ev := domain.UserEvidence{
		UserID:         u.ID,
		UserTag:        domain.VisitorTag(u.ID),
		OpenID:         u.OpenID,
		CreatedAt:      u.CreatedAt,
		Orders:         []domain.EvidenceOrderSummary{},
		Comments:       []domain.EvidenceCommentSummary{},
		ModerationLogs: []domain.ModerationLog{},
	}
	var blockReason string
	var blockedAt time.Time
	err = p.db.QueryRowContext(ctx, `SELECT reason, blocked_at FROM rj_blocked_users WHERE user_id=$1`, u.ID).Scan(&blockReason, &blockedAt)
	if err == nil {
		ev.Blocked = true
		ev.BlockReason = blockReason
		ev.BlockedAt = &blockedAt
	} else if !errors.Is(err, sql.ErrNoRows) {
		return domain.UserEvidence{}, err
	}

	orders, err := p.OrderPage(ctx, u.ID, Page{Limit: 50}, false)
	if err != nil {
		return domain.UserEvidence{}, err
	}
	for _, o := range orders {
		place := o.Village
		if place == "" && o.Location != nil {
			place = o.Location.Name
		}
		ev.Orders = append(ev.Orders, domain.EvidenceOrderSummary{
			ID:        o.ID,
			Name:      o.Name,
			Phone:     o.Phone,
			Village:   place,
			Needs:     o.Needs,
			SubmitIP:  o.SubmitIP,
			CreatedAt: o.CreatedAt,
		})
	}

	cRows, err := p.db.QueryContext(ctx, `SELECT c.id,c.case_id,COALESCE(k.data->>'title',''),c.body,c.deleted_at IS NOT NULL,c.created_at
		FROM rj_case_comments c LEFT JOIN rj_content k ON k.id=c.case_id
		WHERE c.user_id=$1 ORDER BY c.created_at DESC, c.id DESC LIMIT 50`, u.ID)
	if err != nil {
		return domain.UserEvidence{}, err
	}
	defer cRows.Close()
	for cRows.Next() {
		var cm domain.EvidenceCommentSummary
		if err := cRows.Scan(&cm.ID, &cm.CaseID, &cm.CaseTitle, &cm.Text, &cm.Deleted, &cm.CreatedAt); err != nil {
			return domain.UserEvidence{}, err
		}
		ev.Comments = append(ev.Comments, cm)
	}
	if err := cRows.Err(); err != nil {
		return domain.UserEvidence{}, err
	}

	mRows, err := p.db.QueryContext(ctx, `SELECT id,user_id,user_tag,openid,client_ip,scene,reason,excerpt,created_at
		FROM rj_moderation_logs WHERE user_id=$1 ORDER BY created_at DESC, id DESC LIMIT 50`, u.ID)
	if err != nil {
		return domain.UserEvidence{}, err
	}
	defer mRows.Close()
	for mRows.Next() {
		var item domain.ModerationLog
		if err := mRows.Scan(&item.ID, &item.UserID, &item.UserTag, &item.OpenID, &item.ClientIP, &item.Scene, &item.Reason, &item.Excerpt, &item.CreatedAt); err != nil {
			return domain.UserEvidence{}, err
		}
		if item.UserTag == "" {
			item.UserTag = domain.VisitorTag(item.UserID)
		}
		item.UserBlocked = ev.Blocked
		ev.ModerationLogs = append(ev.ModerationLogs, item)
	}
	return ev, mRows.Err()
}
