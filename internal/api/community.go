package api

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"runjie-sofa-interface/internal/domain"
	"runjie-sofa-interface/internal/store"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func (s *Server) publicCase(r *http.Request) (domain.Content, error) {
	id := r.PathValue("id")
	if s.hiddenFixture(id) {
		return domain.Content{}, store.ErrNotFound
	}
	c, err := s.Repo.Content(r.Context(), id)
	if err != nil {
		return c, err
	}
	if c.Kind != "case" || !c.Published {
		return c, store.ErrNotFound
	}
	return c, nil
}

func (s *Server) communityUser(r *http.Request) (domain.User, error) {
	if r.Header.Get("Authorization") == "" {
		return domain.User{}, nil
	}
	return s.user(r)
}

func publicComment(c domain.CaseComment, u domain.User) domain.CaseComment {
	c.Mine = c.UserID == u.ID && u.ID != ""
	c.CanDelete = c.Mine || u.Role == "admin"
	if c.Deleted {
		c.Text = "该评论已删除"
	}
	return c
}

func (s *Server) community(w http.ResponseWriter, r *http.Request) error {
	c, err := s.publicCase(r)
	if err != nil {
		return err
	}
	u, err := s.communityUser(r)
	if err != nil {
		return err
	}
	page, err := parseListPage(r.URL.Query())
	if err != nil {
		return err
	}
	limit := page.Limit
	page.Limit++
	comments, err := s.Repo.CaseComments(r.Context(), c.ID, page)
	if err != nil {
		return err
	}
	more := len(comments) > limit
	if more {
		comments = comments[:limit]
	}
	for i := range comments {
		comments[i] = publicComment(comments[i], u)
	}
	activity, err := s.Repo.CaseActivity(r.Context(), c.ID, u.ID)
	if err != nil {
		return err
	}
	write(w, 200, map[string]any{"activity": activity, "items": comments, "hasMore": more})
	return nil
}

func (s *Server) setReaction(w http.ResponseWriter, r *http.Request) error {
	u, err := s.user(r)
	if err != nil {
		return err
	}
	c, err := s.publicCase(r)
	if err != nil {
		return err
	}
	var v struct {
		Kind   string `json:"kind"`
		Active *bool  `json:"active"`
	}
	if err = decode(w, r, &v); err != nil {
		return err
	}
	if (v.Kind != "like" && v.Kind != "favorite") || v.Active == nil {
		return bad("请选择点赞或收藏状态")
	}
	if !s.limits.allow("case-reaction:"+u.ID, 60, time.Minute) {
		return apiError{429, "操作较频繁，请稍后再试"}
	}
	if err = s.Repo.SetCaseReaction(r.Context(), c.ID, u.ID, v.Kind, *v.Active); err != nil {
		return err
	}
	activity, err := s.Repo.CaseActivity(r.Context(), c.ID, u.ID)
	if err != nil {
		return err
	}
	write(w, 200, activity)
	return nil
}

func sameComment(saved, wanted domain.CaseComment) bool {
	return saved.CaseID == wanted.CaseID && saved.ParentID == wanted.ParentID && saved.Text == wanted.Text
}

func (s *Server) createComment(w http.ResponseWriter, r *http.Request) error {
	u, err := s.user(r)
	if err != nil {
		return err
	}
	c, err := s.publicCase(r)
	if err != nil {
		return err
	}
	return s.postCaseComment(w, r, u, c, false)
}

func (s *Server) adminReplyComment(w http.ResponseWriter, r *http.Request) error {
	u, err := s.admin(r)
	if err != nil {
		return err
	}
	c, err := s.publicCase(r)
	if err != nil {
		return err
	}
	return s.postCaseComment(w, r, u, c, true)
}

