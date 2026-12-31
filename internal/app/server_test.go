package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"cloudstrm/internal/quark"
	"cloudstrm/internal/store"
	"cloudstrm/internal/syncer"
)

// Integration harness: real store, real sync engine, real Quark client, and
// mock upstream endpoints. This exercises login, cookies, task CRUD, QR login,
// folder browsing, background runs, logs, cancellation and safe deletion.
type appRemote struct {
	mu       sync.Mutex
	tree     map[string][]quark.File
	data     map[string][]byte
	block    chan struct{}
	openErrs map[string]error
}

func (r *appRemote) ListAll(ctx context.Context, parent string) ([]quark.File, error) {
	r.mu.Lock()
	tree := append([]quark.File(nil), r.tree[parent]...)
	block := r.block
	r.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return tree, nil
}

func (r *appRemote) OpenDownload(ctx context.Context, fid string) (io.ReadCloser, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.openErrs[fid]; err != nil {
		return nil, err
	}
	raw, ok := r.data[fid]
	if !ok {
		return nil, fmt.Errorf("missing payload %s", fid)
	}
	return io.NopCloser(bytes.NewReader(raw)), nil
}

type testApp struct {
	t         *testing.T
	server    *httptest.Server
	client    *http.Client
	store     *store.Store
	quark     *quark.Client
	manager   *syncer.Manager
	remote    *appRemote
	dataDir   string
	outputDir string
}

func newTestApp(t *testing.T) *testApp {
	t.Helper()
	dataDir := t.TempDir()
	st, err := store.New(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	remote := &appRemote{
		tree: map[string][]quark.File{
			"0": {
				{FID: "dirMovie", Name: "电影", IsDir: 1},
				{FID: "vRoot", Name: "预告.mp4", Size: 100, IsDir: 0, UpdatedAt: 1},
			},
			"dirMovie": {
				{FID: "v1", Name: "第一集.mkv", Size: 200, IsDir: 0, UpdatedAt: 2},
				{FID: "s1", Name: "第一集.srt", Size: 8, IsDir: 0, UpdatedAt: 2},
			},
		},
		data:     map[string][]byte{"s1": []byte("subtitle"), "s2": []byte("bad-size")},
		openErrs: map[string]error{},
	}
	// Quark upstream mock used only by the QR/login and folder-browse endpoints.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/oauth/authorize":
			fmt.Fprint(w, `{"status":0,"qr_data":"aGVsbG8=","query_token":"qt-test"}`)
		case "/oauth/code":
			fmt.Fprint(w, `{"status":0,"code":"auth-code"}`)
		case "/token":
			fmt.Fprint(w, `{"code":200,"message":"ok","data":{"access_token":"access-app","refresh_token":"refresh-app","expires_in":3600,"scope":"netdisk"}}`)
		case "/user":
			fmt.Fprint(w, `{"status":0,"data":{"nickname":"集成测试账号"}}`)
		case "/file":
			switch r.URL.Query().Get("method") {
			case "list":
				fmt.Fprint(w, `{"status":0,"data":{"total_count":2,"files":[{"fid":"dirMovie","filename":"电影","isdir":1},{"fid":"v1","filename":"第一集.mkv","isdir":0,"size":200}]}}`)
				return
			case "download":
				fid := r.URL.Query().Get("fid")
				fmt.Fprintf(w, `{"status":0,"data":{"fid":%q,"download_url":"https://cdn.example.test/quark/%s?sign=test"}}`, fid, url.QueryEscape(fid))
				return
			case "streaming":
				fid := r.URL.Query().Get("fid")
				if fid == "v1" {
					// No usable transcoding URL: playback must fall back to download.
					fmt.Fprint(w, `{"status":0,"data":{"video_info":[{"resolution":"high","url":""}]}}`)
					return
				}
				fmt.Fprintf(w, `{"status":0,"data":{"video_info":[{"resolution":"low","url":""},{"resolution":"high","url":"https://video-play.example.test/%s?sign=stream"}]}}`, url.QueryEscape(fid))
				return
			}
			http.Error(w, `{"status":-1,"errno":2,"error_info":"unexpected"}`, http.StatusBadRequest)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	qc := quark.New(st)
	qc.SetEndpoints(upstream.URL, upstream.URL)
	mgr := syncer.NewManager(st, remote, dataDir, nil)
	sched := syncer.NewScheduler(mgr, st, nil)
	sched.Reload()
	srv, err := NewServer(Options{Version: "test-version", DataDir: dataDir, Store: st, Quark: qc, Manager: mgr, Scheduler: sched})
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewServer(srv.Handler())
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	t.Cleanup(func() {
		mgr.Stop()
		sched.Stop()
		hs.Close()
	})
	return &testApp{t: t, server: hs, client: client, store: st, quark: qc, manager: mgr, remote: remote, dataDir: dataDir, outputDir: filepath.Join(t.TempDir(), "out")}
}

func (a *testApp) do(method, path string, body any, client *http.Client) (int, []byte) {
	a.t.Helper()
	if client == nil {
		client = a.client
	}
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			a.t.Fatal(err)
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, a.server.URL+path, rd)
	if err != nil {
		a.t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		a.t.Fatal(err)
	}
	return resp.StatusCode, raw
}

