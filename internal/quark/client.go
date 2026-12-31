// Package quark implements the Quark TV OAuth and cloud-drive endpoints used
// by Cloud STRM. It intentionally has no dependency on a browser or on OpenList.
package quark

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"cloudstrm/internal/store"
)

const (
	DefaultAPIBase   = "https://open-api-drive.quark.cn"
	DefaultCodeBase  = "https://api.extscreen.com/quarkdrive"
	FallbackCodeBase = "http://api.extscreen.com/quarkdrive"
	ClientID         = "d3194e61504e493eb6222857bccfed94"
	SignKey          = "kw2dvtd7p4t3pjl2d9ed9yc8yej8kw2d"
	AppVersion       = "1.8.2.2"
	UserAgent        = "Mozilla/5.0 (Linux; U; Android 13; zh-cn; M2004J7AC Build/UKQ1.231108.001) AppleWebKit/533.1 (KHTML, like Gecko) Mobile Safari/533.1"
	maxAPIResponse   = 16 << 20
)

var (
	ErrNotLoggedIn  = errors.New("尚未连接夸克TV，请先扫码登录")
	ErrReauthNeeded = errors.New("夸克TV登录已失效，请重新扫码登录")
	ErrQRSession    = errors.New("二维码会话不存在或已过期，请刷新二维码")
	ErrQRExpired    = errors.New("二维码已过期，请刷新后重新扫码")
	errPendingAuth  = errors.New("等待扫码确认")
)

// APIError is an error envelope returned by the Quark API. Its message never
// includes request URLs or tokens.
type APIError struct {
	HTTPStatus int
	Status     int
	Errno      int
	Info       string
}

func (e *APIError) Error() string {
	info := strings.TrimSpace(e.Info)
	if info == "" {
		info = "夸克接口返回错误"
	}
	return fmt.Sprintf("%s (HTTP %d, errno %d)", info, e.HTTPStatus, e.Errno)
}

type Client struct {
	httpClient *http.Client
	apiBase    string
	codeBases  []string
	deviceID   string
	store      *store.Store
	now        func() time.Time

	mu           sync.Mutex
	accessToken  string
	refreshToken string
	expiresAt    time.Time
	reauthNeeded bool

	qrMu     sync.Mutex
	sessions map[string]*qrSession
}

// New builds a client and loads any persisted token. A missing token is not an
// error: the UI can show the QR login flow. The client reuses the store's
// device id so access-token signatures stay valid across restarts.
func New(st *store.Store) *Client {
	c := &Client{
		httpClient: &http.Client{Timeout: 45 * time.Second},
		apiBase:    DefaultAPIBase,
		codeBases:  []string{DefaultCodeBase, FallbackCodeBase},
		now:        time.Now,
		store:      st,
		sessions:   make(map[string]*qrSession),
	}
	if st != nil {
		c.deviceID = st.EnsureDeviceID()
		if acc := st.GetAccount(); acc != nil {
			c.accessToken = acc.AccessToken
			c.refreshToken = acc.RefreshToken
			c.expiresAt = acc.ExpiresAt
			c.reauthNeeded = acc.ReauthNeeded
		}
	}
	if c.deviceID == "" {
		c.deviceID = store.RandomToken(16)
	}
	return c
}

// Configurable test endpoints. These are not exposed through the admin API.
func (c *Client) SetEndpoints(apiBase string, codeBases ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.apiBase = strings.TrimRight(apiBase, "/")
	cleaned := make([]string, 0, len(codeBases))
	for _, b := range codeBases {
		if b = strings.TrimRight(strings.TrimSpace(b), "/"); b != "" {
			cleaned = append(cleaned, b)
		}
	}
	if len(cleaned) > 0 {
		c.codeBases = cleaned
	}
}

func (c *Client) SetHTTPClient(h *http.Client) { c.httpClient = h }

func (c *Client) SetClock(f func() time.Time) { c.now = f }

type AccountStatus struct {
	Connected    bool      `json:"connected"`
	ReauthNeeded bool      `json:"reauth_needed"`
	ExpiresAt    time.Time `json:"expires_at,omitempty"`
	UpdatedAt    time.Time `json:"updated_at,omitempty"`
	Label        string    `json:"label,omitempty"`
}

