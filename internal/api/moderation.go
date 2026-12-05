package api

import (
	"fmt"
	"log/slog"
	"net/http"
	"runjie-sofa-interface/internal/domain"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var sensitiveChineseTerms = []string{
	"操你妈", "草你妈", "肏你妈", "操你娘", "草泥马", "日你妈",
	"干你娘", "干你妈", "他妈的", "你妈逼", "你妈的", "妈了个逼",
	"卧槽", "我操", "操蛋", "傻逼", "煞笔", "沙比", "傻比",
	"弱智", "脑残", "智障", "死全家", "去死吧", "找死", "死妈",
	"混蛋", "王八蛋", "狗东西", "狗娘养", "婊子", "贱人", "贱货",
	"畜生", "杂种", "神经病", "滚蛋", "滚开", "给我滚", "滚远点",
	"放屁", "黑心骗子", "骗子黑店",
}

var sensitiveASCIITokens = map[string]bool{
	"fuck":    true,
	"fucking": true,
	"shit":    true,
	"bitch":   true,
	"asshole": true,
	"cnm":     true,
	"nmsl":    true,
	"tmd":     true,
	"nmb":     true,
	"caonima": true,
	"shabi":   true,
	"mlgb":    true,
	"sb":      true,
}

func normalizeHalfWidthLower(r rune) rune {
	if r >= 'Ａ' && r <= 'Ｚ' {
		r = r - 'Ａ' + 'A'
	} else if r >= 'ａ' && r <= 'ｚ' {
		r = r - 'ａ' + 'a'
	} else if r >= '０' && r <= '９' {
		r = r - '０' + '0'
	}
	if r >= 'A' && r <= 'Z' {
		r = r + ('a' - 'A')
	}
	return r
}

func matchSensitiveText(raw string) (string, bool) {
	if strings.TrimSpace(raw) == "" {
		return "", false
	}
	var compact strings.Builder
	var tokens []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}
	for _, orig := range raw {
		if orig == '\u200b' || orig == '\u200c' || orig == '\u200d' || orig == '\ufeff' || orig == '\u00ad' {
			continue
		}
		r := normalizeHalfWidthLower(orig)
		if unicode.Is(unicode.Han, r) {
			flush()
			compact.WriteRune(r)
			continue
		}
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			cur.WriteRune(r)
			continue
		}
		flush()
	}
	flush()

	// Check both standalone ASCII tokens and joined adjacent single-letter sequences (e.g. "s.b" / "t m d").
	var singles strings.Builder
	for _, tok := range tokens {
		if sensitiveASCIITokens[tok] {
			return tok, true
		}
		if len(tok) == 1 && tok[0] >= 'a' && tok[0] <= 'z' {
			singles.WriteByte(tok[0])
		} else {
			if singles.Len() >= 2 && sensitiveASCIITokens[singles.String()] {
				return singles.String(), true
			}
			singles.Reset()
		}
	}
	if singles.Len() >= 2 && sensitiveASCIITokens[singles.String()] {
		return singles.String(), true
	}

	cjk := compact.String()
	for _, term := range sensitiveChineseTerms {
		if strings.Contains(cjk, term) {
			return term, true
		}
	}
	return "", false
}

func joinModerationFields(parts ...string) string {
	var clean []string
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			clean = append(clean, t)
		}
	}
	return strings.Join(clean, " / ")
}

func (s *Server) recordModeration(r *http.Request, u domain.User, scene, reason, excerpt string) {
	entry := domain.ModerationLog{
		ID:        newID("ml_"),
		UserID:    u.ID,
		UserTag:   domain.VisitorTag(u.ID),
		OpenID:    u.OpenID,
		ClientIP:  s.clientIP(r),
		Scene:     scene,
		Reason:    reason,
		Excerpt:   truncateRunes(excerpt, 300),
		CreatedAt: time.Now().UTC(),
	}
	if err := s.Repo.CreateModerationLog(r.Context(), entry); err != nil {
		slog.Warn("failed to save moderation audit log", "scene", scene, "userId", u.ID, "error", err)
	}
}

