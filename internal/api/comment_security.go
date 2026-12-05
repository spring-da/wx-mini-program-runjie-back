package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"runjie-sofa-interface/internal/domain"
	"time"
)

func (s *Server) wechatPost(ctx context.Context, path string, payload any, result any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.weixin.qq.com"+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := s.Client.Do(req)
	if err != nil {
		return apiError{503, "评论检查暂不可用，请稍后重试"}
	}
	defer response.Body.Close()
	if response.StatusCode != 200 || json.NewDecoder(io.LimitReader(response.Body, 65536)).Decode(result) != nil {
		return apiError{503, "评论检查暂不可用，请稍后重试"}
	}
	return nil
}

func (s *Server) commentAccessToken(ctx context.Context) (string, error) {
	s.wechatTokenMu.Lock()
	defer s.wechatTokenMu.Unlock()
	if s.wechatToken != "" && time.Now().Before(s.wechatTokenExpiry) {
		return s.wechatToken, nil
	}
	var result struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		ErrCode     int    `json:"errcode"`
	}
	err := s.wechatPost(ctx, "/cgi-bin/stable_token", map[string]any{
		"grant_type": "client_credential", "appid": s.Config.AppID, "secret": s.Config.AppSecret, "force_refresh": false,
	}, &result)
	if err != nil {
		return "", err
	}
	if result.ErrCode != 0 || result.AccessToken == "" || result.ExpiresIn <= 0 {
		return "", apiError{503, "评论检查暂不可用，请稍后重试"}
	}
	s.wechatToken = result.AccessToken
	s.wechatTokenExpiry = time.Now().Add(time.Duration(result.ExpiresIn)*time.Second - 30*time.Second)
	return s.wechatToken, nil
}

func (s *Server) checkWechatText(ctx context.Context, u domain.User, scene int, text string) (int, bool, error) {
	if s.Config.Env != "production" {
		return 0, false, nil
	}
	for attempt := range 2 {
		token, err := s.commentAccessToken(ctx)
		if err != nil {
			return 0, false, err
		}
		var result struct {
			ErrCode int `json:"errcode"`
			Result  struct {
				Suggest string `json:"suggest"`
				Label   int    `json:"label"`
			} `json:"result"`
		}
		err = s.wechatPost(ctx, "/wxa/msg_sec_check?access_token="+url.QueryEscape(token), map[string]any{
			"openid": u.OpenID, "version": 2, "scene": scene, "content": text,
		}, &result)
		if err != nil {
			return 0, false, err
		}
		if result.ErrCode == 40001 || result.ErrCode == 42001 {
			s.wechatTokenMu.Lock()
			if s.wechatToken == token {
				s.wechatToken = ""
			}
			s.wechatTokenMu.Unlock()
			if attempt == 0 {
				continue
			}
		}
		if result.ErrCode != 0 {
			return 0, false, apiError{503, "内容检查暂不可用，请稍后重试"}
		}
		if result.Result.Suggest != "pass" {
			return result.Result.Label, true, nil
		}
		return 0, false, nil
	}
	return 0, false, apiError{503, "内容检查暂不可用，请稍后重试"}
}
