package store

import (
	"context"
	"encoding/json"
	"runjie-sofa-interface/internal/domain"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

// Memory is for local development and tests only; production uses PostgreSQL.
type Memory struct {
	mu           sync.Mutex
	users        map[string]domain.User
	sessions     map[string]domain.Session
	contents     map[string]domain.Content
	deletedCases map[string]bool
	media        map[string]domain.Media
	orders       map[string]domain.Order
	settings     domain.Settings
	carousel       []domain.CarouselSlide
	reactions      map[string]domain.CaseReaction
	comments       map[string]domain.CaseComment
	blockedUsers   map[string]domain.BlockedUser
	moderationLogs []domain.ModerationLog
}

func NewMemory() *Memory {
	return &Memory{users: map[string]domain.User{}, sessions: map[string]domain.Session{}, contents: map[string]domain.Content{}, deletedCases: map[string]bool{}, media: map[string]domain.Media{}, orders: map[string]domain.Order{}, settings: domain.DefaultSettings()}
}
func clone[T any](v T) T { b, _ := json.Marshal(v); var r T; _ = json.Unmarshal(b, &r); return r }

// User's provider identifiers are deliberately excluded from JSON responses.
func (m *Memory) Login(_ context.Context, u domain.User) (domain.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id, x := range m.users {
		if x.AppID == u.AppID && x.OpenID == u.OpenID {
			if u.UnionID != "" {
				x.UnionID = u.UnionID
				m.users[id] = x
			}
			return x, nil
		}
	}
	m.users[u.ID] = u
	return u, nil
}
func (m *Memory) User(_ context.Context, id string) (domain.User, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if !ok {
		return u, ErrNotFound
	}
	return u, nil
}
func (m *Memory) SetRole(_ context.Context, id, role string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if !ok {
		return ErrNotFound
	}
	u.Role = role
	m.users[id] = u
	return nil
}
func (m *Memory) PutSession(_ context.Context, h string, s domain.Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[h] = s
	return nil
}
func (m *Memory) Session(_ context.Context, h string) (domain.Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[h]
	if !ok {
		return s, ErrNotFound
	}
	return s, nil
}
func (m *Memory) DeleteSession(_ context.Context, hash string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, hash)
	return nil
}
func (m *Memory) Settings(context.Context) (domain.Settings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.settings, nil
}
func (m *Memory) PutSettings(_ context.Context, s domain.Settings) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.settings = s
	return nil
}
func (m *Memory) Carousel(context.Context) ([]domain.CarouselSlide, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]domain.CarouselSlide{}, m.carousel...), nil
}
func (m *Memory) PutCarousel(_ context.Context, slides []domain.CarouselSlide) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.carousel = append([]domain.CarouselSlide{}, slides...)
	return nil
}
func (m *Memory) Contents(_ context.Context, kind string, all bool) ([]domain.Content, error) {
	return m.listContents(kind, all, false, Page{})
}
func (m *Memory) ContentPage(_ context.Context, kind string, all, hideFixtures bool, page Page) ([]domain.Content, error) {
	return m.listContents(kind, all, hideFixtures, page)
}
func (m *Memory) listContents(kind string, all, hideFixtures bool, page Page) ([]domain.Content, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var likes map[string]int
	if kind == "case" && !all {
		likes = make(map[string]int)
		for _, reaction := range m.reactions {
			if reaction.Liked {
				likes[reaction.CaseID]++
			}
		}
	}
	r := []domain.Content{}
	for _, v := range m.contents {
		f := page.Content
		location := ""
		if all {
			location = v.Location
		}
		if !m.deletedCases[v.ID] && v.Kind == kind && (all || v.Published) && (!hideFixtures || !strings.HasPrefix(v.ID, "c_debug_")) &&
			(f.Category == "" || v.Category == f.Category) && (f.Style == "" || v.Style == f.Style) &&
			(f.Publication == "" || v.Published == (f.Publication == "published")) &&
			matchesWords(page.Search, v.Title, v.Category, v.Style, v.Color, v.FabricCode, v.Material, location) {
			if likes != nil {
				count := likes[v.ID]
				v.LikeCount = &count
			}
			r = append(r, v)
		}
	}
	sort.Slice(r, func(i, j int) bool {
		if likes != nil && r[i].Sort >= 0 && r[j].Sort >= 0 && *r[i].LikeCount != *r[j].LikeCount {
			return *r[i].LikeCount > *r[j].LikeCount
		}
		if r[i].Sort == r[j].Sort {
			if r[i].UpdatedAt.Equal(r[j].UpdatedAt) {
				return r[i].ID < r[j].ID
			}
			return r[i].UpdatedAt.After(r[j].UpdatedAt)
		}
		return r[i].Sort < r[j].Sort
	})
	return clone(pageSlice(r, page)), nil
}
func (m *Memory) ContentStyles(_ context.Context, hideFixtures bool) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[string]bool{}
	for _, v := range m.contents {
		if !m.deletedCases[v.ID] && v.Kind == "case" && v.Published && v.Style != "" &&
			(!hideFixtures || !strings.HasPrefix(v.ID, "c_debug_")) {
			seen[v.Style] = true
		}
	}
	styles := make([]string, 0, len(seen))
	for style := range seen {
		styles = append(styles, style)
	}
	sort.Strings(styles)
	return styles, nil
}

