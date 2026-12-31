package store

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestAdminPasswordLifecycleAndPersistence(t *testing.T) {
	dir := t.TempDir()
	st, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.VerifyPassword("anything"); !errors.Is(err, ErrNotInitialized) {
		t.Fatalf("verify before setup err=%v", err)
	}
	if err := st.SetupAdmin("short"); err == nil {
		t.Fatal("short password accepted")
	}
	if err := st.SetupAdmin("correct horse battery"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetupAdmin("another password"); !errors.Is(err, ErrAdminExists) {
		t.Fatalf("second setup err=%v", err)
	}
	ok, err := st.VerifyPassword("correct horse battery")
	if err != nil || !ok {
		t.Fatalf("verify = %v, %v", ok, err)
	}
	ok, err = st.VerifyPassword("wrong password")
	if err != nil || ok {
		t.Fatalf("verify wrong = %v, %v", ok, err)
	}
	reopened, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	ok, err = reopened.VerifyPassword("correct horse battery")
	if err != nil || !ok {
		t.Fatal("password did not persist")
	}
	if reopened.Snapshot().Admin.PasswordHash == "correct horse battery" {
		t.Fatal("plaintext password stored")
	}
	if reopened.Snapshot().DeviceID == "" {
		t.Fatal("device id not generated")
	}
	if id := reopened.EnsureDeviceID(); id != reopened.Snapshot().DeviceID {
		t.Fatal("device id changed")
	}
}

func validTask(output, dataDir string) Task {
	return Task{
		Name:              "  测试任务  ",
		SiteURL:           "https://media.example.com/root//", // trailing slash is normalised
		URLPrefix:         "/d/",
		MountPath:         "/夸克TV/电影/",
		RootFID:           "",
		OutputDir:         output,
		Schedule:          " 0 4 * * * ",
		Enabled:           true,
		VideoExtensions:   []string{"MP4", ".mkv", "mp4"},
		SidecarExtensions: []string{"SRT", "NFO", ".srt"},
	}
}

func TestValidateAndNormalize(t *testing.T) {
	parent := t.TempDir()
	out := filepath.Join(parent, "out")
	dataDir := t.TempDir()
	tk := validTask(out, dataDir)
	if err := ValidateAndNormalize(&tk, nil, "", dataDir); err != nil {
		t.Fatal(err)
	}
	if tk.Name != "测试任务" || tk.SiteURL != "https://media.example.com/root" || tk.URLPrefix != "/d" || tk.MountPath != "/夸克TV/电影" || tk.RootFID != "0" || tk.Schedule != "0 4 * * *" {
		t.Fatalf("normalised = %+v", tk)
	}
	if strings.Join(tk.VideoExtensions, ",") != "mp4,mkv" || strings.Join(tk.SidecarExtensions, ",") != "srt,nfo" {
		t.Fatalf("extensions = %v / %v", tk.VideoExtensions, tk.SidecarExtensions)
	}
	existing := tk
	existing.ID = "t000001"
	existing.Name = "已有任务"

	// Overlap in both directions is rejected.
	cases := []struct {
		name string
		out  string
		want string
	}{
		{"same", out, "重叠"},
		{"nested", filepath.Join(out, "child"), "重叠"},
		{"parent", parent, "重叠"},
		{"data-dir", filepath.Join(dataDir, "out"), "重叠"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			other := validTask(tc.out, dataDir)
			err := ValidateAndNormalize(&other, []Task{existing}, "", dataDir)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("out=%s err=%v, want %s", tc.out, err, tc.want)
			}
		})
	}
	// Editing the same task must not conflict with itself.
	same := validTask(out, dataDir)
	if err := ValidateAndNormalize(&same, []Task{existing}, "t000001", dataDir); err != nil {
		t.Fatalf("self edit rejected: %v", err)
	}
	// A sibling directory does not overlap.
	sib := validTask(filepath.Join(parent, "other"), dataDir)
	if err := ValidateAndNormalize(&sib, []Task{existing}, "", dataDir); err != nil {
		t.Fatalf("sibling rejected: %v", err)
	}

	// Empty prefix is allowed via "/".
	noPrefix := validTask(out, dataDir)
	noPrefix.URLPrefix = "/"
	if err := ValidateAndNormalize(&noPrefix, nil, "", dataDir); err != nil || noPrefix.URLPrefix != "" {
		t.Fatalf("no-prefix: %q err=%v", noPrefix.URLPrefix, err)
	}
}

