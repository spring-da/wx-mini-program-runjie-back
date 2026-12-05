package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
)

func VisitorTag(userID string) string {
	sum := sha256.Sum256([]byte("visitor:" + userID))
	return "U-" + strings.ToUpper(hex.EncodeToString(sum[:3]))
}

type CaseReaction struct {
	CaseID, UserID   string
	Liked, Favorited bool
	FavoritedAt      time.Time
}

type CaseActivity struct {
	LikeCount     int  `json:"likeCount"`
	FavoriteCount int  `json:"favoriteCount"`
	CommentCount  int  `json:"commentCount"`
	Liked         bool `json:"liked"`
	Favorited     bool `json:"favorited"`
}

type CaseComment struct {
	ID         string    `json:"id"`
	CaseID     string    `json:"-"`
	UserID     string    `json:"-"`
	RequestKey string    `json:"-"`
	ParentID   string    `json:"parentId,omitempty"`
	Author     string    `json:"author"`
	Merchant   bool      `json:"merchant"`
	Text       string    `json:"text"`
	ReplyTo    string    `json:"replyTo,omitempty"`
	CreatedAt  time.Time `json:"createdAt"`
	Deleted    bool      `json:"deleted,omitempty"`
	Mine       bool      `json:"mine"`
	CanDelete  bool      `json:"canDelete"`
}

type AdminCaseComment struct {
	CaseComment
	CaseID      string `json:"caseId"`
	CaseTitle   string `json:"caseTitle"`
	UserID      string `json:"userId,omitempty"`
	UserTag     string `json:"userTag,omitempty"`
	UserBlocked bool   `json:"userBlocked,omitempty"`
}

type BlockedUser struct {
	UserID    string    `json:"userId"`
	UserTag   string    `json:"userTag"`
	OpenID    string    `json:"openid,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	BlockedAt time.Time `json:"blockedAt"`
	BlockedBy string    `json:"blockedBy,omitempty"`
}

type ModerationLog struct {
	ID          string    `json:"id"`
	UserID      string    `json:"userId"`
	UserTag     string    `json:"userTag"`
	OpenID      string    `json:"openid,omitempty"`
	ClientIP    string    `json:"clientIp,omitempty"`
	Scene       string    `json:"scene"`
	Reason      string    `json:"reason"`
	Excerpt     string    `json:"excerpt"`
	CreatedAt   time.Time `json:"createdAt"`
	UserBlocked bool      `json:"userBlocked,omitempty"`
}

type EvidenceOrderSummary struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Phone     string    `json:"phone"`
	Village   string    `json:"village"`
	Needs     string    `json:"needs"`
	SubmitIP  string    `json:"submitIp,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

type EvidenceCommentSummary struct {
	ID        string    `json:"id"`
	CaseID    string    `json:"caseId"`
	CaseTitle string    `json:"caseTitle"`
	Text      string    `json:"text"`
	Deleted   bool      `json:"deleted,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

type UserEvidence struct {
	UserID         string                   `json:"userId"`
	UserTag        string                   `json:"userTag"`
	OpenID         string                   `json:"openid"`
	CreatedAt      time.Time                `json:"createdAt"`
	Blocked        bool                     `json:"blocked"`
	BlockReason    string                   `json:"blockReason,omitempty"`
	BlockedAt      *time.Time               `json:"blockedAt,omitempty"`
	Orders         []EvidenceOrderSummary   `json:"orders"`
	Comments       []EvidenceCommentSummary `json:"comments"`
	ModerationLogs []ModerationLog          `json:"moderationLogs"`
}

type PopularCase struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	Category      string `json:"category,omitempty"`
	CoverMediaID  string `json:"-"`
	CoverURL      string `json:"coverUrl,omitempty"`
	Sort          int    `json:"sort"`
	LikeCount     int    `json:"likeCount"`
	FavoriteCount int    `json:"favoriteCount"`
	CommentCount  int    `json:"commentCount"`
}

type AdminOverview struct {
	PendingOrders         int           `json:"pendingOrders"`
	PublishedCases        int           `json:"publishedCases"`
	DraftCases            int           `json:"draftCases"`
	PublishedFabrics      int           `json:"publishedFabrics"`
	RecentVisitorComments int           `json:"recentVisitorComments"`
	TotalLikes            int           `json:"totalLikes"`
	TotalFavorites        int           `json:"totalFavorites"`
	TopCases              []PopularCase `json:"topCases"`
}