func (c *Client) Status() AccountStatus {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := AccountStatus{Connected: c.refreshToken != "", ReauthNeeded: c.reauthNeeded, ExpiresAt: c.expiresAt}
	if st.Connected && c.store != nil {
		if a := c.store.GetAccount(); a != nil {
			st.UpdatedAt = a.UpdatedAt
			st.Label = a.Label
		}
	}
	return st
}

func (c *Client) accountSnapshotLocked() *store.Account {
	if c.refreshToken == "" {
		return nil
	}
	return &store.Account{
		AccessToken:  c.accessToken,
		RefreshToken: c.refreshToken,
		ExpiresAt:    c.expiresAt,
		UpdatedAt:    c.now().UTC(),
		ReauthNeeded: c.reauthNeeded,
		Label:        c.labelLocked(),
	}
}

// label is kept separately from accountSnapshotLocked to avoid dropping the
// stored label on every token update.
func (c *Client) labelLocked() string {
	if c.store != nil {
		if a := c.store.GetAccount(); a != nil && a.Label != "" {
			return a.Label
		}
	}
	return ""
}

func (c *Client) persistLocked() error {
	if c.store == nil {
		return nil
	}
	acc := c.accountSnapshotLocked()
	if acc == nil {
		return c.store.SetAccount(nil)
	}
	// Preserve label through token rotations.
	if existing := c.store.GetAccount(); existing != nil {
		acc.Label = existing.Label
	}
	return c.store.SetAccount(acc)
}

func (c *Client) ClearAccount() error {
	c.mu.Lock()
	c.accessToken, c.refreshToken = "", ""
	c.expiresAt = time.Time{}
	c.reauthNeeded = false
	err := c.persistLocked()
	c.mu.Unlock()
	if err != nil {
		return err
	}
	return nil
}

// UpdateLabel fetches best-effort profile information for display. It never
// causes login to fail if the profile response changes.
func (c *Client) UpdateLabel(ctx context.Context) {
	body, err := c.signedGet(ctx, "/user", url.Values{"method": {"user_info"}})
	if err != nil {
		return
	}
	var resp struct {
		Data map[string]any `json:"data"`
	}
	if json.Unmarshal(body, &resp) != nil {
		return
	}
	label := ""
	for _, k := range []string{"nickname", "name", "username", "user_name"} {
		if v, ok := resp.Data[k].(string); ok && strings.TrimSpace(v) != "" {
			label = strings.TrimSpace(v)
			break
		}
	}
	if label == "" {
		return
	}
	if len([]rune(label)) > 64 {
		label = string([]rune(label)[:64])
	}
	c.mu.Lock()
	if c.store != nil {
		if a := c.store.GetAccount(); a != nil {
			a.Label = label
			if err := c.store.SetAccount(a); err != nil {
				c.mu.Unlock()
				return
			}
		}
	}
	c.mu.Unlock()
}

// SetLabel updates the display label while preserving tokens.
func (c *Client) SetLabel(label string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.store == nil || c.refreshToken == "" {
		return
	}
	if a := c.store.GetAccount(); a != nil {
		a.Label = label
		_ = c.store.SetAccount(a)
	}
}

func (c *Client) headersFor(req *http.Request, method, pathname string) (reqID string) {
	ts := fmt.Sprintf("%d", c.now().UnixMilli())
	sum := md5.Sum([]byte(c.deviceID + ts))
	reqID = hex.EncodeToString(sum[:])
	tokenData := method + "&" + pathname + "&" + ts + "&" + SignKey
	h := sha256.Sum256([]byte(tokenData))
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("x-pan-tm", ts)
	req.Header.Set("x-pan-token", hex.EncodeToString(h[:]))
	req.Header.Set("x-pan-client-id", ClientID)
	return reqID
}

func (c *Client) commonQuery() url.Values {
	q := url.Values{}
	q.Set("access_token", "")
	q.Set("app_ver", AppVersion)
	q.Set("device_id", c.deviceID)
	q.Set("device_brand", "Xiaomi")
	q.Set("platform", "tv")
	q.Set("device_name", "M2004J7AC")
	q.Set("device_model", "M2004J7AC")
	q.Set("build_device", "M2004J7AC")
	q.Set("build_product", "M2004J7AC")
	q.Set("device_gpu", "Adreno (TM) 550")
	q.Set("activity_rect", "{}")
	q.Set("channel", "GENERAL")
	return q
}

func networkError(op string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s: %w", op, err)
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	var ne *net.OpError
	if errors.As(err, &ne) {
		err = ne.Err
	}
	return fmt.Errorf("%s: %v", op, err)
}

