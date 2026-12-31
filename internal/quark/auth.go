package quark

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"cloudstrm/internal/store"
)

const qrLifetime = 5 * time.Minute

type qrSession struct {
	mu         sync.Mutex
	queryToken string
	expiresAt  time.Time
	state      string // pending | authorized | expired | error
	message    string
}

type QRCode struct {
	SessionID string    `json:"session_id"`
	ImageSrc  string    `json:"image_src"`
	ExpiresAt time.Time `json:"expires_at"`
}

type QRPollResult struct {
	Status  string `json:"status"` // pending | authorized | expired | error
	Message string `json:"message,omitempty"`
}

func (c *Client) StartQR(ctx context.Context) (QRCode, error) {
	params := url.Values{
		"auth_type": {"code"},
		"client_id": {ClientID},
		"scope":     {"netdisk"},
		"qrcode":    {"1"},
		"qr_width":  {"460"},
		"qr_height": {"460"},
	}
	status, body, err := c.getRaw(ctx, "/oauth/authorize", params, "")
	if err != nil {
		return QRCode{}, err
	}
	env, err := decodeEnvelope(body)
	if err != nil {
		return QRCode{}, err
	}
	if apiErr := env.err(status); apiErr != nil {
		return QRCode{}, apiErr
	}
	var resp struct {
		QRData     string `json:"qr_data"`
		QueryToken string `json:"query_token"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return QRCode{}, fmt.Errorf("夸克授权接口返回了无法解析的二维码")
	}
	if resp.QueryToken == "" || resp.QRData == "" {
		return QRCode{}, fmt.Errorf("夸克授权接口未返回二维码")
	}
	now := c.now()
	sess := &qrSession{
		queryToken: resp.QueryToken,
		expiresAt:  now.Add(qrLifetime),
		state:      "pending",
	}
	id := store.RandomToken(18)
	c.qrMu.Lock()
	if c.sessions == nil {
		c.sessions = make(map[string]*qrSession)
	}
	for sid, old := range c.sessions {
		old.mu.Lock()
		expired := now.After(old.expiresAt)
		old.mu.Unlock()
		if expired {
			delete(c.sessions, sid)
		}
	}
	if len(c.sessions) >= 16 {
		var oldestID string
		var oldest time.Time
		for sid, s := range c.sessions {
			if oldestID == "" || s.expiresAt.Before(oldest) {
				oldestID, oldest = sid, s.expiresAt
			}
		}
		delete(c.sessions, oldestID)
	}
	c.sessions[id] = sess
	c.qrMu.Unlock()

	image := strings.TrimSpace(resp.QRData)
	if !strings.HasPrefix(image, "data:") {
		image = "data:image/jpeg;base64," + image
	}
	return QRCode{SessionID: id, ImageSrc: image, ExpiresAt: sess.expiresAt}, nil
}

func (c *Client) PollQR(ctx context.Context, sessionID string) (QRPollResult, error) {
	c.qrMu.Lock()
	sess := c.sessions[sessionID]
	c.qrMu.Unlock()
	if sess == nil {
		return QRPollResult{}, ErrQRSession
	}
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.state == "authorized" {
		return QRPollResult{Status: "authorized", Message: sess.message}, nil
	}
	if sess.state == "expired" || sess.state == "error" {
		return QRPollResult{Status: sess.state, Message: sess.message}, nil
	}
	if c.now().After(sess.expiresAt) {
		sess.state = "expired"
		sess.message = "二维码已过期，请刷新后重新扫码"
		return QRPollResult{Status: "expired", Message: sess.message}, nil
	}

	params := url.Values{
		"client_id":   {ClientID},
		"scope":       {"netdisk"},
		"query_token": {sess.queryToken},
	}
	status, body, err := c.getRaw(ctx, "/oauth/code", params, "")
	if err != nil {
		return QRPollResult{}, err
	}
	env, err := decodeEnvelope(body)
	if err != nil {
		return QRPollResult{}, err
	}
	if apiErr := env.err(status); apiErr != nil {
		if apiErr.Errno == 11003 {
			return QRPollResult{Status: "pending", Message: "等待在夸克 App 中确认登录"}, nil
		}
		// The upstream may report expiry through an error string or a non-11003
		// error while polling. Require the user to refresh instead of looping.
		sess.state = "expired"
		sess.message = apiErr.Error()
		if strings.Contains(apiErr.Info, "过期") || strings.Contains(apiErr.Info, "失效") {
			sess.message = "二维码已过期，请刷新后重新扫码"
		}
		return QRPollResult{Status: sess.state, Message: sess.message}, nil
	}
	var resp struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return QRPollResult{}, fmt.Errorf("夸克授权响应无法解析")
	}
	if resp.Code == "" {
		return QRPollResult{Status: "pending", Message: "等待在夸克 App 中确认登录"}, nil
	}

	td, err := c.exchangeToken(ctx, map[string]string{"code": resp.Code})
	if err != nil {
		var ae *APIError
		if errors.As(err, &ae) {
			sess.state = "expired"
			sess.message = "授权未完成或授权码已失效，请刷新二维码重试"
			return QRPollResult{Status: sess.state, Message: sess.message}, nil
		}
		return QRPollResult{}, err
	}
	c.mu.Lock()
	c.applyTokenLocked(td)
	persistErr := c.persistLocked()
	c.mu.Unlock()
	if persistErr != nil {
		return QRPollResult{}, fmt.Errorf("保存夸克登录信息失败: %w", persistErr)
	}
	sess.state = "authorized"
	sess.message = "夸克TV连接成功"
	return QRPollResult{Status: "authorized", Message: sess.message}, nil
}

// RefreshNow is used by the "refresh connection" admin action. It forces a
// refresh even when the stored expiry looks healthy.
func (c *Client) RefreshNow(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.refreshToken == "" {
		return ErrNotLoggedIn
	}
	if err := c.refreshLocked(ctx); err != nil {
		return err
	}
	return nil
}
