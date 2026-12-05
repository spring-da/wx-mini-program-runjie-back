package store

import (
	"context"
	"runjie-sofa-interface/internal/domain"
	"sort"
	"time"
)

func (m *Memory) IsUserBlocked(_ context.Context, userID string) (bool, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.blockedUsers == nil {
		return false, "", nil
	}
	entry, ok := m.blockedUsers[userID]
	if !ok {
		return false, "", nil
	}
	return true, entry.Reason, nil
}

func (m *Memory) BlockedUserMap(_ context.Context, userIDs []string) (map[string]bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]bool{}
	for _, id := range userIDs {
		if m.blockedUsers != nil {
			if _, ok := m.blockedUsers[id]; ok {
				out[id] = true
			}
		}
	}
	return out, nil
}

func (m *Memory) SetUserBlocked(_ context.Context, userID string, blocked bool, reason, blockedBy string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.blockedUsers == nil {
		m.blockedUsers = map[string]domain.BlockedUser{}
	}
	if !blocked {
		delete(m.blockedUsers, userID)
		return nil
	}
	openid := m.users[userID].OpenID
	m.blockedUsers[userID] = domain.BlockedUser{
		UserID:    userID,
		UserTag:   domain.VisitorTag(userID),
		OpenID:    openid,
		Reason:    reason,
		BlockedAt: time.Now().UTC(),
		BlockedBy: blockedBy,
	}
	return nil
}

func (m *Memory) BlockedUsers(_ context.Context, search string) ([]domain.BlockedUser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	items := []domain.BlockedUser{}
	for _, b := range m.blockedUsers {
		openid := b.OpenID
		if openid == "" {
			openid = m.users[b.UserID].OpenID
		}
		b.OpenID = openid
		if b.UserTag == "" {
			b.UserTag = domain.VisitorTag(b.UserID)
		}
		if matchesWords(search, b.UserID, b.UserTag, openid, b.Reason) {
			items = append(items, b)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].BlockedAt.Equal(items[j].BlockedAt) {
			return items[i].UserID < items[j].UserID
		}
		return items[i].BlockedAt.After(items[j].BlockedAt)
	})
	if len(items) > 200 {
		items = items[:200]
	}
	return clone(items), nil
}

func (m *Memory) CreateModerationLog(_ context.Context, entry domain.ModerationLog) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry.UserTag == "" {
		entry.UserTag = domain.VisitorTag(entry.UserID)
	}
	m.moderationLogs = append(m.moderationLogs, entry)
	return nil
}

func (m *Memory) ModerationLogs(_ context.Context, page Page) ([]domain.ModerationLog, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rows := []domain.ModerationLog{}
	for _, entry := range m.moderationLogs {
		if entry.UserTag == "" {
			entry.UserTag = domain.VisitorTag(entry.UserID)
		}
		if matchesWords(page.Search, entry.UserID, entry.UserTag, entry.OpenID, entry.ClientIP, entry.Scene, entry.Reason, entry.Excerpt) {
			rows = append(rows, entry)
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].CreatedAt.Equal(rows[j].CreatedAt) {
			return rows[i].ID > rows[j].ID
		}
		return rows[i].CreatedAt.After(rows[j].CreatedAt)
	})
	return clone(pageSlice(rows, page)), nil
}

func (m *Memory) UserEvidence(_ context.Context, userID string) (domain.UserEvidence, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[userID]
	if !ok {
		return domain.UserEvidence{}, ErrNotFound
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
	if m.blockedUsers != nil {
		if b, ok := m.blockedUsers[u.ID]; ok {
			ev.Blocked = true
			ev.BlockReason = b.Reason
			t := b.BlockedAt
			ev.BlockedAt = &t
		}
	}

	var orders []domain.Order
	for _, o := range m.orders {
		if o.UserID == u.ID {
			orders = append(orders, o)
		}
	}
	sort.Slice(orders, func(i, j int) bool {
		if orders[i].CreatedAt.Equal(orders[j].CreatedAt) {
			return orders[i].ID > orders[j].ID
		}
		return orders[i].CreatedAt.After(orders[j].CreatedAt)
	})
	if len(orders) > 50 {
		orders = orders[:50]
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

	var comments []domain.CaseComment
	for _, c := range m.comments {
		if c.UserID == u.ID {
			comments = append(comments, c)
		}
	}
	sort.Slice(comments, func(i, j int) bool {
		if comments[i].CreatedAt.Equal(comments[j].CreatedAt) {
			return comments[i].ID > comments[j].ID
		}
		return comments[i].CreatedAt.After(comments[j].CreatedAt)
	})
	if len(comments) > 50 {
		comments = comments[:50]
	}
	for _, c := range comments {
		ev.Comments = append(ev.Comments, domain.EvidenceCommentSummary{
			ID:        c.ID,
			CaseID:    c.CaseID,
			CaseTitle: m.contents[c.CaseID].Title,
			Text:      c.Text,
			Deleted:   c.Deleted,
			CreatedAt: c.CreatedAt,
		})
	}

	var logs []domain.ModerationLog
	for _, entry := range m.moderationLogs {
		if entry.UserID == u.ID {
			entry.UserBlocked = ev.Blocked
			logs = append(logs, entry)
		}
	}
	sort.Slice(logs, func(i, j int) bool {
		if logs[i].CreatedAt.Equal(logs[j].CreatedAt) {
			return logs[i].ID > logs[j].ID
		}
		return logs[i].CreatedAt.After(logs[j].CreatedAt)
	})
	if len(logs) > 50 {
		logs = logs[:50]
	}
	ev.ModerationLogs = logs
	return clone(ev), nil
}