func TestTaskValidationRejectsBadInput(t *testing.T) {
	parent := t.TempDir()
	dataDir := t.TempDir()
	goodOut := filepath.Join(parent, "out")
	cases := []struct {
		name   string
		mutate func(*Task)
		want   string
	}{
		{"empty-name", func(t *Task) { t.Name = "   " }, "名称"},
		{"bad-url", func(t *Task) { t.SiteURL = "ftp://example.com" }, "http"},
		{"url-query", func(t *Task) { t.SiteURL = "https://example.com/?a=1" }, "查询"},
		{"url-space", func(t *Task) { t.SiteURL = "https://example.com/a b" }, "空白"},
		{"prefix-leading-slash", func(t *Task) { t.URLPrefix = "d" }, "开头"},
		{"prefix-dotdot", func(t *Task) { t.URLPrefix = "/d/../x" }, ".."},
		{"mount-root", func(t *Task) { t.MountPath = "/" }, "不能为空"},
		{"mount-traversal", func(t *Task) { t.MountPath = "/夸克/../秘密" }, ".."},
		{"mount-no-slash", func(t *Task) { t.MountPath = "夸克" }, "开头"},
		{"schedule-too-fast", func(t *Task) { t.Schedule = "@every 10s" }, "短于 1 分钟"},
		{"schedule-invalid", func(t *Task) { t.Schedule = "not a cron" }, "执行计划"},
		{"root-fid", func(t *Task) { t.RootFID = "a/b" }, "FID"},
		{"no-video", func(t *Task) { t.VideoExtensions = []string{} }, "视频扩展名"},
		{"bad-ext", func(t *Task) { t.VideoExtensions = []string{"m p 4"} }, "扩展名"},
		{"path-ext", func(t *Task) { t.SidecarExtensions = []string{"../x"} }, "扩展名"},
		{"reserved-strm", func(t *Task) { t.SidecarExtensions = []string{"strm"} }, "strm"},
		{"overlap-ext", func(t *Task) { t.SidecarExtensions = []string{"mp4"} }, "同时出现"},
		{"negative-size", func(t *Task) { t.MinFileSizeMB = -1 }, "最小文件"},
		{"relative-out", func(t *Task) { t.OutputDir = "relative/out" }, "绝对路径"},
		{"root-out", func(t *Task) { t.OutputDir = filepath.VolumeName(goodOut) + string(filepath.Separator) }, "磁盘根目录"},
		{"empty-out", func(t *Task) { t.OutputDir = " " }, "不能为空"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tk := validTask(goodOut, dataDir)
			tc.mutate(&tk)
			err := ValidateAndNormalize(&tk, nil, "", dataDir)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err=%v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestTaskCRUDAndStateIsolation(t *testing.T) {
	dir := t.TempDir()
	st, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "out")
	tk := validTask(out, dir)
	if err := ValidateAndNormalize(&tk, nil, "", dir); err != nil {
		t.Fatal(err)
	}
	created, err := st.CreateTask(tk)
	if err != nil {
		t.Fatal(err)
	}
	if created.ID != "t000001" {
		t.Fatalf("id = %q", created.ID)
	}
	snap := st.Snapshot()
	snap.Tasks[0].Name = "mutated"
	snap.Tasks[0].VideoExtensions[0] = "mutated"
	again := st.Snapshot()
	if again.Tasks[0].Name == "mutated" || again.Tasks[0].VideoExtensions[0] == "mutated" {
		t.Fatal("snapshot leaked internal slices")
	}
	update := tk
	update.Name = "更新后的名字"
	updated, err := st.UpdateTask(created.ID, update)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Name != "更新后的名字" || !updated.CreatedAt.Equal(created.CreatedAt) || updated.ID != created.ID {
		t.Fatalf("updated = %+v", updated)
	}
	reopened, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := reopened.GetTask(created.ID); !ok || got.Name != "更新后的名字" {
		t.Fatalf("update did not persist: %+v %v", got, ok)
	}
	if _, err := reopened.DeleteTask(created.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := reopened.GetTask(created.ID); ok {
		t.Fatal("task still present")
	}
	if _, err := reopened.DeleteTask("missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete missing err=%v", err)
	}
	next, err := reopened.CreateTask(tk)
	if err != nil || next.ID == created.ID {
		t.Fatalf("id was reused: %+v err=%v", next, err)
	}
}