func (a *testApp) mustJSON(method, path string, body any, wantStatus int, out any) {
	a.t.Helper()
	status, raw := a.do(method, path, body, nil)
	if status != wantStatus {
		a.t.Fatalf("%s %s status=%d want=%d body=%s", method, path, status, wantStatus, raw)
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			a.t.Fatalf("decode %s %s: %v body=%s", method, path, err, raw)
		}
	}
}

func (a *testApp) taskBody() map[string]any {
	return map[string]any{
		"name":               "家庭影院",
		"site_url":           "https://media.example.com/",
		"url_prefix":         "/d",
		"mount_path":         "/夸克TV",
		"root_fid":           "0",
		"output_dir":         a.outputDir,
		"schedule":           "0 4 * * *",
		"enabled":            true,
		"video_extensions":   []string{"mp4", "mkv"},
		"sidecar_extensions": []string{"srt", "nfo"},
		"min_file_size_mb":   0,
	}
}

func (a *testApp) waitRun(taskID, wantStatus string) map[string]any {
	a.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var out struct {
			Runs []map[string]any `json:"runs"`
		}
		a.mustJSON("GET", "/api/tasks/"+taskID+"/runs", nil, http.StatusOK, &out)
		if len(out.Runs) > 0 && out.Runs[0]["status"] == wantStatus {
			return out.Runs[0]
		}
		time.Sleep(15 * time.Millisecond)
	}
	a.t.Fatalf("timed out waiting for run status %s", wantStatus)
	return nil
}

