package domain

import "time"

type User struct {
	ID        string    `json:"id"`
	AppID     string    `json:"-"`
	OpenID    string    `json:"-"`
	UnionID   string    `json:"-"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"createdAt"`
}
type Session struct {
	UserID    string
	ExpiresAt time.Time
}
type Settings struct {
	Name               string `json:"name"`
	Tagline            string `json:"tagline"`
	HomeSubtitle       string `json:"homeSubtitle,omitempty"`
	Introduction       string `json:"introduction"`
	Phone              string `json:"phone"`
	ServiceArea        string `json:"serviceArea"`
	ContactHours       string `json:"contactHours"`
	MeasurementService string `json:"measurementService,omitempty"`
	ReplyWindow        string `json:"replyWindow,omitempty"`
	BookingStatus      string `json:"bookingStatus"`
	BookingNotice      string `json:"bookingNotice"`
	WechatID           string `json:"wechatId,omitempty"`
	WechatQrMediaID    string `json:"wechatQrMediaId,omitempty"`
	WechatQr           *Media `json:"wechatQr,omitempty"`
	HomeCaseID         string `json:"homeCaseId,omitempty"`
	HomeCaseTitle      string `json:"homeCaseTitle,omitempty"`
	HomeCaseCover      *Media `json:"homeCaseCover,omitempty"`
}

type CarouselSlide struct {
	MediaID string `json:"mediaId"`
	CaseID  string `json:"caseId"`
	Title   string `json:"title"`
}

func DefaultSettings() Settings {
	return Settings{
		Name: "闰姐的沙发衣橱", Tagline: "换个沙发套，家里新模样。",
		Introduction: "闰姐在家做沙发套，一针一线认真做。先看看换新案例，聊清布料、尺寸和价格，再安排制作。",
		ServiceArea:  "服务区域待闰姐补充，请先咨询", ContactHours: "做活时回复可能稍慢，请耐心等待",
		BookingStatus: "open", BookingNotice: "先聊需求，再确认报价与工期",
	}
}

type Media struct {
	ID           string    `json:"id"`
	OwnerID      string    `json:"-"`
	Purpose      string    `json:"purpose"`
	Key          string    `json:"-"`
	MIME         string    `json:"mime"`
	Size         int64     `json:"size"`
	Width        int       `json:"width"`
	Height       int       `json:"height"`
	URL          string    `json:"url,omitempty"`
	ThumbnailURL string    `json:"thumbnailUrl,omitempty"`
	PreviewURL   string    `json:"previewUrl,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
}
type Content struct {
	ID             string    `json:"id"`
	Kind           string    `json:"kind"`
	Title          string    `json:"title"`
	Category       string    `json:"category"`
	Style          string    `json:"style"`
	Location       string    `json:"location"`
	Dimensions     string    `json:"dimensions"`
	Description    string    `json:"description"`
	FabricCode     string    `json:"fabricCode"`
	Color          string    `json:"color"`
	Material       string    `json:"material"`
	Care           string    `json:"care"`
	Available      bool      `json:"available"`
	Published      bool      `json:"published"`
	Sort           int       `json:"sort"`
	PinnedFromSort *int      `json:"pinnedFromSort,omitempty"`
	LikeCount      *int      `json:"likeCount,omitempty"` // Computed for public case lists, including zero.
	MediaIDs       []string  `json:"mediaIds"`
	BeforeMediaIDs []string  `json:"beforeMediaIds"`
	Images         []Media   `json:"images"`
	BeforeImages   []Media   `json:"beforeImages"`
	UpdatedAt      time.Time `json:"updatedAt"`
}
type QuoteItem struct {
	Name   string `json:"name"`
	Amount int64  `json:"amount"`
}
type Quote struct {
	ID          string      `json:"id"`
	Version     int         `json:"version"`
	Items       []QuoteItem `json:"items"`
	Total       int64       `json:"total"`
	Scope       string      `json:"scope"`
	Dimensions  string      `json:"dimensions"`
	Fabric      string      `json:"fabric"`
	Pieces      string      `json:"pieces"`
	DueDate     string      `json:"dueDate"`
	Delivery    string      `json:"delivery"`
	CreatedAt   time.Time   `json:"createdAt"`
	ConfirmedAt *time.Time  `json:"confirmedAt,omitempty"`
}
type Event struct {
	Status string    `json:"status"`
	Text   string    `json:"text"`
	At     time.Time `json:"at"`
}
type Reply struct {
	ID        string    `json:"id"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"createdAt"`
}
type InquiryLocation struct {
	Name      string  `json:"name"`
	Address   string  `json:"address"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

type Order struct {
	ID             string           `json:"id"`
	UserID         string           `json:"userId"`
	RequestKey     string           `json:"-"`
	Name           string           `json:"name"`
	Phone          string           `json:"phone"`
	Village        string           `json:"village"`
	Location       *InquiryLocation `json:"location,omitempty"`
	SofaType       string           `json:"sofaType"`
	Needs          string           `json:"needs"`
	DesiredDate    string           `json:"desiredDate"`
	ReferenceID    string           `json:"referenceId"`
	ReferenceTitle string           `json:"referenceTitle"`
	MediaIDs       []string         `json:"mediaIds"`
	Images         []Media          `json:"images"`
	Status         string           `json:"status"`
	Version        int              `json:"version"`
	Quotes         []Quote          `json:"quotes"`
	Events         []Event          `json:"events"`
	Replies        []Reply          `json:"replies"`
	InternalNote   string           `json:"internalNote,omitempty"`
	FollowUp       string           `json:"followUp,omitempty"`
	SubmitIP       string           `json:"submitIp,omitempty"`
	UserTag        string           `json:"userTag,omitempty"`
	UserBlocked    bool             `json:"userBlocked,omitempty"`
	ChangeRequest  string           `json:"changeRequest"`
	CreatedAt      time.Time        `json:"createdAt"`
	UpdatedAt      time.Time        `json:"updatedAt"`
}

var StatusLabels = map[string]string{"pending": "待沟通", "discussing": "沟通中", "quoted": "待确认报价", "scheduled": "已确认待制作", "making": "制作中", "ready": "待交付", "completed": "已完成", "cancelled": "已取消", "declined": "暂无法承接"}

func CanTransition(from, to string) bool {
	next := map[string][]string{"pending": {"discussing", "declined", "cancelled"}, "discussing": {"declined", "cancelled"}, "quoted": {"discussing", "declined", "cancelled"}, "scheduled": {"making", "cancelled"}, "making": {"ready", "cancelled"}, "ready": {"completed", "cancelled"}}
	for _, s := range next[from] {
		if s == to {
			return true
		}
	}
	return false
}
