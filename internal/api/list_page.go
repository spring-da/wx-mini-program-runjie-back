package api

import (
	"net/url"
	"runjie-sofa-interface/internal/store"
	"strconv"
	"strings"
	"unicode/utf8"
)

type listResult[T any] struct {
	Items   []T      `json:"items"`
	HasMore bool     `json:"hasMore"`
	Styles  []string `json:"styles,omitempty"`
}

func parseListPage(query url.Values) (store.Page, error) {
	page := store.Page{Limit: 30}
	if raw := query.Get("limit"); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > 50 {
			return page, bad("每页展示数量须在 1 到 50 之间")
		}
		page.Limit = limit
	}
	if raw := query.Get("offset"); raw != "" {
		offset, err := strconv.Atoi(raw)
		if err != nil || offset < 0 || offset > 100000 {
			return page, bad("列表偏移量不正确")
		}
		page.Offset = offset
	}
	page.Search = strings.TrimSpace(query.Get("q"))
	if utf8.RuneCountInString(page.Search) > 80 {
		return page, bad("搜索关键词最多 80 个字符")
	}
	return page, nil
}
