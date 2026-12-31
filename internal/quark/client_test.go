package quark

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"cloudstrm/internal/store"
)

type mockQuark struct {
	mu             sync.Mutex
	srv            *httptest.Server
	codeCalls      int
	refreshCalls   int
	rejectAccess1  bool
	rejectRefresh  bool
	downloadCalls  int
	lastDeviceID   string
	signatureIssue string
}

func (m *mockQuark) verifySigned(r *http.Request) (access string, ok bool) {
	q := r.URL.Query()
	tm := r.Header.Get("x-pan-tm")
	sig := r.Header.Get("x-pan-token")
	if tm == "" || sig == "" || r.Header.Get("x-pan-client-id") != ClientID {
		m.signatureIssue = "missing signed headers"
		return "", false
	}
	h := sha256.Sum256([]byte("GET&" + r.URL.Path + "&" + tm + "&" + SignKey))
	if hex.EncodeToString(h[:]) != sig {
		m.signatureIssue = "bad x-pan-token"
		return "", false
	}
	deviceID := q.Get("device_id")
	rid := md5.Sum([]byte(deviceID + tm))
	if hex.EncodeToString(rid[:]) != q.Get("req_id") {
		m.signatureIssue = "bad req_id"
		return "", false
	}
	for _, k := range []string{"app_ver", "device_brand", "platform", "device_name", "device_model", "build_device", "build_product", "device_gpu", "activity_rect", "channel"} {
		if q.Get(k) == "" {
			m.signatureIssue = "missing common query " + k
			return "", false
		}
	}
	m.mu.Lock()
	m.lastDeviceID = deviceID
	m.mu.Unlock()
	return q.Get("access_token"), true
}