func matchesWords(query string, fields ...string) bool {
	if query == "" {
		return true
	}
	text := strings.ToLower(strings.Join(fields, " "))
	for _, word := range strings.Fields(strings.ToLower(query)) {
		if !strings.Contains(text, word) {
			return false
		}
	}
	return true
}

func pageSlice[T any](rows []T, page Page) []T {
	if page.Limit == 0 {
		return rows
	}
	from := min(page.Offset, len(rows))
	return rows[from:min(from+page.Limit, len(rows))]
}
func (m *Memory) Content(_ context.Context, id string) (domain.Content, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.contents[id]
	if !ok || m.deletedCases[id] {
		return v, ErrNotFound
	}
	return clone(v), nil
}
func (m *Memory) PutContent(_ context.Context, v domain.Content) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.deletedCases[v.ID] {
		return ErrNotFound
	}
	m.contents[v.ID] = clone(v)
	return nil
}
func (m *Memory) DeleteCase(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.contents[id].Kind != "case" {
		return ErrNotFound
	}
	m.deletedCases[id] = true
	return nil
}
func (m *Memory) Media(_ context.Context, id string) (domain.Media, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.media[id]
	if !ok {
		return v, ErrNotFound
	}
	return v, nil
}
func (m *Memory) MediaByIDs(_ context.Context, ids []string) (map[string]domain.Media, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	result := make(map[string]domain.Media, len(ids))
	for _, id := range ids {
		if v, ok := m.media[id]; ok {
			result[id] = v
		}
	}
	return result, nil
}
func (m *Memory) PutMedia(_ context.Context, v domain.Media) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.media[v.ID] = v
	return nil
}
func (m *Memory) UploadUsage(_ context.Context, owner, purpose string, since time.Time) (int, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var count int
	var size int64
	for _, v := range m.media {
		if v.OwnerID == owner && v.Purpose == purpose && !v.CreatedAt.Before(since) {
			count++
			size += v.Size
		}
	}
	return count, size, nil
}
func (m *Memory) DeleteMedia(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.media, id)
	return nil
}
func (m *Memory) Orders(_ context.Context, user string) ([]domain.Order, error) {
	return m.listOrders(user, Page{}, false)
}
func (m *Memory) OrderPage(_ context.Context, user string, page Page, summary bool) ([]domain.Order, error) {
	return m.listOrders(user, page, summary)
}
func (m *Memory) listOrders(user string, page Page, summary bool) ([]domain.Order, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := []domain.Order{}
	for _, v := range m.orders {
		searchFields := []string{v.Name, v.Phone, v.Village, v.ID, v.Needs}
		if user == "" {
			searchFields = append(searchFields, v.InternalNote)
		}
		if (user == "" || v.UserID == user) && matchesFollowUp(v, page.FollowUp) &&
			matchesWords(page.Search, searchFields...) {
			r = append(r, v)
		}
	}
	sort.Slice(r, func(i, j int) bool {
		if r[i].CreatedAt.Equal(r[j].CreatedAt) {
			return r[i].ID > r[j].ID
		}
		return r[i].CreatedAt.After(r[j].CreatedAt)
	})
	r = pageSlice(r, page)
	if summary {
		for i := range r {
			r[i].Quotes, r[i].Events = nil, nil
			if l := len(r[i].Replies); l > 0 {
				r[i].Replies = r[i].Replies[l-1:]
			}
		}
	}
	return clone(r), nil
}
func matchesFollowUp(o domain.Order, status string) bool {
	switch status {
	case "":
		return true
	case "follow-up":
		return o.FollowUp == "customer_updated" || (o.FollowUp == "" && len(o.Replies) == 0)
	case "replied":
		return len(o.Replies) != 0
	case "unreplied":
		return len(o.Replies) == 0
	default:
		return o.FollowUp == status
	}
}

func (m *Memory) PendingOrderCount(_ context.Context) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	count := 0
	for _, order := range m.orders {
		if matchesFollowUp(order, "follow-up") {
			count++
		}
	}
	return count, nil
}
func (m *Memory) OrderHasMedia(_ context.Context, orderID, mediaID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Contains(m.orders[orderID].MediaIDs, mediaID), nil
}
func (m *Memory) Order(_ context.Context, id string) (domain.Order, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.orders[id]
	if !ok {
		return v, ErrNotFound
	}
	return clone(v), nil
}
func (m *Memory) OrderByRequestKey(_ context.Context, userID, requestKey string) (domain.Order, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, order := range m.orders {
		if order.UserID == userID && order.RequestKey == requestKey {
			return clone(order), nil
		}
	}
	return domain.Order{}, ErrNotFound
}
func (m *Memory) CreateOrder(_ context.Context, v domain.Order) (domain.Order, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, old := range m.orders {
		if old.UserID == v.UserID && old.RequestKey == v.RequestKey {
			return clone(old), nil
		}
	}
	saved := clone(v)
	saved.RequestKey = v.RequestKey
	m.orders[v.ID] = saved
	return clone(v), nil
}
func (m *Memory) UpdateOrder(_ context.Context, v domain.Order, expected int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.orders[v.ID]
	if !ok {
		return ErrNotFound
	}
	if old.Version != expected {
		return ErrConflict
	}
	saved := clone(v)
	saved.RequestKey = old.RequestKey
	m.orders[v.ID] = saved
	return nil
}
func (m *Memory) Close() error                { return nil }
func (m *Memory) Ready(context.Context) error { return nil }
