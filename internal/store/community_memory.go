package store

import (
	"context"
	"runjie-sofa-interface/internal/domain"
	"sort"
	"strings"
	"time"
)

func (m *Memory) publicCase(id string) bool {
	c, ok := m.contents[id]
	return ok && !m.deletedCases[id] && c.Kind == "case" && c.Published
}

func (m *Memory) AdminComments(_ context.Context, page Page) ([]domain.AdminCaseComment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rows := []domain.AdminCaseComment{}
	for _, c := range m.comments {
		if c.Deleted || m.deletedCases[c.CaseID] {
			continue
		}
		k, ok := m.contents[c.CaseID]
		if !ok || k.Kind != "case" {
			continue
		}
		if page.CommentRole == "visitor" && c.Merchant {
			continue
		}
		if page.CommentRole == "merchant" && !c.Merchant {
			continue
		}
		if c.ParentID != "" {
			parent := m.comments[c.ParentID]
			c.ReplyTo = parent.Author
			if parent.Deleted {
				c.ReplyTo = "已删除的评论"
			}
		}
		if !matchesWords(page.Search, c.Text, c.Author, k.Title) {
			continue
		}
		rows = append(rows, domain.AdminCaseComment{
			CaseComment: c,
			CaseID:      c.CaseID,
			CaseTitle:   k.Title,
			UserID:      c.UserID,
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].CreatedAt.Equal(rows[j].CreatedAt) {
			return rows[i].ID > rows[j].ID
		}
		return rows[i].CreatedAt.After(rows[j].CreatedAt)
	})
	return clone(pageSlice(rows, page)), nil
}

func (m *Memory) CaseActivity(_ context.Context, id, user string) (domain.CaseActivity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a := domain.CaseActivity{}
	for _, r := range m.reactions {
		if r.CaseID != id {
			continue
		}
		if r.Liked {
			a.LikeCount++
		}
		if r.Favorited {
			a.FavoriteCount++
		}
		if r.UserID == user {
			a.Liked, a.Favorited = r.Liked, r.Favorited
		}
	}
	for _, c := range m.comments {
		if c.CaseID == id && !c.Deleted {
			a.CommentCount++
		}
	}
	return a, nil
}

func (m *Memory) SetCaseReaction(_ context.Context, id, user, kind string, active bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.publicCase(id) {
		return ErrNotFound
	}
	if m.reactions == nil {
		m.reactions = map[string]domain.CaseReaction{}
	}
	key := id + "|" + user
	r := m.reactions[key]
	r.CaseID, r.UserID = id, user
	if kind == "like" {
		r.Liked = active
	} else {
		if active && !r.Favorited {
			r.FavoritedAt = time.Now()
		}
		r.Favorited = active
	}
	m.reactions[key] = r
	return nil
}

func (m *Memory) FavoriteCases(_ context.Context, user string, page Page) ([]domain.Content, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rows := []domain.CaseReaction{}
	for _, r := range m.reactions {
		if r.UserID == user && r.Favorited && m.publicCase(r.CaseID) {
			rows = append(rows, r)
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].FavoritedAt.Equal(rows[j].FavoritedAt) {
			return rows[i].CaseID < rows[j].CaseID
		}
		return rows[i].FavoritedAt.After(rows[j].FavoritedAt)
	})
	items := []domain.Content{}
	for _, r := range pageSlice(rows, page) {
		items = append(items, m.contents[r.CaseID])
	}
	return clone(items), nil
}

func (m *Memory) CaseComments(_ context.Context, id string, page Page) ([]domain.CaseComment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rows := []domain.CaseComment{}
	for _, c := range m.comments {
		if c.CaseID != id || c.Deleted {
			continue
		}
		if c.ParentID != "" {
			parent := m.comments[c.ParentID]
			c.ReplyTo = parent.Author
			if parent.Deleted {
				c.ReplyTo = "已删除的评论"
			}
		}
		rows = append(rows, c)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].CreatedAt.Equal(rows[j].CreatedAt) {
			return rows[i].ID > rows[j].ID
		}
		return rows[i].CreatedAt.After(rows[j].CreatedAt)
	})
	return pageSlice(rows, page), nil
}

func (m *Memory) CaseComment(_ context.Context, id, comment string) (domain.CaseComment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.comments[comment]
	if !ok || c.CaseID != id {
		return c, ErrNotFound
	}
	return c, nil
}

func (m *Memory) CommentByRequestKey(_ context.Context, user, key string) (domain.CaseComment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.comments {
		if c.UserID == user && c.RequestKey == key {
			return c, nil
		}
	}
	return domain.CaseComment{}, ErrNotFound
}

func (m *Memory) CreateCaseComment(_ context.Context, c domain.CaseComment) (domain.CaseComment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.publicCase(c.CaseID) {
		return c, ErrNotFound
	}
	if m.comments == nil {
		m.comments = map[string]domain.CaseComment{}
	}
	for _, saved := range m.comments {
		if saved.UserID == c.UserID && saved.RequestKey == c.RequestKey {
			return saved, nil
		}
	}
	if c.ParentID != "" {
		parent, ok := m.comments[c.ParentID]
		if !ok || parent.Deleted || parent.CaseID != c.CaseID {
			return c, ErrNotFound
		}
	}
	m.comments[c.ID] = c
	return c, nil
}