func (c *Client) getRaw(ctx context.Context, pathname string, params url.Values, accessToken string) (int, []byte, error) {
	c.mu.Lock()
	apiBase := c.apiBase
	c.mu.Unlock()
	q := c.commonQuery()
	for k, vals := range params {
		for _, v := range vals {
			q.Add(k, v)
		}
	}
	if accessToken != "" {
		q.Set("access_token", accessToken)
	}
	u := apiBase + pathname + "?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, nil, fmt.Errorf("构造夸克请求失败")
	}
	reqID := c.headersFor(req, http.MethodGet, pathname)
	q.Set("req_id", reqID)
	req.URL.RawQuery = q.Encode()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return 0, nil, networkError("请求夸克接口 "+pathname+" 失败", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponse+1))
	if err != nil {
		return resp.StatusCode, nil, networkError("读取夸克接口响应失败", err)
	}
	if len(body) > maxAPIResponse {
		return resp.StatusCode, nil, fmt.Errorf("夸克接口响应过大")
	}
	return resp.StatusCode, body, nil
}

type envelope struct {
	Status    int             `json:"status"`
	Errno     int             `json:"errno"`
	ErrorInfo string          `json:"error_info"`
	ReqID     string          `json:"req_id"`
	Message   string          `json:"message"`
	Data      json.RawMessage `json:"data"`
}

func (e envelope) err(httpStatus int) *APIError {
	if httpStatus < 400 && e.Status >= 0 && e.Errno == 0 && strings.TrimSpace(e.ErrorInfo) == "" {
		return nil
	}
	info := e.ErrorInfo
	if strings.TrimSpace(info) == "" {
		info = e.Message
	}
	if strings.TrimSpace(info) == "" && httpStatus >= 400 {
		info = fmt.Sprintf("HTTP %d", httpStatus)
	}
	return &APIError{HTTPStatus: httpStatus, Status: e.Status, Errno: e.Errno, Info: info}
}

func decodeEnvelope(body []byte) (envelope, error) {
	var env envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return env, fmt.Errorf("夸克接口返回了无法解析的响应")
	}
	return env, nil
}

func isTokenInvalid(err *APIError) bool {
	if err == nil {
		return false
	}
	if err.Status == -1 && (err.Errno == 10001 || err.Errno == 11001) {
		return true
	}
	s := strings.ToLower(err.Info)
	return strings.Contains(s, "access token") || strings.Contains(s, "access_token") ||
		strings.Contains(s, "token无效") || strings.Contains(s, "token 无效")
}

func (c *Client) signedGet(ctx context.Context, pathname string, params url.Values) ([]byte, error) {
	if params == nil {
		params = url.Values{}
	}
	for attempt := 0; attempt < 2; attempt++ {
		token, err := c.accessTokenForRequest(ctx)
		if err != nil {
			return nil, err
		}
		status, body, err := c.getRaw(ctx, pathname, params, token)
		if err != nil {
			return nil, err
		}
		env, err := decodeEnvelope(body)
		if err != nil {
			return nil, err
		}
		apiErr := env.err(status)
		if apiErr == nil {
			return body, nil
		}
		if attempt == 0 && isTokenInvalid(apiErr) {
			if err := c.refreshAfterInvalid(ctx, token); err != nil {
				return nil, err
			}
			continue
		}
		return nil, apiErr
	}
	return nil, fmt.Errorf("夸克授权刷新后请求仍失败")
}

// accessTokenForRequest returns a valid access token, refreshing proactively
// when the recorded expiry is within five minutes.
func (c *Client) accessTokenForRequest(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.refreshToken == "" {
		return "", ErrNotLoggedIn
	}
	if c.reauthNeeded {
		return "", ErrReauthNeeded
	}
	now := c.now()
	if c.accessToken != "" && (c.expiresAt.IsZero() || c.expiresAt.After(now.Add(5*time.Minute))) {
		return c.accessToken, nil
	}
	if err := c.refreshLocked(ctx); err != nil {
		return "", err
	}
	return c.accessToken, nil
}

func (c *Client) refreshAfterInvalid(ctx context.Context, usedToken string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	// Another request may already have rotated the token while we were waiting.
	if c.accessToken != "" && c.accessToken != usedToken && (c.expiresAt.IsZero() || c.expiresAt.After(c.now())) && !c.reauthNeeded {
		return nil
	}
	return c.refreshLocked(ctx)
}

