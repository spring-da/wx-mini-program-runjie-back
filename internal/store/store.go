package store

import (
	"context"
	"errors"
	"runjie-sofa-interface/internal/domain"
	"time"
)

var ErrNotFound = errors.New("record not found")
var ErrConflict = errors.New("record changed")

type Page struct {
	Limit, Offset int
	Search        string
	Content       ContentFilter
	FollowUp      string
	CommentRole   string
}

type ContentFilter struct {
	Category, Style, Publication string
}

type Repository interface {
	Login(context.Context, domain.User) (domain.User, error)
	User(context.Context, string) (domain.User, error)
	SetRole(context.Context, string, string) error
	PutSession(context.Context, string, domain.Session) error
	Session(context.Context, string) (domain.Session, error)
	DeleteSession(context.Context, string) error
	Settings(context.Context) (domain.Settings, error)
	PutSettings(context.Context, domain.Settings) error
	Carousel(context.Context) ([]domain.CarouselSlide, error)
	PutCarousel(context.Context, []domain.CarouselSlide) error
	CaseActivity(context.Context, string, string) (domain.CaseActivity, error)
	SetCaseReaction(context.Context, string, string, string, bool) error
	FavoriteCases(context.Context, string, Page) ([]domain.Content, error)
	CaseComments(context.Context, string, Page) ([]domain.CaseComment, error)
	CaseComment(context.Context, string, string) (domain.CaseComment, error)
	AdminComments(context.Context, Page) ([]domain.AdminCaseComment, error)
	AdminOverview(context.Context, bool, time.Time, int) (domain.AdminOverview, error)
	IsUserBlocked(context.Context, string) (bool, string, error)
	BlockedUserMap(context.Context, []string) (map[string]bool, error)
	SetUserBlocked(context.Context, string, bool, string, string) error
	BlockedUsers(context.Context, string) ([]domain.BlockedUser, error)
	CreateModerationLog(context.Context, domain.ModerationLog) error
	ModerationLogs(context.Context, Page) ([]domain.ModerationLog, error)
	UserEvidence(context.Context, string) (domain.UserEvidence, error)
	CommentByRequestKey(context.Context, string, string) (domain.CaseComment, error)
	CreateCaseComment(context.Context, domain.CaseComment) (domain.CaseComment, error)
	DeleteCaseComment(context.Context, string, string, string, bool) error
	Contents(context.Context, string, bool) ([]domain.Content, error)
	ContentPage(context.Context, string, bool, bool, Page) ([]domain.Content, error)
	ContentStyles(context.Context, bool) ([]string, error)
	Content(context.Context, string) (domain.Content, error)
	PutContent(context.Context, domain.Content) error
	SetContentPinned(context.Context, string, bool) (domain.Content, error)
	DeleteCase(context.Context, string) error
	Media(context.Context, string) (domain.Media, error)
	MediaByIDs(context.Context, []string) (map[string]domain.Media, error)
	UploadUsage(context.Context, string, string, time.Time) (int, int64, error)
	PutMedia(context.Context, domain.Media) error
	DeleteMedia(context.Context, string) error
	Orders(context.Context, string) ([]domain.Order, error)
	OrderPage(context.Context, string, Page, bool) ([]domain.Order, error)
	PendingOrderCount(context.Context) (int, error)
	OrderHasMedia(context.Context, string, string) (bool, error)
	Order(context.Context, string) (domain.Order, error)
	OrderByRequestKey(context.Context, string, string) (domain.Order, error)
	CreateOrder(context.Context, domain.Order) (domain.Order, error)
	UpdateOrder(context.Context, domain.Order, int) error
	Ready(context.Context) error
	Close() error
}