func (m *mockQuark) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/oauth/authorize":
		if _, ok := m.verifySigned(r); !ok {
			http.Error(w, `{"status":-1,"errno":1,"error_info":"signature"}`, http.StatusBadRequest)
			return
		}
		q := r.URL.Query()
		if q.Get("auth_type") != "code" || q.Get("scope") != "netdisk" || q.Get("client_id") != ClientID || q.Get("qrcode") != "1" {
			http.Error(w, `{"status":-1,"errno":2,"error_info":"authorize params"}`, http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, `{"status":0,"qr_data":"aGVsbG8=","query_token":"qt-test"}`)
	case "/oauth/code":
		if _, ok := m.verifySigned(r); !ok {
			http.Error(w, `{"status":-1,"errno":1,"error_info":"signature"}`, http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.codeCalls++
		call := m.codeCalls
		m.mu.Unlock()
		if r.URL.Query().Get("query_token") != "qt-test" || r.URL.Query().Get("client_id") != ClientID {
			http.Error(w, `{"status":-1,"errno":9,"error_info":"bad query token"}`, http.StatusBadRequest)
			return
		}
		if call == 1 {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"status":-1,"errno":11003,"error_info":"用户未确认授权"}`)
			return
		}
		fmt.Fprint(w, `{"status":0,"code":"auth-code"}`)
	case "/token":
		if r.Method != http.MethodPost {
			http.Error(w, `{"code":405,"message":"POST only"}`, http.StatusMethodNotAllowed)
			return
		}
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, `{"code":400,"message":"bad json"}`, http.StatusBadRequest)
			return
		}
		for _, k := range []string{"req_id", "app_ver", "device_id", "device_brand", "platform", "device_name", "device_model", "build_device", "build_product", "device_gpu", "activity_rect", "channel"} {
			if body[k] == "" {
				http.Error(w, `{"code":400,"message":"missing `+k+`"}`, http.StatusBadRequest)
				return
			}
		}
		if code := body["code"]; code != "" {
			if code != "auth-code" {
				fmt.Fprint(w, `{"code":400,"message":"authorization code invalid"}`)
				return
			}
			fmt.Fprint(w, `{"code":200,"message":"ok","data":{"access_token":"access1","refresh_token":"refresh1","expires_in":3600,"scope":"netdisk"}}`)
			return
		}
		rt := body["refresh_token"]
		m.mu.Lock()
		m.refreshCalls++
		reject := m.rejectRefresh
		m.mu.Unlock()
		if reject {
			fmt.Fprint(w, `{"code":400,"message":"refresh token expired"}`)
			return
		}
		switch rt {
		case "refresh1":
			fmt.Fprint(w, `{"code":200,"message":"ok","data":{"access_token":"access2","refresh_token":"refresh2","expires_in":7200,"scope":"netdisk"}}`)
		case "refresh2":
			fmt.Fprint(w, `{"code":200,"message":"ok","data":{"access_token":"access3","refresh_token":"refresh3","expires_in":7200,"scope":"netdisk"}}`)
		default:
			fmt.Fprint(w, `{"code":400,"message":"unexpected refresh token"}`)
		}
	case "/user":
		acc, ok := m.verifySigned(r)
		if !ok || acc == "" || acc == "access1" && m.isRejectingAccess1() {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"status":-1,"errno":10001,"error_info":"access_token invalid"}`)
			return
		}
		if acc != "access1" && acc != "access2" && acc != "access3" {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"status":-1,"errno":10001,"error_info":"access_token invalid"}`)
			return
		}
		fmt.Fprint(w, `{"status":0,"data":{"nickname":"夸克测试用户"}}`)
	case "/file":
		acc, ok := m.verifySigned(r)
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"status":-1,"errno":1,"error_info":"signature"}`)
			return
		}
		valid := acc == "access2" || acc == "access3" || (acc == "access1" && !m.isRejectingAccess1())
		if !valid {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"status":-1,"errno":10001,"error_info":"access_token invalid"}`)
			return
		}
		q := r.URL.Query()
		if q.Get("method") == "streaming" {
			if q.Get("group_by") != "source" || q.Get("resolution") != "low,normal,high,super,2k,4k" || q.Get("support") != "dolby_vision" {
				w.WriteHeader(http.StatusBadRequest)
				fmt.Fprint(w, `{"status":-1,"errno":2,"error_info":"streaming params"}`)
				return
			}
			if q.Get("fid") == "empty" {
				fmt.Fprint(w, `{"status":0,"data":{"video_info":[{"resolution":"high","url":""}]}}`)
				return
			}
			fmt.Fprintf(w, `{"status":0,"data":{"video_info":[{"resolution":"low","url":"ftp://invalid.example/video"},{"resolution":"high","url":""},{"resolution":"original","url":%q}]}}`, m.srv.URL+"/video-play?fid="+url.QueryEscape(q.Get("fid")))
			return
		}
		if q.Get("method") == "download" {
			fmt.Fprintf(w, `{"status":0,"data":{"fid":%q,"file_name":"f","size":5,"download_url":%q}}`, q.Get("fid"), m.srv.URL+"/cdn/file?fid="+url.QueryEscape(q.Get("fid")))
			return
		}
		if q.Get("method") != "list" {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"status":-1,"errno":2,"error_info":"unknown method"}`)
			return
		}
		parent, page := q.Get("parent_fid"), q.Get("page_index")
		if q.Get("page_size") != "100" {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"status":-1,"errno":2,"error_info":"page size"}`)
			return
		}
		switch parent {
		case "0":
			if page == "0" {
				fmt.Fprint(w, `{"status":0,"data":{"total_count":3,"files":[{"fid":"f1","parent_fid":"0","filename":"a.mp4","size":10,"isdir":0,"updated_at":1},{"fid":"dirA","parent_fid":"0","filename":"目录A","size":0,"isdir":1,"updated_at":2}]}}`)
			} else if page == "1" {
				fmt.Fprint(w, `{"status":0,"data":{"total_count":3,"files":[{"fid":"f2","parent_fid":"0","filename":"b.mkv","size":20,"isdir":0,"updated_at":3}]}}`)
			} else {
				fmt.Fprint(w, `{"status":0,"data":{"total_count":3,"files":[]}}`)
			}
		case "dirA":
			fmt.Fprint(w, `{"status":0,"data":{"total_count":1,"files":[{"fid":"f3","parent_fid":"dirA","filename":"c.srt","size":5,"isdir":0,"updated_at":4}]}}`)
		default:
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"status":-1,"errno":3,"error_info":"no such folder"}`)
		}
	case "/cdn/file":
		m.mu.Lock()
		m.downloadCalls++
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/octet-stream")
		fmt.Fprint(w, "hello")
	default:
		http.NotFound(w, r)
	}
}

func (m *mockQuark) isRejectingAccess1() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rejectAccess1
}