func TestAuthSetupCRUDTaskAndSecurityHeaders(t *testing.T) {
	a := newTestApp(t)
	var status struct {
		SetupRequired bool   `json:"setup_required"`
		Authenticated bool   `json:"authenticated"`
		Version       string `json:"version"`
	}
	a.mustJSON("GET", "/api/status", nil, 200, &status)
	if !status.SetupRequired || status.Authenticated || status.Version != "test-version" {
		t.Fatalf("initial status: %+v", status)
	}
	if code, raw := a.do("GET", "/api/tasks", nil, nil); code != 401 || !strings.Contains(string(raw), "登录") {
		t.Fatalf("unauth tasks: %d %s", code, raw)
	}
	if code, _ := a.do("POST", "/api/tasks", a.taskBody(), nil); code != 401 {
		t.Fatalf("unauth create status=%d", code)
	}
	// Missing JSON content type must be rejected before touching state.
	req, _ := http.NewRequest("POST", a.server.URL+"/api/setup", strings.NewReader(`{"password":"12345678"}`))
	resp, err := a.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 415 {
		t.Fatalf("setup without content-type status=%d", resp.StatusCode)
	}
	if code, raw := a.do("POST", "/api/setup", map[string]string{"password": "short"}, nil); code != 400 || !strings.Contains(string(raw), "8") {
		t.Fatalf("short password: %d %s", code, raw)
	}
	a.mustJSON("POST", "/api/setup", map[string]string{"password": "correct horse battery"}, 200, nil)
	a.mustJSON("GET", "/api/status", nil, 200, &status)
	if status.SetupRequired || !status.Authenticated {
		t.Fatalf("status after setup: %+v", status)
	}
	if code, _ := a.do("POST", "/api/setup", map[string]string{"password": "another password"}, nil); code != 409 {
		t.Fatalf("second setup status=%d", code)
	}

	// A separate cookieless client validates login failures and success.
	otherJar, _ := cookiejar.New(nil)
	other := &http.Client{Jar: otherJar, Timeout: 5 * time.Second}
	if code, _ := a.do("POST", "/api/login", map[string]string{"password": "wrong password"}, other); code != 401 {
		t.Fatalf("wrong login status=%d", code)
	}
	if code, _ := a.do("GET", "/api/tasks", nil, other); code != 401 {
		t.Fatalf("failed login created a session: %d", code)
	}
	if code, _ := a.do("POST", "/api/login", map[string]string{"password": "correct horse battery"}, other); code != 200 {
		t.Fatalf("correct login status=%d", code)
	}
	if code, _ := a.do("GET", "/api/tasks", nil, other); code != 200 {
		t.Fatalf("login session not accepted: %d", code)
	}

	// Headers are applied to static and API responses.
	resp, err = a.client.Get(a.server.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(raw), "Cloud STRM") {
		t.Fatalf("static index: %d %s", resp.StatusCode, raw)
	}
	for _, h := range []string{"Content-Security-Policy", "X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy"} {
		if resp.Header.Get(h) == "" {
			t.Fatalf("missing header %s", h)
		}
	}
	var unknown map[string]any
	a.mustJSON("GET", "/api/does-not-exist", nil, 404, &unknown)

	// Create task; output directory is created only when the first run happens.
	var created struct {
		ID        string     `json:"id"`
		Name      string     `json:"name"`
		SiteURL   string     `json:"site_url"`
		MountPath string     `json:"mount_path"`
		Running   bool       `json:"running"`
		NextRun   *time.Time `json:"next_run"`
		LastRun   *any       `json:"last_run"`
	}
	a.mustJSON("POST", "/api/tasks", a.taskBody(), 201, &created)
	if created.ID == "" || created.Name != "家庭影院" || created.SiteURL != "https://media.example.com" || created.MountPath != "/夸克TV" || created.Running || created.NextRun == nil || created.LastRun != nil {
		t.Fatalf("created task: %+v", created)
	}
	if _, err := os.Stat(a.outputDir); !os.IsNotExist(err) {
		t.Fatal("output directory should not be created by saving configuration")
	}
	if code, raw := a.do("POST", "/api/tasks", a.taskBody(), nil); code != 400 || !strings.Contains(string(raw), "重叠") {
		t.Fatalf("overlapping output accepted: %d %s", code, raw)
	}
	// Validation errors are reported with actionable messages.
	bad := a.taskBody()
	bad["output_dir"] = filepath.Join(t.TempDir(), "bad")
	bad["site_url"] = "ftp://example.com"
	if code, raw := a.do("POST", "/api/tasks", bad, nil); code != 400 || !strings.Contains(string(raw), "http") {
		t.Fatalf("bad URL accepted: %d %s", code, raw)
	}

	// Running before an account is connected is blocked cleanly.
	if code, raw := a.do("POST", "/api/tasks/"+created.ID+"/run", nil, nil); code != 409 || !strings.Contains(string(raw), "夸克TV") {
		t.Fatalf("run before login: %d %s", code, raw)
	}

	// Full QR login through HTTP APIs.
	var qr struct {
		SessionID string `json:"session_id"`
		ImageSrc  string `json:"image_src"`
	}
	a.mustJSON("POST", "/api/quark/qr", nil, 200, &qr)
	if qr.SessionID == "" || !strings.HasPrefix(qr.ImageSrc, "data:image/jpeg;base64,") {
		t.Fatalf("qr response: %+v", qr)
	}
	var poll struct {
		Status string `json:"status"`
	}
	a.mustJSON("GET", "/api/quark/qr/"+qr.SessionID, nil, 200, &poll)
	if poll.Status != "authorized" {
		t.Fatalf("poll status=%q", poll.Status)
	}
	var qstatus struct {
		Connected bool `json:"connected"`
	}
	a.mustJSON("GET", "/api/quark/status", nil, 200, &qstatus)
	if !qstatus.Connected {
		t.Fatal("quark not connected after QR poll")
	}
	// Folder browsing returns directories only.
	var files struct {
		Folders []struct {
			FID  string `json:"fid"`
			Name string `json:"name"`
		} `json:"folders"`
	}
	a.mustJSON("GET", "/api/quark/files?parent_fid=0", nil, 200, &files)
	if len(files.Folders) != 1 || files.Folders[0].FID != "dirMovie" || files.Folders[0].Name != "电影" {
		t.Fatalf("folders: %+v", files.Folders)
	}

	// Start a real run and inspect files + history + dashboard.
	var run map[string]any
	a.mustJSON("POST", "/api/tasks/"+created.ID+"/run", nil, 202, &run)
	if run["status"] != "running" {
		t.Fatalf("trigger status=%v", run["status"])
	}
	a.waitRun(created.ID, "success")
	runID, _ := run["id"].(string)
	var full struct {
		ID     string           `json:"id"`
		Status string           `json:"status"`
		Counts syncer.Counts    `json:"counts"`
		Logs   []syncer.LogLine `json:"logs"`
	}
	a.mustJSON("GET", "/api/tasks/"+created.ID+"/runs/"+runID, nil, 200, &full)
	if full.Status != "success" || full.Counts.StrmWritten != 2 || full.Counts.SidecarsDownloaded != 1 || len(full.Logs) == 0 {
		t.Fatalf("full run: %+v", full)
	}
	if raw, err := os.ReadFile(filepath.Join(a.outputDir, "预告.strm")); err != nil || !strings.Contains(string(raw), "https://media.example.com/d/") {
		t.Fatalf("generated strm: %q err=%v", raw, err)
	}
	if raw, err := os.ReadFile(filepath.Join(a.outputDir, "电影", "第一集.srt")); err != nil || string(raw) != "subtitle" {
		t.Fatalf("generated sidecar: %q err=%v", raw, err)
	}
	// Built-in playback resolves generated .strm URLs via each task's manifest
	// and returns a fresh upstream 302 without requiring an admin session.
	playbackClient := &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	getRedirect := func(path string) (int, string, string) {
		t.Helper()
		req, err := http.NewRequest("GET", a.server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := playbackClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header.Get("Location"), string(body)
	}
	mount := url.PathEscape("夸克TV")
	rootPlayback := "/d/" + mount + "/" + url.PathEscape("预告.mp4")
	if code, location, body := getRedirect(rootPlayback); code != http.StatusFound || location != "https://video-play.example.test/vRoot?sign=stream" || strings.Contains(body, "登录") {
		t.Fatalf("root playback: code=%d location=%q body=%q", code, location, body)
	}
	nestedPlayback := "/d/" + mount + "/" + url.PathEscape("电影") + "/" + url.PathEscape("第一集.mkv")
	// v1 has no transcoding stream in the mock upstream; it exercises download fallback.
	if code, location, _ := getRedirect(nestedPlayback); code != http.StatusFound || location != "https://cdn.example.test/quark/v1?sign=test" {
		t.Fatalf("nested playback: code=%d location=%q", code, location)
	}
	if code, _, body := getRedirect("/d/" + mount + "/" + url.PathEscape("不存在.mp4")); code != http.StatusNotFound || !strings.Contains(body, "播放映射") {
		t.Fatalf("unknown playback entry: code=%d body=%q", code, body)
	}
	if code, _, body := getRedirect("/not-a-playback-path"); code != http.StatusNotFound || body != "404 page not found\n" {
		t.Fatalf("unrelated path should use static handler: code=%d body=%q", code, body)
	}
	if code, location, _ := getRedirect("/d/" + mount + "/%2e%2e/" + url.PathEscape("secret.mp4")); code == http.StatusFound || location != "" {
		t.Fatalf("encoded parent path must not reach playback: code=%d location=%q", code, location)
	}
	var overview struct {
		Stats struct {
			Tasks        int `json:"tasks"`
			EnabledTasks int `json:"enabled_tasks"`
			RunningTasks int `json:"running_tasks"`
		} `json:"stats"`
		RecentRuns []map[string]any `json:"recent_runs"`
		Quark      struct {
			Connected bool `json:"connected"`
		} `json:"quark"`
	}
	a.mustJSON("GET", "/api/overview", nil, 200, &overview)
	if overview.Stats.Tasks != 1 || overview.Stats.EnabledTasks != 1 || overview.Stats.RunningTasks != 0 || len(overview.RecentRuns) != 1 || !overview.Quark.Connected {
		t.Fatalf("overview: %+v", overview)
	}
	if _, exists := overview.RecentRuns[0]["logs"]; exists {
		t.Fatal("recent run summary leaked logs")
	}

	// Update the task; files remain until another run.
	upd := a.taskBody()
	upd["name"] = "新名称"
	upd["site_url"] = "https://new.example.com/base/"
	upd["schedule"] = "15 3 * * *"
	var updated struct {
		Name    string     `json:"name"`
		SiteURL string     `json:"site_url"`
		LastRun *any       `json:"last_run"`
		NextRun *time.Time `json:"next_run"`
	}
	a.mustJSON("PUT", "/api/tasks/"+created.ID, upd, 200, &updated)
	if updated.Name != "新名称" || updated.SiteURL != "https://new.example.com/base" || updated.LastRun == nil || updated.NextRun == nil {
		t.Fatalf("updated view: %+v", updated)
	}
	if raw, _ := os.ReadFile(filepath.Join(a.outputDir, "预告.strm")); !strings.Contains(string(raw), "https://media.example.com") {
		t.Fatal("PUT unexpectedly regenerated files")
	}

	// Busy task rejects edits/deletes and can be canceled. Once canceled it can
	// be edited again. The run was blocked inside the upstream list call.
	a.remote.mu.Lock()
	a.remote.block = make(chan struct{})
	block := a.remote.block
	a.remote.mu.Unlock()
	a.mustJSON("POST", "/api/tasks/"+created.ID+"/run", nil, 202, &run)
	if code, raw := a.do("PUT", "/api/tasks/"+created.ID, upd, nil); code != 409 || !strings.Contains(string(raw), "运行") {
		t.Fatalf("edit while running: %d %s", code, raw)
	}
	if code, raw := a.do("DELETE", "/api/tasks/"+created.ID, nil, nil); code != 409 {
		t.Fatalf("delete while running: %d %s", code, raw)
	}
	if code, raw := a.do("POST", "/api/tasks/"+created.ID+"/run", nil, nil); code != 409 {
		t.Fatalf("double run: %d %s", code, raw)
	}
	a.mustJSON("POST", "/api/tasks/"+created.ID+"/cancel", nil, 202, nil)
	waitStatus := func() map[string]any {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			var out struct {
				Runs []map[string]any `json:"runs"`
			}
			a.mustJSON("GET", "/api/tasks/"+created.ID+"/runs", nil, 200, &out)
			if len(out.Runs) > 0 && out.Runs[0]["status"] == "canceled" {
				return out.Runs[0]
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("canceled run not observed")
		return nil
	}
	_ = waitStatus()
	close(block)

	// Final run uses new URL, then delete keeps generated files and history goes.
	var second map[string]any
	a.mustJSON("POST", "/api/tasks/"+created.ID+"/run", nil, 202, &second)
	a.waitRun(created.ID, "success")
	if raw, _ := os.ReadFile(filepath.Join(a.outputDir, "预告.strm")); !strings.Contains(string(raw), "https://new.example.com/base/d/") {
		t.Fatalf("updated site URL not used: %s", raw)
	}
	// The route also works when a reverse proxy preserves the site URL base
	// path, and the prefix-only form keeps old generated files working until
	// the next successful sync.
	if code, location, _ := getRedirect("/base" + rootPlayback); code != http.StatusFound || location != "https://video-play.example.test/vRoot?sign=stream" {
		t.Fatalf("base-path playback: code=%d location=%q", code, location)
	}
	if code, location, _ := getRedirect(rootPlayback); code != http.StatusFound || location != "https://video-play.example.test/vRoot?sign=stream" {
		t.Fatalf("prefix-only playback after site change: code=%d location=%q", code, location)
	}
	a.mustJSON("DELETE", "/api/tasks/"+created.ID, nil, 204, nil)
	if _, err := os.Stat(filepath.Join(a.outputDir, "预告.strm")); err != nil {
		t.Fatal("deleting a task removed generated files")
	}
	if code, _, body := getRedirect(rootPlayback); code != http.StatusNotFound || body != "404 page not found\n" {
		t.Fatalf("deleted task playback should fall through to static 404: code=%d body=%q", code, body)
	}
	a.mustJSON("GET", "/api/tasks/"+created.ID, nil, 404, nil)
	var list struct {
		Tasks []any `json:"tasks"`
	}
	a.mustJSON("GET", "/api/tasks", nil, 200, &list)
	if len(list.Tasks) != 0 {
		t.Fatalf("tasks after delete: %+v", list.Tasks)
	}

	// Logout invalidates the cookie server-side.
	a.mustJSON("POST", "/api/logout", nil, 204, nil)
	if code, _ := a.do("GET", "/api/overview", nil, nil); code != 401 {
		t.Fatalf("overview after logout status=%d", code)
	}
}
