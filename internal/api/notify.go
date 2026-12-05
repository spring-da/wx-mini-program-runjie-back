package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"runjie-sofa-interface/internal/domain"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var chinaZone = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return time.FixedZone("CST", 8*3600)
	}
	return loc
}()

func truncateRunes(s string, max int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return strings.TrimSpace(string(runes[:max])) + "…"
}

func shortOrderID(id string) string {
	if len(id) <= 8 {
		return strings.ToUpper(id)
	}
	return strings.ToUpper(id[len(id)-8:])
}

func inquiryPlace(o domain.Order) string {
	if o.Location != nil && o.Location.Name != "" {
		if o.Village != "" && o.Village != o.Location.Name {
			return o.Location.Name + "（" + o.Village + "）"
		}
		return o.Location.Name
	}
	return o.Village
}

func formatInquiryWebhook(event string, o domain.Order) (string, string) {
	title := "新沙发换新咨询 · " + o.Name
	if event == "inquiry.supplemented" {
		title = "客户补充了咨询资料 · " + o.Name
	}
	lines := []string{
		"称呼：" + o.Name,
		"电话：" + o.Phone,
	}
	if place := inquiryPlace(o); place != "" {
		lines = append(lines, "地区："+place)
	}
	if o.SofaType != "" {
		lines = append(lines, "沙发："+o.SofaType)
	}
	if o.ReferenceTitle != "" {
		lines = append(lines, "参考："+o.ReferenceTitle)
	}
	if len(o.MediaIDs) > 0 {
		lines = append(lines, fmt.Sprintf("照片：%d 张", len(o.MediaIDs)))
	}
	if note := truncateRunes(o.Needs, 200); note != "" {
		lines = append(lines, "说明："+note)
	}
	at := o.UpdatedAt
	if at.IsZero() {
		at = time.Now()
	}
	lines = append(lines, fmt.Sprintf("编号：%s · %s", shortOrderID(o.ID), at.In(chinaZone).Format("2006-01-02 15:04")))
	return title, strings.Join(lines, "\n")
}

func orderWebhookSummary(o domain.Order) map[string]any {
	if o.ID == "" {
		return map[string]any{}
	}
	return map[string]any{
		"id":             o.ID,
		"shortId":        shortOrderID(o.ID),
		"name":           o.Name,
		"phone":          o.Phone,
		"village":        o.Village,
		"sofaType":       o.SofaType,
		"referenceTitle": o.ReferenceTitle,
		"photoCount":     len(o.MediaIDs),
		"status":         o.Status,
	}
}

func signHMACBase64(key, message []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write(message)
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func buildWebhookRequest(ctx context.Context, rawURL, secret, event, title, body string, order map[string]any) (*http.Request, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Hostname() == "" {
		return nil, errors.New("invalid webhook URL")
	}
	host := strings.ToLower(parsed.Hostname())
	combined := title + "\n" + body
	var payload map[string]any
	switch host {
	case "qyapi.weixin.qq.com":
		payload = map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": combined},
		}
	case "oapi.dingtalk.com":
		payload = map[string]any{
			"msgtype": "text",
			"text":    map[string]string{"content": combined},
		}
		if secret != "" {
			ts := strconv.FormatInt(time.Now().UnixMilli(), 10)
			sig := signHMACBase64([]byte(secret), []byte(ts+"\n"+secret))
			q := parsed.Query()
			q.Set("timestamp", ts)
			q.Set("sign", sig)
			parsed.RawQuery = q.Encode()
		}
	case "open.feishu.cn", "open.larksuite.com":
		payload = map[string]any{
			"msg_type": "text",
			"content":  map[string]string{"text": combined},
		}
		if secret != "" {
			ts := strconv.FormatInt(time.Now().Unix(), 10)
			payload["timestamp"] = ts
			payload["sign"] = signHMACBase64([]byte(ts+"\n"+secret), nil)
		}
	case "sctapi.ftqq.com":
		payload = map[string]any{
			"title": title,
			"desp":  body,
		}
	default:
		payload = map[string]any{
			"event":   event,
			"title":   title,
			"body":    body,
			"content": combined,
			"order":   order,
		}
	}
	rawBody, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, parsed.String(), bytes.NewReader(rawBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", "runjie-sofa-notifier/1.0")
	if secret != "" && host != "qyapi.weixin.qq.com" && host != "oapi.dingtalk.com" &&
		host != "open.feishu.cn" && host != "open.larksuite.com" && host != "sctapi.ftqq.com" {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(rawBody)
		req.Header.Set("X-Webhook-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	return req, nil
}

func (s *Server) sendWebhook(ctx context.Context, event, title, body string, order domain.Order) error {
	req, err := buildWebhookRequest(ctx, s.Config.NotifyWebhookURL, s.Config.NotifyWebhookSecret, event, title, body, orderWebhookSummary(order))
	if err != nil {
		return err
	}
	client := s.NotifyClient
	if client == nil {
		client = s.Client
	}
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	res, err := client.Do(req)
	if err != nil {
		return errors.New("webhook request failed")
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("webhook returned HTTP %d", res.StatusCode)
	}
	return nil
}

func (s *Server) notifyInquiryAsync(event string, o domain.Order) {
	if strings.TrimSpace(s.Config.NotifyWebhookURL) == "" {
		return
	}
	slots := s.notifySlots
	if slots != nil {
		select {
		case slots <- struct{}{}:
		default:
			slog.Warn("inquiry webhook queue full", "event", event, "orderId", o.ID)
			return
		}
	}
	go func() {
		if slots != nil {
			defer func() { <-slots }()
		}
		defer func() {
			if v := recover(); v != nil {
				slog.Error("inquiry webhook panic", "event", event, "orderId", o.ID, "error", v)
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		title, body := formatInquiryWebhook(event, o)
		if err := s.sendWebhook(ctx, event, title, body, o); err != nil {
			slog.Warn("inquiry webhook delivery failed", "event", event, "orderId", o.ID, "error", err)
		}
	}()
}

func (s *Server) testNotify(w http.ResponseWriter, r *http.Request) error {
	u, err := s.admin(r)
	if err != nil {
		return err
	}
	if strings.TrimSpace(s.Config.NotifyWebhookURL) == "" {
		return bad("服务端尚未配置 NOTIFY_WEBHOOK_URL")
	}
	if !s.limits.allow("admin-notify-test:"+u.ID, 5, time.Minute) {
		return apiError{429, "测试过于频繁，请稍后再试"}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	title := "【测试通知】闰姐的沙发衣橱新咨询提醒已连通"
	body := fmt.Sprintf("当顾客提交新咨询或补充照片位置时，系统会第一时间推送到这里。\n时间：%s", time.Now().In(chinaZone).Format("2006-01-02 15:04"))
	if err := s.sendWebhook(ctx, "inquiry.test", title, body, domain.Order{}); err != nil {
		return apiError{502, "测试通知发送失败，请检查 Webhook 地址或网络"}
	}
	write(w, 200, map[string]bool{"sent": true})
	return nil
}