func newMockQuark(t *testing.T) (*mockQuark, *Client, *store.Store) {
	t.Helper()
	m := &mockQuark{}
	m.srv = httptest.NewServer(m)
	t.Cleanup(m.srv.Close)
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := New(st)
	c.SetEndpoints(m.srv.URL, m.srv.URL)
	return m, c, st
}

func TestSignedGETAndPagination(t *testing.T) {
	m, c, _ := newMockQuark(t)
	c.mu.Lock()
	c.accessToken = "access1"
	c.refreshToken = "refresh1"
	c.expiresAt = time.Now().Add(time.Hour)
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	files, err := c.ListAll(ctx, "0")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 3 || files[0].FID != "f1" || files[2].FID != "f2" {
		t.Fatalf("unexpected pagination: %+v", files)
	}
	for _, f := range files {
		if f.Name == "目录A" && !f.Directory() {
			t.Fatal("directory flag not parsed")
		}
	}
	child, err := c.ListAll(ctx, "dirA")
	if err != nil || len(child) != 1 || child[0].Size != 5 {
		t.Fatalf("child list: %+v err=%v", child, err)
	}
	if m.signatureIssue != "" {
		t.Fatalf("signature check failed: %s", m.signatureIssue)
	}
	if m.lastDeviceID == "" {
		t.Fatal("device id was not sent")
	}
}