func (s *Server) checkUserNotBlocked(r *http.Request, u domain.User, scene, excerpt string) error {
	if u.Role == "admin" {
		return nil
	}
	blocked, reason, err := s.Repo.IsUserBlocked(r.Context(), u.ID)
	if err != nil {
		return err
	}
	if !blocked {
		return nil
	}
	note := "已限制访客尝试提交"
	if strings.TrimSpace(reason) != "" {
		note += "（" + reason + "）"
	}
	s.recordModeration(r, u, scene, note, excerpt)
	return apiError{403, "当前账号已被限制提交，如有疑问请电话联系"}
}

func (s *Server) moderateUserText(r *http.Request, u domain.User, scene string, wechatScene int, text, rejectMsg string) error {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	if _, hit := matchSensitiveText(text); hit {
		s.recordModeration(r, u, scene, "本地敏感词拦截（含不文明用语）", text)
		return bad(rejectMsg)
	}
	label, reject, err := s.checkWechatText(r.Context(), u, wechatScene, text)
	if err != nil {
		return err
	}
	if reject {
		reason := "微信内容安全拦截"
		if label > 0 {
			reason += fmt.Sprintf("（标签 %d）", label)
		}
		s.recordModeration(r, u, scene, reason, text)
		return bad(rejectMsg)
	}
	return nil
}

func (s *Server) adminModeration(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.admin(r); err != nil {
		return err
	}
	page, err := parseListPage(r.URL.Query())
	if err != nil {
		return err
	}
	limit := page.Limit
	page.Limit++
	logs, err := s.Repo.ModerationLogs(r.Context(), page)
	if err != nil {
		return err
	}
	hasMore := len(logs) > limit
	if hasMore {
		logs = logs[:limit]
	}
	blockedUsers, err := s.Repo.BlockedUsers(r.Context(), page.Search)
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(logs))
	for _, entry := range logs {
		if entry.UserID != "" {
			ids = append(ids, entry.UserID)
		}
	}
	blockedMap, err := s.Repo.BlockedUserMap(r.Context(), ids)
	if err != nil {
		return err
	}
	for i := range logs {
		logs[i].UserBlocked = blockedMap[logs[i].UserID]
	}
	write(w, 200, map[string]any{
		"items":        logs,
		"blockedUsers": blockedUsers,
		"hasMore":      hasMore,
	})
	return nil
}

func (s *Server) adminBlockUser(w http.ResponseWriter, r *http.Request) error {
	adminUser, err := s.admin(r)
	if err != nil {
		return err
	}
	target, err := s.Repo.User(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if target.Role == "admin" {
		return bad("无法限制管理员账号")
	}
	var v struct {
		Blocked *bool  `json:"blocked"`
		Reason  string `json:"reason"`
	}
	if err := decode(w, r, &v); err != nil {
		return err
	}
	if v.Blocked == nil {
		return bad("请指定限制状态")
	}
	reason := strings.TrimSpace(v.Reason)
	if utf8.RuneCountInString(reason) > 200 {
		return bad("限制原因不能超过 200 字")
	}
	if err := s.Repo.SetUserBlocked(r.Context(), target.ID, *v.Blocked, reason, adminUser.ID); err != nil {
		return err
	}
	scene := "admin_unblock"
	logReason := "管理员解除访客提交限制"
	if *v.Blocked {
		scene = "admin_block"
		logReason = "管理员限制访客继续提交"
	}
	excerpt := reason
	if excerpt == "" {
		excerpt = domain.VisitorTag(target.ID)
	}
	s.recordModeration(r, target, scene, logReason, excerpt)
	write(w, 200, map[string]any{
		"userId":  target.ID,
		"userTag": domain.VisitorTag(target.ID),
		"blocked": *v.Blocked,
		"reason":  reason,
	})
	return nil
}

func (s *Server) adminUserEvidence(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.admin(r); err != nil {
		return err
	}
	ev, err := s.Repo.UserEvidence(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	write(w, 200, ev)
	return nil
}
