package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"runjie-sofa-interface/internal/domain"
	"runjie-sofa-interface/internal/store"
	"strings"
)

const maxCarouselSlides = 8

type carouselItem struct {
	domain.CarouselSlide
	Image *domain.Media `json:"image,omitempty"`
}

func (s *Server) publicCarousel(w http.ResponseWriter, r *http.Request) error {
	return s.sendCarousel(w, r, false)
}

func (s *Server) adminCarousel(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.admin(r); err != nil {
		return err
	}
	return s.sendCarousel(w, r, true)
}

func (s *Server) sendCarousel(w http.ResponseWriter, r *http.Request, editing bool) error {
	ctx := r.Context()
	slides, err := s.Repo.Carousel(ctx)
	if err != nil {
		return err
	}
	items, err := s.resolveCarousel(ctx, slides, editing)
	if err != nil {
		return err
	}
	write(w, 200, items)
	return nil
}

func (s *Server) carouselCase(ctx context.Context, id string) (domain.Content, error) {
	if id == "" {
		return domain.Content{}, nil
	}
	item, err := s.Repo.Content(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return domain.Content{}, nil
	}
	if err != nil {
		return domain.Content{}, err
	}
	if item.Kind != "case" || !item.Published {
		return domain.Content{}, nil
	}
	return item, nil
}

func (s *Server) resolveCarousel(ctx context.Context, slides []domain.CarouselSlide, editing bool) ([]carouselItem, error) {
	items := make([]carouselItem, 0, len(slides))
	for _, slide := range slides {
		if !editing && s.hiddenFixture(slide.CaseID) {
			continue
		}
		c, err := s.carouselCase(ctx, slide.CaseID)
		if err != nil {
			return nil, err
		}
		ids := c.MediaIDs
		if slide.MediaID != "" {
			ids = []string{slide.MediaID}
		}
		images, err := s.hydrateMedia(ctx, ids)
		if err != nil {
			return nil, err
		}
		item := carouselItem{CarouselSlide: slide}
		if len(images) > 0 {
			item.Image = &images[0]
		}
		if !editing {
			if item.Image == nil {
				continue
			}
			item.CaseID = c.ID
			if item.Title == "" {
				item.Title = c.Title
			}
		}
		items = append(items, item)
	}
	return items, nil
}

func (s *Server) saveCarousel(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.admin(r); err != nil {
		return err
	}
	var input struct {
		Slides []domain.CarouselSlide `json:"slides"`
	}
	if err := decode(w, r, &input); err != nil {
		return err
	}
	if input.Slides == nil || len(input.Slides) > maxCarouselSlides {
		return bad(fmt.Sprintf("请提交轮播图列表，最多 %d 张", maxCarouselSlides))
	}
	ctx := r.Context()
	for i := range input.Slides {
		slide := &input.Slides[i]
		slide.Title = strings.TrimSpace(slide.Title)
		if len([]rune(slide.Title)) > 60 {
			return bad(fmt.Sprintf("第 %d 张图片的标题最多 60 字", i+1))
		}
		if slide.MediaID == "" && slide.CaseID == "" {
			return bad(fmt.Sprintf("请为第 %d 张上传图片或选择案例", i+1))
		}
		if slide.MediaID != "" {
			if err := s.validateMedia(ctx, []string{slide.MediaID}, "carousel", ""); err != nil {
				return err
			}
		}
		c, err := s.carouselCase(ctx, slide.CaseID)
		if err != nil {
			return err
		}
		if slide.CaseID != "" && (c.ID == "" || s.hiddenFixture(slide.CaseID)) {
			return bad(fmt.Sprintf("第 %d 张关联的案例已下架，请重新选择", i+1))
		}
	}
	if err := s.Repo.PutCarousel(ctx, input.Slides); err != nil {
		return err
	}
	write(w, 200, input.Slides)
	return nil
}
