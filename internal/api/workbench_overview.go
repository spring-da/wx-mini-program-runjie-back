package api

import (
	"net/http"
	"time"
)

func (s *Server) adminOverview(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.admin(r); err != nil {
		return err
	}
	hideFixtures := s.Config.Env == "production"
	overview, err := s.Repo.AdminOverview(r.Context(), hideFixtures, time.Now().Add(-7*24*time.Hour), 3)
	if err != nil {
		return err
	}
	if len(overview.TopCases) > 0 {
		ids := make([]string, 0, len(overview.TopCases))
		for _, item := range overview.TopCases {
			if item.CoverMediaID != "" {
				ids = append(ids, item.CoverMediaID)
			}
		}
		if len(ids) > 0 {
			media, err := s.Repo.MediaByIDs(r.Context(), ids)
			if err != nil {
				return err
			}
			for i := range overview.TopCases {
				if id := overview.TopCases[i].CoverMediaID; id != "" {
					if m, ok := media[id]; ok {
						overview.TopCases[i].CoverURL = s.mediaLink(m, "thumb")
					}
				}
			}
		}
	}
	write(w, 200, overview)
	return nil
}

func (s *Server) pinContent(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.admin(r); err != nil {
		return err
	}
	var v struct {
		Pinned *bool `json:"pinned"`
	}
	if err := decode(w, r, &v); err != nil {
		return err
	}
	if v.Pinned == nil {
		return bad("请指定置顶状态")
	}
	updated, err := s.Repo.SetContentPinned(r.Context(), r.PathValue("id"), *v.Pinned)
	if err != nil {
		return err
	}
	if err := s.hydrateContent(r.Context(), &updated); err != nil {
		return err
	}
	write(w, 200, updated)
	return nil
}