func (m *Memory) DeleteCaseComment(_ context.Context, id, comment, user string, admin bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.comments[comment]
	if !ok || c.CaseID != id || (!admin && c.UserID != user) {
		return ErrNotFound
	}
	c.Deleted = true
	m.comments[comment] = c
	return nil
}

func (m *Memory) AdminOverview(_ context.Context, hideFixtures bool, recentSince time.Time, topLimit int) (domain.AdminOverview, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if topLimit <= 0 {
		topLimit = 3
	}
	out := domain.AdminOverview{TopCases: []domain.PopularCase{}}
	for _, order := range m.orders {
		if matchesFollowUp(order, "follow-up") {
			out.PendingOrders++
		}
	}
	visibleCase := func(id string, c domain.Content) bool {
		return !m.deletedCases[id] && c.Kind == "case" && (!hideFixtures || !strings.HasPrefix(id, "c_debug_"))
	}
	likes := map[string]int{}
	favs := map[string]int{}
	comments := map[string]int{}
	for id, c := range m.contents {
		if m.deletedCases[id] || (hideFixtures && strings.HasPrefix(id, "c_debug_")) {
			continue
		}
		switch c.Kind {
		case "case":
			if c.Published {
				out.PublishedCases++
			} else {
				out.DraftCases++
			}
		case "fabric":
			if c.Published {
				out.PublishedFabrics++
			}
		}
	}
	for _, r := range m.reactions {
		c, ok := m.contents[r.CaseID]
		if !ok || !visibleCase(r.CaseID, c) || !c.Published {
			continue
		}
		if r.Liked {
			likes[r.CaseID]++
			out.TotalLikes++
		}
		if r.Favorited {
			favs[r.CaseID]++
			out.TotalFavorites++
		}
	}
	for _, cm := range m.comments {
		if cm.Deleted {
			continue
		}
		c, ok := m.contents[cm.CaseID]
		if !ok || !visibleCase(cm.CaseID, c) {
			continue
		}
		if !cm.Merchant && !cm.CreatedAt.Before(recentSince) {
			out.RecentVisitorComments++
		}
		if c.Published {
			comments[cm.CaseID]++
		}
	}
	type rankedCase struct {
		item      domain.PopularCase
		updatedAt time.Time
	}
	ranked := []rankedCase{}
	for id, c := range m.contents {
		if !visibleCase(id, c) || !c.Published {
			continue
		}
		lk, fv, cm := likes[id], favs[id], comments[id]
		if lk+fv+cm == 0 {
			continue
		}
		var coverID string
		if len(c.MediaIDs) > 0 {
			coverID = c.MediaIDs[0]
		}
		ranked = append(ranked, rankedCase{
			item: domain.PopularCase{
				ID:            c.ID,
				Title:         c.Title,
				Category:      c.Category,
				CoverMediaID:  coverID,
				Sort:          c.Sort,
				LikeCount:     lk,
				FavoriteCount: fv,
				CommentCount:  cm,
			},
			updatedAt: c.UpdatedAt,
		})
	}
	sort.Slice(ranked, func(i, j int) bool {
		a, b := ranked[i].item, ranked[j].item
		scoreA := a.FavoriteCount*2 + a.LikeCount + a.CommentCount
		scoreB := b.FavoriteCount*2 + b.LikeCount + b.CommentCount
		if scoreA != scoreB {
			return scoreA > scoreB
		}
		if a.FavoriteCount != b.FavoriteCount {
			return a.FavoriteCount > b.FavoriteCount
		}
		if a.LikeCount != b.LikeCount {
			return a.LikeCount > b.LikeCount
		}
		if a.Sort != b.Sort {
			return a.Sort < b.Sort
		}
		if !ranked[i].updatedAt.Equal(ranked[j].updatedAt) {
			return ranked[i].updatedAt.After(ranked[j].updatedAt)
		}
		return a.ID < b.ID
	})
	if len(ranked) > topLimit {
		ranked = ranked[:topLimit]
	}
	for _, r := range ranked {
		out.TopCases = append(out.TopCases, r.item)
	}
	return out, nil
}

func (m *Memory) SetContentPinned(_ context.Context, id string, pinned bool) (domain.Content, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.deletedCases[id] {
		return domain.Content{}, ErrNotFound
	}
	c, ok := m.contents[id]
	if !ok {
		return domain.Content{}, ErrNotFound
	}
	if pinned {
		if c.Sort >= 0 {
			prev := c.Sort
			c.PinnedFromSort = &prev
		}
		minSort := 0
		for otherID, other := range m.contents {
			if otherID == id || m.deletedCases[otherID] || other.Kind != c.Kind {
				continue
			}
			if other.Sort < minSort {
				minSort = other.Sort
			}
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
	m.contents[id] = c
	return clone(c), nil
}
