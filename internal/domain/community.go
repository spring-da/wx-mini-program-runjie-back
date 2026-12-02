package domain

import "time"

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
	CaseID    string `json:"caseId"`
	CaseTitle string `json:"caseTitle"`
}
