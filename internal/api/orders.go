package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"runjie-sofa-interface/internal/domain"
	"runjie-sofa-interface/internal/store"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

var phonePattern = regexp.MustCompile(`^[0-9+() -]{6,24}$`)
var inquiryMobilePattern = regexp.MustCompile(`^(?:(?:\+86|0086)[ -]*)?(1[3-9](?:[ -]*[0-9]){9})$`)

const maxConsultationPhotos = 6
const inquiryMobileError = "请输入有效的 11 位中国大陆手机号"

func parseInquiryLocation(raw json.RawMessage) (*domain.InquiryLocation, error) {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	var input struct {
		Name      string   `json:"name"`
		Address   string   `json:"address"`
		Latitude  *float64 `json:"latitude"`
		Longitude *float64 `json:"longitude"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil || input.Latitude == nil || input.Longitude == nil ||
		*input.Latitude < -90 || *input.Latitude > 90 || *input.Longitude < -180 || *input.Longitude > 180 {
		return nil, bad("地图位置不正确，请重新选择")
	}
	name, address := strings.TrimSpace(input.Name), strings.TrimSpace(input.Address)
	if (name == "" && address == "") || utf8.RuneCountInString(name) > 100 || utf8.RuneCountInString(address) > 250 {
		return nil, bad("地图位置名称或地址不正确，请重新选择")
	}
	return &domain.InquiryLocation{Name: name, Address: address, Latitude: *input.Latitude, Longitude: *input.Longitude}, nil
}

func sameInquiryLocation(a, b *domain.InquiryLocation) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func validPhone(phone string) bool {
	if !phonePattern.MatchString(phone) {
		return false
	}
	digits := 0
	for _, char := range phone {
		if char >= '0' && char <= '9' {
			digits++
		}
	}
	return digits >= 6
}

func normalizeInquiryMobile(phone string) string {
	phone = strings.TrimSpace(phone)
	if len(phone) > 24 {
		return ""
	}
	match := inquiryMobilePattern.FindStringSubmatch(phone)
	if match == nil {
		return ""
	}
	return strings.ReplaceAll(strings.ReplaceAll(match[1], " ", ""), "-", "")
}

func (s *Server) createOrder(w http.ResponseWriter, r *http.Request) error {
	u, e := s.user(r)
	if e != nil {
		return e
	}
	var v struct {
		Name            string          `json:"name"`
		Phone           string          `json:"phone"`
		Village         string          `json:"village"`
		Location        json.RawMessage `json:"location"`
		SofaType        string          `json:"sofaType"`
		Needs           string          `json:"needs"`
		DesiredDate     string          `json:"desiredDate"`
		ReferenceID     string          `json:"referenceId"`
		MediaIDs        []string        `json:"mediaIds"`
		RequestKey      string          `json:"requestKey"`
		PrivacyAccepted bool            `json:"privacyAccepted"`
	}
	if e = decode(w, r, &v); e != nil {
		return e
	}
	if !v.PrivacyAccepted {
		return bad("请先阅读并同意隐私说明")
	}
	if v.RequestKey == "" || len(v.RequestKey) > 100 {
		return bad("缺少本次提交编号，请重试")
	}
	saved, e := s.Repo.OrderByRequestKey(r.Context(), u.ID, v.RequestKey)
	if e == nil {
		return s.sendOrder(w, r, saved, false)
	}
	if !errors.Is(e, store.ErrNotFound) {
		return e
	}
	if !s.limits.allow("create:"+u.ID, 10, time.Minute) {
		return apiError{429, "提交较频繁，请稍后重试"}
	}
	v.Phone = normalizeInquiryMobile(v.Phone)
	if v.Phone == "" {
		return bad(inquiryMobileError)
	}
	v.Village = strings.TrimSpace(v.Village)
	location, e := parseInquiryLocation(v.Location)
	if e != nil {
		return e
	}
	var locName, locAddress string
	if location != nil {
		locName, locAddress = location.Name, location.Address
	}
	combinedText := joinModerationFields(v.Name, v.Village, locName, locAddress, v.SofaType, v.Needs)
	if e = s.checkUserNotBlocked(r, u, "order_create", combinedText); e != nil {
		return e
	}
	if e = s.moderateUserText(r, u, "order_create", 3, combinedText, "提交内容包含不文明或敏感词，请文明用语并调整后重试"); e != nil {
		return e
	}
	if v.Village == "" && location == nil {
		return bad("请填写所在村镇或选择地图位置")
	}
	if strings.TrimSpace(v.Name) == "" || utf8.RuneCountInString(v.Name) > 30 || utf8.RuneCountInString(v.Village) > 100 || utf8.RuneCountInString(v.Needs) > 1000 || len(v.SofaType) > 80 {
		return bad("请检查称呼、所在村镇及需求内容")
	}
	if len(v.MediaIDs) > maxConsultationPhotos {
		return bad("咨询照片最多上传 6 张")
	}
	if v.DesiredDate != "" {
		if _, e = time.Parse("2006-01-02", v.DesiredDate); e != nil {
			return bad("期望日期格式不正确")
		}
	}
	setting, e := s.Repo.Settings(r.Context())
	if e != nil {
		return e
	}
	if setting.BookingStatus == "paused" {
		return apiError{409, "暂时无法接收线上需求，请电话咨询"}
	}
	if e = s.validateMedia(r.Context(), v.MediaIDs, "consultation", u.ID); e != nil {
		return e
	}
	now := time.Now()
	o := domain.Order{ID: newID("o_"), UserID: u.ID, RequestKey: v.RequestKey, Name: strings.TrimSpace(v.Name), Phone: v.Phone, Village: v.Village, Location: location, SofaType: v.SofaType, Needs: v.Needs, DesiredDate: v.DesiredDate, ReferenceID: v.ReferenceID, MediaIDs: v.MediaIDs, Status: "pending", Version: 1, Quotes: []domain.Quote{}, Events: []domain.Event{{Status: "pending", Text: "需求已收到，等待闰姐与您沟通", At: now}}, SubmitIP: s.clientIP(r), CreatedAt: now, UpdatedAt: now}
	if v.ReferenceID != "" {
		c, e := s.Repo.Content(r.Context(), v.ReferenceID)
		if errors.Is(e, store.ErrNotFound) || (e == nil && (!c.Published || s.hiddenFixture(c.ID))) {
			return bad("参考案例或布料已下架，请重新选择")
		}
		if e != nil {
			return e
		}
		o.ReferenceTitle = c.Title
		if c.Kind == "fabric" {
			o.ReferenceTitle = c.FabricCode + " · " + c.Title
		}
	}
	saved, e = s.Repo.CreateOrder(r.Context(), o)
	if e != nil {
		return e
	}
	if saved.ID == o.ID {
		s.notifyInquiryAsync("inquiry.created", saved)
	}
	return s.sendOrder(w, r, saved, false)
}
func (s *Server) orders(w http.ResponseWriter, r *http.Request) error {
	u, e := s.user(r)
	if e != nil {
		return e
	}
	return s.listOrders(w, r, u.ID, false)
}
func (s *Server) adminOrders(w http.ResponseWriter, r *http.Request) error {
	if _, e := s.admin(r); e != nil {
		return e
	}
	if r.URL.Query().Get("view") == "pending-count" {
		count, e := s.Repo.PendingOrderCount(r.Context())
		if e != nil {
			return e
		}
		write(w, 200, map[string]int{"pendingCount": count})
		return nil
	}
	return s.listOrders(w, r, "", true)
}
func (s *Server) listOrders(w http.ResponseWriter, r *http.Request, user string, admin bool) error {
	query := r.URL.Query()
	page, e := parseListPage(query)
	if e != nil {
		return e
	}
	if admin {
		switch status := query.Get("followUp"); status {
		case "", "follow-up", "replied", "unreplied", "contacted", "waiting_customer", "customer_updated":
			page.FollowUp = status
		default:
			return bad("跟进状态不正确")
		}
	} else {
		page.Search = ""
	}
	paged := query.Get("paged") == "1"
	limit := page.Limit
	if paged {
		page.Limit++
	}
	list, e := s.Repo.OrderPage(r.Context(), user, page, query.Get("view") == "summary")
	if e != nil {
		return e
	}
	hasMore := len(list) > limit
	if hasMore {
		list = list[:limit]
	}
	for i := range list {
		if !admin {
			list[i].InternalNote = ""
			list[i].FollowUp = ""
			list[i].SubmitIP = ""
			list[i].UserTag = ""
			list[i].UserBlocked = false
		}
		list[i].Images = []domain.Media{}
		list[i].Location = nil
	}
	if paged {
		write(w, 200, listResult[domain.Order]{Items: list, HasMore: hasMore})
	} else {
		write(w, 200, list)
	}
	return nil
}
func (s *Server) order(w http.ResponseWriter, r *http.Request) error {
	u, e := s.user(r)
	if e != nil {
		return e
	}
	v, e := s.Repo.Order(r.Context(), r.PathValue("id"))
	if e != nil {
		return e
	}
	if v.UserID != u.ID {
		return store.ErrNotFound
	}
	return s.sendOrder(w, r, v, false)
}
func (s *Server) adminOrder(w http.ResponseWriter, r *http.Request) error {
	if _, e := s.admin(r); e != nil {
		return e
	}
	v, e := s.Repo.Order(r.Context(), r.PathValue("id"))
	if e != nil {
		return e
	}
	return s.sendOrder(w, r, v, true)
}
func (s *Server) orderResponse(ctx context.Context, v domain.Order, admin bool) (domain.Order, error) {
	if !admin {
		v.InternalNote = ""
		v.FollowUp = ""
		v.SubmitIP = ""
		v.UserTag = ""
		v.UserBlocked = false
	} else {
		v.UserTag = domain.VisitorTag(v.UserID)
		blocked, _, err := s.Repo.IsUserBlocked(ctx, v.UserID)
		if err != nil {
			return v, err
		}
		v.UserBlocked = blocked
	}
	var err error
	v.Images, err = s.hydrateMedia(ctx, v.MediaIDs)
	if admin {
		for i := range v.Images {
			if v.Images[i].Purpose == "consultation" {
				scope := "&orderId=" + url.QueryEscape(v.ID)
				v.Images[i].URL += scope
				v.Images[i].ThumbnailURL += scope
			}
		}
	}
	return v, err
}

func (s *Server) sendOrder(w http.ResponseWriter, r *http.Request, v domain.Order, admin bool) error {
	response, e := s.orderResponse(r.Context(), v, admin)
	if e != nil {
		return e
	}
	write(w, 200, response)
	return nil
}

func (s *Server) updateOrder(w http.ResponseWriter, r *http.Request, v domain.Order, expected int, admin bool) error {
	ctx := r.Context()
	response, e := s.orderResponse(ctx, v, admin)
	if e != nil {
		return e
	}
	if e = s.Repo.UpdateOrder(ctx, v, expected); e != nil {
		return e
	}
	write(w, 200, response)
	return nil
}

type orderAction struct {
	Action   string          `json:"action"`
	Version  int             `json:"version"`
	QuoteID  string          `json:"quoteId"`
	Message  string          `json:"message"`
	Status   string          `json:"status"`
	Note     string          `json:"note"`
	Quote    domain.Quote    `json:"quote"`
	Phone    string          `json:"phone"`
	Village  *string         `json:"village"`
	Needs    *string         `json:"needs"`
	Location json.RawMessage `json:"location"`
	MediaIDs []string        `json:"mediaIds"`
}

func (s *Server) orderAction(w http.ResponseWriter, r *http.Request) error {
	u, e := s.user(r)
	if e != nil {
		return e
	}
	v, e := s.Repo.Order(r.Context(), r.PathValue("id"))
	if e != nil {
		return e
	}
	if v.UserID != u.ID {
		return store.ErrNotFound
	}
	var a orderAction
	if e = decode(w, r, &a); e != nil {
		return e
	}
	if a.Action == "supplement" {
		return s.supplementOrder(w, r, u, v, a)
	}
	if a.Version != v.Version {
		return store.ErrConflict
	}
	now := time.Now()
	text := ""
	switch a.Action {
	case "confirm":
		if v.Status != "quoted" || len(v.Quotes) == 0 {
			return bad("当前没有待确认的报价")
		}
		q := &v.Quotes[len(v.Quotes)-1]
		if q.ID != a.QuoteID {
			return store.ErrConflict
		}
		q.ConfirmedAt = &now
		v.Status = "scheduled"
		text = "客户已确认当前报价与工期，等待安排制作"
	case "cancel":
		if v.Status != "pending" && v.Status != "discussing" {
			return bad("当前阶段请联系闰姐申请取消")
		}
		v.Status = "cancelled"
		text = "客户已取消本次需求"
	case "request":
		if v.Status == "cancelled" || v.Status == "declined" || v.Status == "completed" {
			return bad("本次需求已结束，请电话联系")
		}
		if strings.TrimSpace(a.Message) == "" || len(a.Message) > 1500 {
			return bad("请填写需要修改或取消的内容")
		}
		if v.ChangeRequest != "" {
			return apiError{409, "已有待处理的沟通申请，请等待回复"}
		}
		if e = s.checkUserNotBlocked(r, u, "order_request", a.Message); e != nil {
			return e
		}
		if e = s.moderateUserText(r, u, "order_request", 3, a.Message, "沟通内容包含不文明或敏感词，请调整后重试"); e != nil {
			return e
		}
		if !s.limits.allow("order-request:"+u.ID, 6, time.Minute) {
			return apiError{429, "沟通申请提交较频繁，请稍后重试"}
		}
		v.ChangeRequest = a.Message
		text = "客户提出沟通申请：" + a.Message
	default:
		return bad("不支持的操作")
	}
	v.Events = append(v.Events, domain.Event{Status: v.Status, Text: text, At: now})
	v.UpdatedAt = now
	v.Version++
	return s.updateOrder(w, r, v, a.Version, false)
}

func (s *Server) supplementOrder(w http.ResponseWriter, r *http.Request, u domain.User, v domain.Order, a orderAction) error {
	phone := strings.TrimSpace(a.Phone)
	if phone != "" && phone != v.Phone {
		phone = normalizeInquiryMobile(phone)
		if phone == "" {
			return bad(inquiryMobileError)
		}
	}
	if a.Version < 1 || (phone == "" && a.Village == nil && a.Needs == nil && len(a.Location) == 0 && len(a.MediaIDs) == 0) {
		return bad("请修改联系资料、位置、需求说明或添加照片")
	}
	if len(a.MediaIDs) > maxConsultationPhotos {
		return bad("咨询照片最多上传 6 张")
	}
	ids := slices.Clone(v.MediaIDs)
	for _, id := range a.MediaIDs {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	village, needs, location := v.Village, v.Needs, v.Location
	if a.Village != nil {
		village = strings.TrimSpace(*a.Village)
	}
	if a.Needs != nil {
		needs = strings.TrimSpace(*a.Needs)
		if utf8.RuneCountInString(needs) > 1000 {
			return bad("需求说明最多填写 1000 字")
		}
	}
	if len(a.Location) > 0 {
		var err error
		location, err = parseInquiryLocation(a.Location)
		if err != nil {
			return err
		}
	}
	// The same payload can be retried after the update committed but the response was lost.
	if (phone == "" || phone == v.Phone) && village == v.Village && needs == v.Needs && sameInquiryLocation(location, v.Location) &&
		len(ids) == len(v.MediaIDs) {
		return s.sendOrder(w, r, v, false)
	}
	if a.Version != v.Version {
		return store.ErrConflict
	}
	var locName, locAddress string
	if location != nil {
		locName, locAddress = location.Name, location.Address
	}
	supplementText := joinModerationFields(village, locName, locAddress, needs)
	if err := s.checkUserNotBlocked(r, u, "order_supplement", joinModerationFields(phone, supplementText)); err != nil {
		return err
	}
	if a.Village != nil || a.Needs != nil || len(a.Location) > 0 {
		if err := s.moderateUserText(r, u, "order_supplement", 3, supplementText, "补充内容包含不文明或敏感词，请调整后重试"); err != nil {
			return err
		}
	}
	if (a.Village != nil || len(a.Location) > 0) && ((village == "" && location == nil) || utf8.RuneCountInString(village) > 100) {
		return bad("请填写所在村镇或选择地图位置")
	}
	switch v.Status {
	case "pending", "discussing", "quoted":
	default:
		return bad("这条需求已进入后续阶段，请联系闰姐补充资料")
	}
	if len(ids) > maxConsultationPhotos && len(ids) > len(v.MediaIDs) {
		return bad("咨询照片最多上传 6 张")
	}
	if err := s.validateMedia(r.Context(), ids[len(v.MediaIDs):], "consultation", v.UserID); err != nil {
		return err
	}
	if phone != "" {
		v.Phone = phone
	}
	v.Village, v.Needs, v.Location = village, needs, location
	v.MediaIDs = ids
	v.FollowUp = "customer_updated"
	v.UpdatedAt = time.Now()
	v.Version++
	if err := s.updateOrder(w, r, v, a.Version, false); err != nil {
		return err
	}
	s.notifyInquiryAsync("inquiry.supplemented", v)
	return nil
}

func (s *Server) adminOrderAction(w http.ResponseWriter, r *http.Request) error {
	if _, e := s.admin(r); e != nil {
		return e
	}
	v, e := s.Repo.Order(r.Context(), r.PathValue("id"))
	if e != nil {
		return e
	}
	var a orderAction
	if e = decode(w, r, &a); e != nil {
		return e
	}
	if a.Version != v.Version {
		return store.ErrConflict
	}
	if len(a.Note) > 6000 || (a.Action != "reply" && len(a.Message) > 1500) {
		return bad("备注过长")
	}
	now := time.Now()
	text := ""
	switch a.Action {
	case "status":
		// Legacy production actions remain available for existing records.
		if !domain.CanTransition(v.Status, a.Status) {
			return bad("当前阶段不能直接变更到该状态")
		}
		if (a.Status == "cancelled" || a.Status == "declined") && strings.TrimSpace(a.Message) == "" {
			return bad("请填写取消或无法承接的原因")
		}
		v.Status = a.Status
		text = "状态更新为“" + domain.StatusLabels[v.Status] + "”"
		if a.Message != "" {
			text += "：" + a.Message
		}
	case "note":
		v.InternalNote = a.Note
	case "follow_up":
		switch a.Status {
		case "", "contacted", "waiting_customer":
		default:
			return bad("请选择有效的跟进状态")
		}
		if v.FollowUp == a.Status {
			return s.sendOrder(w, r, v, true)
		}
		v.FollowUp = a.Status
	case "reply":
		message := strings.TrimSpace(a.Message)
		if message == "" || utf8.RuneCountInString(message) > 500 {
			return bad("请填写 1 至 500 字的回复")
		}
		v.Replies = append(v.Replies, domain.Reply{ID: newID("r_"), Text: message, CreatedAt: now})
		if v.FollowUp == "customer_updated" {
			v.FollowUp = ""
		}
		text = "闰姐回复了这条需求"
	case "resolve":
		if v.ChangeRequest == "" {
			return bad("没有待处理的沟通申请")
		}
		if strings.TrimSpace(a.Message) == "" {
			return bad("请填写与客户沟通的处理结果")
		}
		v.ChangeRequest = ""
		text = "沟通申请处理结果：" + a.Message
	case "quote":
		if v.Status != "discussing" && v.Status != "quoted" && v.Status != "scheduled" {
			return bad("请先进入沟通中；已开始制作的订单请先协商变更")
		}
		q := a.Quote
		if len(q.Items) == 0 || len(q.Items) > 20 || strings.TrimSpace(q.Scope) == "" || strings.TrimSpace(q.Dimensions) == "" || strings.TrimSpace(q.Fabric) == "" || strings.TrimSpace(q.Pieces) == "" || strings.TrimSpace(q.Delivery) == "" {
			return bad("请完整填写制作范围、尺寸、布料、件数、费用和交付方式")
		}
		if len(q.Scope) > 3000 || len(q.Dimensions) > 1500 || len(q.Fabric) > 1500 || len(q.Delivery) > 1000 || len(q.Pieces) > 100 {
			return bad("报价内容过长")
		}
		if _, e = time.Parse("2006-01-02", q.DueDate); e != nil {
			return bad("请填写预计完成日期")
		}
		q.Total = 0
		for _, item := range q.Items {
			if strings.TrimSpace(item.Name) == "" || len(item.Name) > 120 || item.Amount < 0 || item.Amount > 100000000 {
				return bad("费用名称或金额不正确")
			}
			q.Total += item.Amount
		}
		if q.Total <= 0 || q.Total > 100000000 {
			return bad("报价总额不正确")
		}
		q.ID = newID("q_")
		q.Version = len(v.Quotes) + 1
		q.CreatedAt = now
		q.ConfirmedAt = nil
		v.Quotes = append(v.Quotes, q)
		v.Status = "quoted"
		text = "闰姐发送了新的报价，请确认制作内容、费用和工期"
	default:
		return bad("不支持的操作")
	}
	if text != "" {
		v.Events = append(v.Events, domain.Event{Status: v.Status, Text: text, At: now})
	}
	v.UpdatedAt = now
	v.Version++
	return s.updateOrder(w, r, v, a.Version, true)
}