func (s *Server) postCaseComment(w http.ResponseWriter, r *http.Request, u domain.User, c domain.Content, forceMerchant bool) error {
	var v struct {
		Text       string `json:"text"`
		ParentID   string `json:"parentId"`
		RequestKey string `json:"requestKey"`
	}
	if err := decode(w, r, &v); err != nil {
		return err
	}
	v.Text = strings.TrimSpace(v.Text)
	if !utf8.ValidString(v.Text) || utf8.RuneCountInString(v.Text) < 1 || utf8.RuneCountInString(v.Text) > 500 {
		return bad("评论请填写 1 到 500 个字")
	}
	for _, char := range v.Text {
		if unicode.IsControl(char) && char != '\n' && char != '\t' {
			return bad("评论包含无法显示的字符")
		}
	}
	if len(v.RequestKey) < 8 || len(v.RequestKey) > 80 || len(v.ParentID) > 80 {
		return bad("评论编号不正确，请重新编辑")
	}
	comment := domain.CaseComment{ID: newID("cc_"), CaseID: c.ID, UserID: u.ID, RequestKey: v.RequestKey,
		ParentID: v.ParentID, Text: v.Text, CreatedAt: time.Now().UTC(), Merchant: forceMerchant || u.Role == "admin"}
	sum := sha256.Sum256([]byte(c.ID + "|" + u.ID))
	comment.Author = "访客 " + strings.ToUpper(hex.EncodeToString(sum[:3]))
	if comment.Merchant {
		comment.Author = "闰姐"
	}
	saved, err := s.Repo.CommentByRequestKey(r.Context(), u.ID, v.RequestKey)
	if err == nil {
		if !sameComment(saved, comment) {
			return store.ErrConflict
		}
		write(w, 200, publicComment(saved, u))
		return nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if v.ParentID != "" {
		parent, err := s.Repo.CaseComment(r.Context(), c.ID, v.ParentID)
		if err != nil {
			return err
		}
		if parent.Deleted {
			return bad("这条评论已删除，请重新选择回复对象")
		}
	}
	if !s.limits.allow("case-comment:"+u.ID, 10, 10*time.Minute) {
		return apiError{429, "评论发送较频繁，请稍后再试"}
	}
	if !forceMerchant && u.Role != "admin" {
		if err = s.checkUserNotBlocked(r, u, "case_comment", v.Text); err != nil {
			return err
		}
	}
	if err = s.moderateUserText(r, u, "case_comment", 2, v.Text, "这段评论暂不能公开，请调整内容后重试"); err != nil {
		return err
	}
	saved, err = s.Repo.CreateCaseComment(r.Context(), comment)
	if err != nil {
		return err
	}
	if !sameComment(saved, comment) {
		return store.ErrConflict
	}
	write(w, 201, publicComment(saved, u))
	return nil
}

func (s *Server) adminComments(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.admin(r); err != nil {
		return err
	}
	page, err := parseListPage(r.URL.Query())
	if err != nil {
		return err
	}
	switch role := r.URL.Query().Get("role"); role {
	case "", "visitor", "merchant":
		page.CommentRole = role
	default:
		return bad("留言筛选条件不正确")
	}
	limit := page.Limit
	page.Limit++
	items, err := s.Repo.AdminComments(r.Context(), page)
	if err != nil {
		return err
	}
	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	userIDs := make([]string, 0, len(items))
	for i := range items {
		uid := items[i].UserID
		if uid == "" {
			uid = items[i].CaseComment.UserID
		}
		if items[i].Merchant {
			items[i].UserID = ""
		} else if uid != "" {
			items[i].UserID = uid
			items[i].UserTag = domain.VisitorTag(uid)
			userIDs = append(userIDs, uid)
		}
		items[i].CanDelete = true
		items[i].Mine = items[i].Merchant
	}
	blockedMap, err := s.Repo.BlockedUserMap(r.Context(), userIDs)
	if err != nil {
		return err
	}
	for i := range items {
		if items[i].UserID != "" {
			items[i].UserBlocked = blockedMap[items[i].UserID]
		}
	}
	write(w, 200, listResult[domain.AdminCaseComment]{Items: items, HasMore: hasMore})
	return nil
}

func (s *Server) deleteComment(w http.ResponseWriter, r *http.Request) error {
	u, err := s.user(r)
	if err != nil {
		return err
	}
	return s.removeComment(w, r, u, false)
}

func (s *Server) moderateComment(w http.ResponseWriter, r *http.Request) error {
	u, err := s.admin(r)
	if err != nil {
		return err
	}
	return s.removeComment(w, r, u, true)
}

func (s *Server) removeComment(w http.ResponseWriter, r *http.Request, u domain.User, admin bool) error {
	if err := s.Repo.DeleteCaseComment(r.Context(), r.PathValue("id"), r.PathValue("comment"), u.ID, admin); err != nil {
		return err
	}
	write(w, 200, map[string]bool{"deleted": true})
	return nil
}

func (s *Server) favorites(w http.ResponseWriter, r *http.Request) error {
	u, err := s.user(r)
	if err != nil {
		return err
	}
	page, err := parseListPage(r.URL.Query())
	if err != nil {
		return err
	}
	limit := page.Limit
	page.Limit++
	items, err := s.Repo.FavoriteCases(r.Context(), u.ID, page)
	if err != nil {
		return err
	}
	more := len(items) > limit
	if more {
		items = items[:limit]
	}
	pointers := make([]*domain.Content, len(items))
	for i := range items {
		pointers[i] = &items[i]
	}
	if err = s.hydrateContentList(r.Context(), pointers, true); err != nil {
		return err
	}
	write(w, 200, listResult[domain.Content]{Items: items, HasMore: more})
	return nil
}