func TestQRAuthorizeConfirmAndLabel(t *testing.T) {
	m, c, st := newMockQuark(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	qr, err := c.StartQR(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if qr.SessionID == "" || !strings.HasPrefix(qr.ImageSrc, "data:image/jpeg;base64,aGVsbG8=") {
		t.Fatalf("unexpected QR: %+v", qr)
	}
	pending, err := c.PollQR(ctx, qr.SessionID)
	if err != nil || pending.Status != "pending" {
		t.Fatalf("first poll should be pending: %+v err=%v", pending, err)
	}
	done, err := c.PollQR(ctx, qr.SessionID)
	if err != nil || done.Status != "authorized" {
		t.Fatalf("second poll should authorize: %+v err=%v", done, err)
	}
	if st.GetAccount() == nil || st.GetAccount().AccessToken != "access1" || st.GetAccount().RefreshToken != "refresh1" {
		t.Fatalf("tokens not persisted: %+v", st.GetAccount())
	}
	if c.Status().Connected != true {
		t.Fatal("client should report connected")
	}
	c.UpdateLabel(ctx)
	if label := st.GetAccount().Label; label != "夸克测试用户" {
		t.Fatalf("label = %q", label)
	}
	if m.refreshCalls != 0 {
		t.Fatalf("unexpected refresh calls: %d", m.refreshCalls)
	}
	// A repeated poll after success is still authorized and does not start over.
	again, err := c.PollQR(ctx, qr.SessionID)
	if err != nil || again.Status != "authorized" {
		t.Fatalf("repeat poll: %+v err=%v", again, err)
	}
	if _, err := c.PollQR(ctx, "missing"); !errorsIs(err, ErrQRSession) {
		t.Fatalf("missing session err = %v", err)
	}
}

func errorsIs(err, target error) bool {
	if err == nil || target == nil {
		return err == target
	}
	return strings.Contains(err.Error(), target.Error())
}

func TestTokenInvalidRefreshesOnceAndPersists(t *testing.T) {
	m, c, st := newMockQuark(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := c.StartQR(ctx); err != nil {
		t.Fatal(err)
	}
	// StartQR gives pending; look up the only session and confirm it.
	c.qrMu.Lock()
	var sid string
	for k := range c.sessions {
		sid = k
	}
	c.qrMu.Unlock()
	if _, err := c.PollQR(ctx, sid); err != nil {
		t.Fatal(err)
	}
	if r, err := c.PollQR(ctx, sid); err != nil || r.Status != "authorized" {
		t.Fatalf("authorize: %+v %v", r, err)
	}
	m.mu.Lock()
	m.rejectAccess1 = true
	m.mu.Unlock()
	files, err := c.ListAll(ctx, "0")
	if err != nil {
		t.Fatalf("refresh-on-invalid should recover: %v", err)
	}
	if len(files) != 3 {
		t.Fatalf("got %d files", len(files))
	}
	acc := st.GetAccount()
	if acc.AccessToken != "access2" || acc.RefreshToken != "refresh2" {
		t.Fatalf("rotated tokens not persisted: %+v", acc)
	}
	if m.refreshCalls != 1 {
		t.Fatalf("refresh calls = %d, want 1", m.refreshCalls)
	}
	// Persist refresh2 and verify a forced refresh persists refresh3.
	if err := c.RefreshNow(ctx); err != nil {
		t.Fatal(err)
	}
	acc = st.GetAccount()
	if acc.AccessToken != "access3" || acc.RefreshToken != "refresh3" {
		t.Fatalf("forced refresh not persisted: %+v", acc)
	}
	// A business rejection marks the account for re-authentication.
	m.mu.Lock()
	m.rejectRefresh = true
	m.mu.Unlock()
	if err := c.RefreshNow(ctx); err == nil {
		t.Fatal("expected refresh error")
	} else if !strings.Contains(err.Error(), ErrReauthNeeded.Error()) {
		t.Fatalf("refresh error = %v", err)
	}
	if !c.Status().ReauthNeeded || !st.GetAccount().ReauthNeeded {
		t.Fatal("reauth state not persisted")
	}
	if _, err := c.ListAll(ctx, "0"); err == nil || !strings.Contains(err.Error(), ErrReauthNeeded.Error()) {
		t.Fatalf("list after reauth should not call API: %v", err)
	}
	if err := c.ClearAccount(); err != nil {
		t.Fatal(err)
	}
	if c.Status().Connected || st.GetAccount() != nil {
		t.Fatal("account not cleared")
	}
	if _, err := c.ListAll(ctx, "0"); err == nil || !strings.Contains(err.Error(), ErrNotLoggedIn.Error()) {
		t.Fatalf("list after disconnect err = %v", err)
	}
}

func TestDownloadURLAndStream(t *testing.T) {
	m, c, _ := newMockQuark(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := c.StartQR(ctx); err != nil {
		t.Fatal(err)
	}
	c.qrMu.Lock()
	var sid string
	for k := range c.sessions {
		sid = k
	}
	c.qrMu.Unlock()
	_, _ = c.PollQR(ctx, sid) // pending
	if _, err := c.PollQR(ctx, sid); err != nil {
		t.Fatal(err)
	}
	link, err := c.DownloadURL(ctx, "f1")
	if err != nil || !strings.HasPrefix(link, m.srv.URL+"/cdn/file?fid=f1") {
		t.Fatalf("link=%q err=%v", link, err)
	}
	body, err := c.OpenDownload(ctx, "f1")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(body)
	body.Close()
	if err != nil || string(raw) != "hello" {
		t.Fatalf("download body=%q err=%v", raw, err)
	}
	m.mu.Lock()
	calls := m.downloadCalls
	m.mu.Unlock()
	if calls != 1 {
		t.Fatalf("download calls = %d", calls)
	}
}

func TestPlayURLUsesStreamingAndSkipsInvalidEntries(t *testing.T) {
	m, c, _ := newMockQuark(t)
	c.mu.Lock()
	c.accessToken = "access1"
	c.refreshToken = "refresh1"
	c.expiresAt = time.Now().Add(time.Hour)
	c.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	link, err := c.PlayURL(ctx, "f1")
	want := m.srv.URL + "/video-play?fid=f1"
	if err != nil || link != want {
		t.Fatalf("play link=%q want=%q err=%v", link, want, err)
	}
	if _, err := c.PlayURL(ctx, "empty"); err == nil || !strings.Contains(err.Error(), "未返回可播放") {
		t.Fatalf("empty streaming response err=%v", err)
	}
	if _, err := c.PlayURL(ctx, " "); err == nil {
		t.Fatal("empty fid should be rejected")
	}
}

func TestNetworkErrorsDoNotLeakQueryToken(t *testing.T) {
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := New(st)
	c.SetHTTPClient(&http.Client{Timeout: 40 * time.Millisecond})
	c.SetEndpoints("http://127.0.0.1:1", "http://127.0.0.1:1")
	_, err = c.StartQR(context.Background())
	if err == nil {
		t.Fatal("expected network error")
	}
	if strings.Contains(err.Error(), "access_token") || strings.Contains(err.Error(), "query_token") {
		t.Fatalf("error leaked query: %v", err)
	}
}