func (c *Client) refreshLocked(ctx context.Context) error {
	if c.refreshToken == "" {
		return ErrNotLoggedIn
	}
	data, err := c.exchangeTokenWith(ctx, map[string]string{"refresh_token": c.refreshToken}, c.codeBases, c.deviceID)
	if err != nil {
		var ae *APIError
		if errors.As(err, &ae) {
			c.reauthNeeded = true
			_ = c.persistLocked()
			return fmt.Errorf("%w: %v", ErrReauthNeeded, ae)
		}
		return err
	}
	c.applyTokenLocked(data)
	if err := c.persistLocked(); err != nil {
		return fmt.Errorf("保存夸克登录信息失败: %w", err)
	}
	return nil
}

type tokenData struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	Scope        string `json:"scope"`
}

func (c *Client) applyTokenLocked(td tokenData) {
	c.accessToken = td.AccessToken
	c.refreshToken = td.RefreshToken
	c.reauthNeeded = false
	ttl := time.Duration(td.ExpiresIn) * time.Second
	if ttl <= 0 {
		ttl = time.Hour // unknown lifetime: use it until the API says it expired
	}
	c.expiresAt = c.now().Add(ttl).UTC()
}

// exchangeToken performs the gateway token call. code and refresh_token are
// mutually exclusive; both use the same endpoint. A business rejection is an
// APIError, while network errors remain transient.
func (c *Client) exchangeToken(ctx context.Context, extra map[string]string) (tokenData, error) {
	c.mu.Lock()
	bases := append([]string(nil), c.codeBases...)
	deviceID := c.deviceID
	c.mu.Unlock()
	return c.exchangeTokenWith(ctx, extra, bases, deviceID)
}

// exchangeTokenWith is the lock-free implementation. Callers must pass
// snapshots; refreshLocked calls it while already holding c.mu.
func (c *Client) exchangeTokenWith(ctx context.Context, extra map[string]string, bases []string, deviceID string) (tokenData, error) {
	if len(bases) == 0 {
		return tokenData{}, fmt.Errorf("未配置夸克 token 网关")
	}
	ts := fmt.Sprintf("%d", c.now().UnixMilli())
	rid := md5.Sum([]byte(deviceID + ts))
	body := map[string]string{
		"req_id":        hex.EncodeToString(rid[:]),
		"app_ver":       AppVersion,
		"device_id":     deviceID,
		"device_brand":  "Xiaomi",
		"platform":      "tv",
		"device_name":   "M2004J7AC",
		"device_model":  "M2004J7AC",
		"build_device":  "M2004J7AC",
		"build_product": "M2004J7AC",
		"device_gpu":    "Adreno (TM) 550",
		"activity_rect": "{}",
		"channel":       "GENERAL",
	}
	for k, v := range extra {
		body[k] = v
	}
	payload, _ := json.Marshal(body)
	var lastErr error
	for _, base := range bases {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/token", bytes.NewReader(payload))
		if err != nil {
			lastErr = fmt.Errorf("构造夸克 token 请求失败")
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", UserAgent)
		resp, err := c.httpClient.Do(req)
		if err != nil {
			lastErr = networkError("请求夸克 token 网关失败", err)
			continue
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponse+1))
		resp.Body.Close()
		if readErr != nil {
			lastErr = networkError("读取夸克 token 网关响应失败", readErr)
			continue
		}
		if len(raw) > maxAPIResponse {
			lastErr = fmt.Errorf("夸克 token 网关响应过大")
			continue
		}
		var out struct {
			Code    int       `json:"code"`
			Message string    `json:"message"`
			Data    tokenData `json:"data"`
		}
		if json.Unmarshal(raw, &out) != nil {
			lastErr = fmt.Errorf("夸克 token 网关返回了无法解析的响应")
			continue
		}
		if out.Code != 200 {
			msg := strings.TrimSpace(out.Message)
			if msg == "" {
				msg = "夸克 token 网关拒绝请求"
			}
			return tokenData{}, &APIError{HTTPStatus: resp.StatusCode, Info: msg}
		}
		if out.Data.RefreshToken == "" || out.Data.AccessToken == "" {
			return tokenData{}, &APIError{HTTPStatus: resp.StatusCode, Info: "夸克 token 响应缺少令牌"}
		}
		return out.Data, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("无法连接夸克 token 网关")
	}
	return tokenData{}, lastErr
}
