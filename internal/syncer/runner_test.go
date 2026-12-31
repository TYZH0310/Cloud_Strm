package syncer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"cloudstrm/internal/quark"
	"cloudstrm/internal/store"
)

type fakeRemote struct {
	mu           sync.Mutex
	tree         map[string][]quark.File
	data         map[string][]byte
	listErrs     map[string]error
	openErrs     map[string]error
	openAttempts int
	block        chan struct{}
}

func newFakeRemote() *fakeRemote {
	return &fakeRemote{tree: map[string][]quark.File{}, data: map[string][]byte{}, listErrs: map[string]error{}, openErrs: map[string]error{}}
}

func (f *fakeRemote) SetTree(tree map[string][]quark.File) {
	f.mu.Lock()
	f.tree = tree
	f.mu.Unlock()
}

func (f *fakeRemote) SetData(data map[string][]byte) {
	f.mu.Lock()
	f.data = data
	f.mu.Unlock()
}

func (f *fakeRemote) SetListErr(parent string, err error) {
	f.mu.Lock()
	if err == nil {
		delete(f.listErrs, parent)
	} else {
		f.listErrs[parent] = err
	}
	f.mu.Unlock()
}

func (f *fakeRemote) SetOpenErr(fid string, err error) {
	f.mu.Lock()
	if err == nil {
		delete(f.openErrs, fid)
	} else {
		f.openErrs[fid] = err
	}
	f.mu.Unlock()
}

// SetBlock makes ListAll wait until ch is closed (or the context is cancelled).
// Useful for deterministic busy/cancel tests of the Manager.
func (f *fakeRemote) SetBlock(ch chan struct{}) {
	f.mu.Lock()
	f.block = ch
	f.mu.Unlock()
}

func (f *fakeRemote) Attempts() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.openAttempts
}

func (f *fakeRemote) ListAll(ctx context.Context, parentFID string) ([]quark.File, error) {
	f.mu.Lock()
	if err := f.listErrs[parentFID]; err != nil {
		f.mu.Unlock()
		return nil, err
	}
	tree := append([]quark.File(nil), f.tree[parentFID]...)
	block := f.block
	f.mu.Unlock()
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

func (f *fakeRemote) OpenDownload(ctx context.Context, fid string) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openAttempts++
	if err := f.openErrs[fid]; err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw, ok := f.data[fid]
	if !ok {
		return nil, fmt.Errorf("no fake payload for %s", fid)
	}
	return io.NopCloser(bytes.NewReader(append([]byte(nil), raw...))), nil
}

func vid(fid, name string, size int64, ts int64) quark.File {
	return quark.File{FID: fid, Name: name, Size: size, IsDir: 0, UpdatedAt: ts}
}
func dir(fid, name string) quark.File { return quark.File{FID: fid, Name: name, IsDir: 1} }

func testTask(id, output string) store.Task {
	return store.Task{
		ID:                id,
		Name:              "测试任务",
		SiteURL:           "https://media.example.com",
		URLPrefix:         "/d",
		MountPath:         "/夸克TV",
		RootFID:           "0",
		OutputDir:         output,
		Schedule:          "0 4 * * *",
		Enabled:           true,
		VideoExtensions:   []string{"mp4", "mkv"},
		SidecarExtensions: []string{"srt", "nfo", "jpg"},
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func qpath(parts ...string) string {
	all := append([]string{"d", "夸克TV"}, parts...)
	out := make([]string, len(all))
	for i, p := range all {
		out[i] = url.PathEscape(p)
	}
	return "https://media.example.com/" + strings.Join(out, "/")
}

func noFatal(t *testing.T, r SyncReport) {
	t.Helper()
	if r.Fatal != nil {
		t.Fatalf("unexpected fatal: %v\nlogs: %+v", r.Fatal, r.Logs)
	}
}

func TestStreamURLAndPathHelpers(t *testing.T) {
	got, err := StreamURL("https://media.example.com/", "/d", "/夸克TV", "电影/My Movie #1? 100%.mkv")
	if err != nil {
		t.Fatal(err)
	}
	want := "https://media.example.com/d/" + url.PathEscape("夸克TV") + "/" + url.PathEscape("电影") + "/My%20Movie%20%231%3F%20100%25.mkv"
	if got != want {
		t.Fatalf("URL = %q, want %q", got, want)
	}
	got, err = StreamURL("https://media.example.com/base", "", "/媒体/夸克", "a/b c.mp4")
	if err != nil || got != "https://media.example.com/base/"+url.PathEscape("媒体")+"/"+url.PathEscape("夸克")+"/a/b%20c.mp4" {
		t.Fatalf("empty prefix URL = %q, err=%v", got, err)
	}
	if out, err := StrmPathForVideo("dir/Show.MP4"); err != nil || out != "dir/Show.strm" {
		t.Fatalf("strm path = %q, err=%v", out, err)
	}
	for _, bad := range []string{"../x.mp4", "/abs.mp4", `..\x.mp4`, "", "a/../b.mp4", "a//b.mp4", "a/\x00b.mp4"} {
		if err := ValidateRelativeRemotePath(bad); err == nil {
			t.Fatalf("ValidateRelativeRemotePath(%q) accepted unsafe path", bad)
		}
		if _, err := StrmPathForVideo(bad); err == nil {
			t.Fatalf("StrmPathForVideo(%q) accepted unsafe path", bad)
		}
	}
	for _, bad := range []string{"", ".", "..", "a/b.mp4", `a\b.mp4`, "bad\x00name"} {
		if err := ValidSourceName(bad); err == nil {
			t.Fatalf("ValidSourceName(%q) should fail", bad)
		}
	}
	if base, ext := SplitExtension(".mp4"); base != ".mp4" || ext != "" {
		t.Fatalf("dotfile split = %q %q", base, ext)
	}
	if _, err := StrmPathForVideo("dir/.mp4"); err == nil {
		t.Fatal("dotfile video should not yield .strm")
	}
}

func TestGenerateIncrementalAndCleanup(t *testing.T) {
	f := newFakeRemote()
	f.SetData(map[string][]byte{"s1": []byte("subtitle-v1"), "n1": []byte("<movie/>"), "s2": []byte("root subtitle")})
	f.SetTree(map[string][]quark.File{
		"0":      {dir("dMovie", "电影"), vid("vRoot", "根目录预告.MP4", 100, 1), vid("vNote", "notes.txt", 5, 1)},
		"dMovie": {vid("v1", "示例 影片.mkv", 200, 2), vid("s1", "示例 影片.srt", 11, 2), vid("n1", "示例 影片.nfo", 8, 2)},
	})
	out := filepath.Join(t.TempDir(), "out")
	dataDir := t.TempDir()
	task := testTask("t000001", out)
	ctx := context.Background()
	r := RunTask(ctx, f, task, dataDir, nil)
	noFatal(t, r)
	if r.Counts.Errors != 0 || r.Counts.Warnings != 0 {
		t.Fatalf("unexpected errors/warnings: %+v\n%+v", r.Counts, r.Logs)
	}
	if r.Counts.StrmWritten != 2 || r.Counts.SidecarsDownloaded != 2 || r.Counts.SidecarsUnchanged != 0 {
		t.Fatalf("first run counts: %+v", r.Counts)
	}
	if r.Counts.DirectoriesScanned != 2 || r.Counts.FilesScanned != 5 || r.Counts.VideosMatched != 2 {
		t.Fatalf("scan counts: %+v", r.Counts)
	}
	if got, want := readFile(t, filepath.Join(out, "电影", "示例 影片.strm")), qpath("电影", "示例 影片.mkv")+"\n"; got != want {
		t.Fatalf("nested strm = %q, want %q", got, want)
	}
	if got, want := readFile(t, filepath.Join(out, "根目录预告.strm")), qpath("根目录预告.MP4")+"\n"; got != want {
		t.Fatalf("root strm = %q, want %q", got, want)
	}
	if got := readFile(t, filepath.Join(out, "电影", "示例 影片.srt")); got != "subtitle-v1" {
		t.Fatalf("downloaded sidecar = %q", got)
	}
	if _, err := os.Stat(filepath.Join(out, "notes.txt")); !os.IsNotExist(err) {
		t.Fatal("unmatched extension was copied")
	}
	m, err := loadManifest(manifestPath(dataDir, task.ID), task.ID)
	if err != nil || len(m.Entries) != 4 {
		t.Fatalf("manifest entries=%d err=%v", len(m.Entries), err)
	}

	// Second run: no network downloads, no writes.
	beforeAttempts := f.Attempts()
	firstInfo, _ := os.Stat(filepath.Join(out, "电影", "示例 影片.strm"))
	r = RunTask(ctx, f, task, dataDir, nil)
	noFatal(t, r)
	if r.Counts.StrmWritten != 0 || r.Counts.StrmUnchanged != 2 || r.Counts.SidecarsDownloaded != 0 || r.Counts.SidecarsUnchanged != 2 || r.Counts.Errors != 0 {
		t.Fatalf("second run counts: %+v", r.Counts)
	}
	if f.Attempts() != beforeAttempts {
		t.Fatal("unchanged sidecars were downloaded again")
	}
	secondInfo, _ := os.Stat(filepath.Join(out, "电影", "示例 影片.strm"))
	if !secondInfo.ModTime().Equal(firstInfo.ModTime()) {
		t.Fatal("unchanged strm was rewritten")
	}

	// Changing the site URL rewrites only URLs, not sidecars.
	task.SiteURL = "https://cdn.example.org/base/"
	r = RunTask(ctx, f, task, dataDir, nil)
	noFatal(t, r)
	if r.Counts.StrmWritten != 2 || r.Counts.SidecarsDownloaded != 0 || r.Counts.SidecarsUnchanged != 2 {
		t.Fatalf("site-change counts: %+v", r.Counts)
	}
	if got := readFile(t, filepath.Join(out, "电影", "示例 影片.strm")); !strings.HasPrefix(got, "https://cdn.example.org/base/d/") {
		t.Fatalf("new site URL not written: %q", got)
	}

	// Changed remote sidecar (size+updated_at) is downloaded atomically.
	newSub := strings.Repeat("v2", 20)
	data := map[string][]byte{"s1": []byte(newSub), "n1": []byte("<movie/>"), "s2": []byte("root subtitle"), "new": []byte("x")}
	f.SetData(data)
	f.SetTree(map[string][]quark.File{
		"0":      {dir("dMovie", "电影"), vid("vRoot", "根目录预告.MP4", 100, 1), vid("vNew", "新增.mp4", 10, 3), vid("vNote", "notes.txt", 5, 1)},
		"dMovie": {vid("v1", "示例 影片.mkv", 200, 2), vid("s1", "示例 影片.srt", int64(len(newSub)), 99), vid("n1", "示例 影片.nfo", 8, 2)},
	})
	r = RunTask(ctx, f, task, dataDir, nil)
	noFatal(t, r)
	if r.Counts.StrmWritten != 1 || r.Counts.StrmUnchanged != 2 || r.Counts.SidecarsDownloaded != 1 || r.Counts.SidecarsUnchanged != 1 {
		t.Fatalf("incremental counts: %+v", r.Counts)
	}
	if got := readFile(t, filepath.Join(out, "电影", "示例 影片.srt")); got != newSub {
		t.Fatal("changed sidecar was not replaced")
	}
	if got := readFile(t, filepath.Join(out, "新增.strm")); !strings.HasSuffix(got, "/%E6%96%B0%E5%A2%9E.mp4\n") {
		t.Fatalf("new strm = %q", got)
	}

	// Deleting a remote video cleans its managed STRM; user files survive.
	userFile := filepath.Join(out, "我的说明.txt")
	if err := os.WriteFile(userFile, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.SetTree(map[string][]quark.File{
		"0":      {dir("dMovie", "电影"), vid("vNew", "新增.mp4", 10, 3), vid("vNote", "notes.txt", 5, 1)},
		"dMovie": {vid("v1", "示例 影片.mkv", 200, 2), vid("s1", "示例 影片.srt", int64(len(newSub)), 99), vid("n1", "示例 影片.nfo", 8, 2)},
	})
	r = RunTask(ctx, f, task, dataDir, nil)
	noFatal(t, r)
	if r.Counts.StrmRemoved != 1 || r.Counts.Errors != 0 {
		t.Fatalf("removal counts: %+v", r.Counts)
	}
	if _, err := os.Stat(filepath.Join(out, "根目录预告.strm")); !os.IsNotExist(err) {
		t.Fatal("stale managed strm still exists")
	}
	if got := readFile(t, userFile); got != "mine" {
		t.Fatal("user file changed")
	}

	// Removing all remote sources clears this task's managed files but leaves
	// the user file and directories that are not empty.
	f.SetTree(map[string][]quark.File{"0": {vid("vNote", "notes.txt", 5, 1)}, "dMovie": {}})
	r = RunTask(ctx, f, task, dataDir, nil)
	noFatal(t, r)
	if r.Counts.StrmRemoved != 2 || r.Counts.SidecarsRemoved != 2 || r.Counts.Errors != 0 {
		t.Fatalf("full cleanup counts: %+v", r.Counts)
	}
	for _, p := range []string{"电影/示例 影片.strm", "电影/示例 影片.srt", "电影/示例 影片.nfo", "新增.strm"} {
		if _, err := os.Stat(filepath.Join(out, filepath.FromSlash(p))); !os.IsNotExist(err) {
			t.Fatalf("stale file %s still exists", p)
		}
	}
	if _, err := os.Stat(filepath.Join(out, "电影")); !os.IsNotExist(err) {
		t.Fatal("emptied managed subdirectory should be removed")
	}
	if got := readFile(t, userFile); got != "mine" {
		t.Fatal("user file was touched by cleanup")
	}
	m, _ = loadManifest(manifestPath(dataDir, task.ID), task.ID)
	if len(m.Entries) != 0 {
		t.Fatalf("manifest should be empty, got %d", len(m.Entries))
	}
}

func TestExistingUnmanagedFileIsNeverOverwrittenOrDeleted(t *testing.T) {
	f := newFakeRemote()
	f.SetData(map[string][]byte{"s1": []byte("subtitle")})
	f.SetTree(map[string][]quark.File{"0": {vid("v1", "电影.mkv", 100, 1), vid("s1", "电影.srt", 8, 1)}})
	out := filepath.Join(t.TempDir(), "out")
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	userStrm := filepath.Join(out, "电影.strm")
	userKeep := filepath.Join(out, "keep.txt")
	if err := os.WriteFile(userStrm, []byte("my personal strm"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(userKeep, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	task := testTask("t000001", out)
	dataDir := t.TempDir()
	r := RunTask(context.Background(), f, task, dataDir, nil)
	noFatal(t, r)
	if r.Counts.StrmWritten != 0 || r.Counts.Warnings != 1 || r.Counts.Errors != 0 || r.Counts.SidecarsDownloaded != 1 {
		t.Fatalf("unexpected counts: %+v", r.Counts)
	}
	if got := readFile(t, userStrm); got != "my personal strm" {
		t.Fatal("unmanaged file was overwritten")
	}
	m, _ := loadManifest(manifestPath(dataDir, task.ID), task.ID)
	if len(m.Entries) != 1 || m.Entries[manifestKey(KindSidecar, "电影.srt")].Kind != KindSidecar {
		t.Fatalf("unmanaged path must not enter manifest: %+v", m.Entries)
	}
	// Source deletion must not remove the pre-existing user file.
	f.SetTree(map[string][]quark.File{"0": {}})
	r = RunTask(context.Background(), f, task, dataDir, nil)
	noFatal(t, r)
	if r.Counts.SidecarsRemoved != 1 || r.Counts.StrmRemoved != 0 {
		t.Fatalf("cleanup counts: %+v", r.Counts)
	}
	if got := readFile(t, userStrm); got != "my personal strm" {
		t.Fatal("prune deleted an unmanaged file")
	}
	if got := readFile(t, userKeep); got != "keep" {
		t.Fatal("unrelated file was removed")
	}
	if _, err := os.Stat(filepath.Join(out, "电影.srt")); !os.IsNotExist(err) {
		t.Fatal("managed sidecar should be removed")
	}
}

func TestAdoptIdenticalStrmThenClean(t *testing.T) {
	f := newFakeRemote()
	f.SetTree(map[string][]quark.File{"0": {vid("v1", "Adopt.mp4", 100, 1)}})
	out := filepath.Join(t.TempDir(), "out")
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	want := qpath("Adopt.mp4") + "\n"
	if err := os.WriteFile(filepath.Join(out, "Adopt.strm"), []byte(want), 0o644); err != nil {
		t.Fatal(err)
	}
	task := testTask("t000001", out)
	dataDir := t.TempDir()
	r := RunTask(context.Background(), f, task, dataDir, nil)
	noFatal(t, r)
	if r.Counts.StrmUnchanged != 1 || r.Counts.StrmWritten != 0 {
		t.Fatalf("adopt counts: %+v", r.Counts)
	}
	m, _ := loadManifest(manifestPath(dataDir, task.ID), task.ID)
	if m.Entries[manifestKey(KindStrm, "Adopt.strm")].SourceFID != "v1" {
		t.Fatal("matching existing strm was not adopted")
	}
	f.SetTree(map[string][]quark.File{"0": {}})
	r = RunTask(context.Background(), f, task, dataDir, nil)
	if r.Counts.StrmRemoved != 1 {
		t.Fatalf("adopted strm should be owned and cleaned: %+v", r.Counts)
	}
}

func TestPartialDirectoryFailureSuppressesAllCleanup(t *testing.T) {
	f := newFakeRemote()
	f.SetData(map[string][]byte{"sA": []byte("subA"), "vB": []byte("")})
	f.SetTree(map[string][]quark.File{
		"0":  {dir("dA", "A"), dir("dB", "B")},
		"dA": {vid("vA", "a.mp4", 10, 1), vid("sA", "a.srt", 4, 1)},
		"dB": {vid("vB", "b.mp4", 10, 1)},
	})
	out := filepath.Join(t.TempDir(), "out")
	task := testTask("t000001", out)
	dataDir := t.TempDir()
	r := RunTask(context.Background(), f, task, dataDir, nil)
	noFatal(t, r)
	if r.Counts.Errors != 0 || r.Counts.StrmWritten != 2 || r.Counts.SidecarsDownloaded != 1 {
		t.Fatalf("seed counts: %+v", r.Counts)
	}
	// A is changed (old a.* deleted, c.mp4 added); B cannot be listed.
	f.SetTree(map[string][]quark.File{
		"0":  {dir("dA", "A"), dir("dB", "B")},
		"dA": {vid("vC", "c.mp4", 10, 2)},
		"dB": {vid("vB", "b.mp4", 10, 1)},
	})
	f.SetListErr("dB", errors.New("upstream timeout"))
	r = RunTask(context.Background(), f, task, dataDir, nil)
	if r.Fatal != nil {
		t.Fatalf("subdirectory failure must not fail whole run: %v", r.Fatal)
	}
	if r.Counts.Errors == 0 || r.Counts.StrmWritten != 1 || r.Counts.StrmRemoved != 0 || r.Counts.SidecarsRemoved != 0 {
		t.Fatalf("partial counts: %+v", r.Counts)
	}
	for _, p := range []string{"A/a.strm", "A/a.srt", "B/b.strm", "A/c.strm"} {
		if _, err := os.Stat(filepath.Join(out, filepath.FromSlash(p))); err != nil {
			t.Fatalf("partial run should keep/write %s: %v", p, err)
		}
	}
	m, _ := loadManifest(manifestPath(dataDir, task.ID), task.ID)
	if len(m.Entries) != 4 {
		t.Fatalf("partial run must keep old manifest entries, got %d", len(m.Entries))
	}
	// Once listing recovers, the missing A sources are cleaned safely.
	f.SetListErr("dB", nil)
	r = RunTask(context.Background(), f, task, dataDir, nil)
	noFatal(t, r)
	if r.Counts.Errors != 0 || r.Counts.StrmRemoved != 1 || r.Counts.SidecarsRemoved != 1 {
		t.Fatalf("recovered counts: %+v\n%+v", r.Counts, r.Logs)
	}
	for _, p := range []string{"A/a.strm", "A/a.srt"} {
		if _, err := os.Stat(filepath.Join(out, filepath.FromSlash(p))); !os.IsNotExist(err) {
			t.Fatalf("stale %s should be cleaned after recovery", p)
		}
	}
	if readFile(t, filepath.Join(out, "B", "b.strm")) == "" || readFile(t, filepath.Join(out, "A", "c.strm")) == "" {
		t.Fatal("live files missing after recovery")
	}
}

func TestDownloadFailureKeepsOldFileAndSkipsCleanup(t *testing.T) {
	f := newFakeRemote()
	f.SetData(map[string][]byte{"s1": []byte("old-sub")})
	f.SetTree(map[string][]quark.File{"0": {vid("v1", "episode.mp4", 10, 1), vid("s1", "episode.srt", 7, 1)}})
	out := filepath.Join(t.TempDir(), "out")
	task := testTask("t000001", out)
	dataDir := t.TempDir()
	r := RunTask(context.Background(), f, task, dataDir, nil)
	noFatal(t, r)
	if r.Counts.Errors != 0 || r.Counts.StrmWritten != 1 || r.Counts.SidecarsDownloaded != 1 {
		t.Fatalf("seed counts: %+v", r.Counts)
	}
	// Video disappears; subtitle changed but its download fails.
	f.SetTree(map[string][]quark.File{"0": {vid("s1", "episode.srt", 10, 2)}})
	f.SetData(map[string][]byte{"s1": []byte("new-sub-v2")})
	f.SetOpenErr("s1", errors.New("temporary network reset"))
	r = RunTask(context.Background(), f, task, dataDir, nil)
	noFatal(t, r)
	if r.Counts.Errors != 1 || r.Counts.StrmRemoved != 0 || r.Counts.SidecarsRemoved != 0 {
		t.Fatalf("failure counts: %+v", r.Counts)
	}
	if got := readFile(t, filepath.Join(out, "episode.srt")); got != "old-sub" {
		t.Fatal("failed download replaced old sidecar")
	}
	if _, err := os.Stat(filepath.Join(out, "episode.strm")); err != nil {
		t.Fatal("cleanup must be suppressed after a download error")
	}
	entries, _ := filepath.Glob(filepath.Join(out, ".cloudstrm-dl-*.tmp"))
	if len(entries) != 0 {
		t.Fatalf("temp files leaked: %v", entries)
	}
	// Next clean run downloads the update and removes stale video strm.
	f.SetOpenErr("s1", nil)
	r = RunTask(context.Background(), f, task, dataDir, nil)
	noFatal(t, r)
	if r.Counts.Errors != 0 || r.Counts.SidecarsDownloaded != 1 || r.Counts.StrmRemoved != 1 {
		t.Fatalf("recovery counts: %+v\n%+v", r.Counts, r.Logs)
	}
	if got := readFile(t, filepath.Join(out, "episode.srt")); got != "new-sub-v2" {
		t.Fatalf("new sidecar = %q", got)
	}
	if _, err := os.Stat(filepath.Join(out, "episode.strm")); !os.IsNotExist(err) {
		t.Fatal("stale strm not removed after recovery")
	}
}

func TestMaliciousNamesAndSymlinkDoNotEscape(t *testing.T) {
	f := newFakeRemote()
	f.SetTree(map[string][]quark.File{"0": {vid("bad", "../escape.mp4", 10, 1), vid("bad2", `..\escape2.mp4`, 10, 1), vid("ok", "safe.mp4", 10, 1)}})
	parent := t.TempDir()
	out := filepath.Join(parent, "out")
	task := testTask("t000001", out)
	r := RunTask(context.Background(), f, task, t.TempDir(), nil)
	noFatal(t, r)
	if r.Counts.Warnings != 2 || r.Counts.StrmWritten != 1 || r.Counts.Errors != 0 {
		t.Fatalf("invalid names counts: %+v", r.Counts)
	}
	if _, err := os.Stat(filepath.Join(parent, "escape.strm")); !os.IsNotExist(err) {
		t.Fatal("path traversal escaped the output directory")
	}
	if readFile(t, filepath.Join(out, "safe.strm")) == "" {
		t.Fatal("valid file missing")
	}

	// Symlinked intermediate directories are refused rather than followed.
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(out, "linked")); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("cannot create symlink in this Windows environment: %v", err)
		}
		t.Fatal(err)
	}
	f2 := newFakeRemote()
	f2.SetTree(map[string][]quark.File{"0": {dir("dLink", "linked")}, "dLink": {vid("vSecret", "secret.mp4", 10, 1)}})
	out2 := filepath.Join(t.TempDir(), "out")
	// Recreate the symlink inside out2 because the previous task used out.
	if err := os.MkdirAll(out2, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(out2, "linked")); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	task2 := testTask("t000002", out2)
	r = RunTask(context.Background(), f2, task2, t.TempDir(), nil)
	noFatal(t, r)
	if r.Counts.Errors != 1 || r.Counts.StrmWritten != 0 {
		t.Fatalf("symlink counts: %+v", r.Counts)
	}
	if _, err := os.Stat(filepath.Join(outside, "secret.strm")); !os.IsNotExist(err) {
		t.Fatal("write followed a symlink outside the output directory")
	}
}

func TestSameStemDifferentExtensionsConflict(t *testing.T) {
	f := newFakeRemote()
	f.SetTree(map[string][]quark.File{"0": {vid("v1", "Show.mkv", 10, 1), vid("v2", "Show.mp4", 10, 2)}})
	out := filepath.Join(t.TempDir(), "out")
	task := testTask("t000001", out)
	dataDir := t.TempDir()
	r := RunTask(context.Background(), f, task, dataDir, nil)
	noFatal(t, r)
	if r.Counts.Errors != 1 || r.Counts.StrmWritten != 1 {
		t.Fatalf("collision counts: %+v\n%+v", r.Counts, r.Logs)
	}
	// It must never auto-delete the losing file on a later run either.
	r = RunTask(context.Background(), f, task, dataDir, nil)
	if r.Counts.Errors != 1 || r.Counts.StrmRemoved != 0 {
		t.Fatalf("second collision run: %+v", r.Counts)
	}
	if got := readFile(t, filepath.Join(out, "Show.strm")); got == "" {
		t.Fatal("conflicting target missing")
	}
}

func TestRootFailureDoesNotTouchFilesOrManifest(t *testing.T) {
	f := newFakeRemote()
	f.SetTree(map[string][]quark.File{"0": {vid("v1", "episode.mp4", 10, 1)}})
	out := filepath.Join(t.TempDir(), "out")
	task := testTask("t000001", out)
	dataDir := t.TempDir()
	r := RunTask(context.Background(), f, task, dataDir, nil)
	noFatal(t, r)
	if r.Counts.StrmWritten != 1 {
		t.Fatal("seed failed")
	}
	f.SetListErr("0", errors.New("network down"))
	r = RunTask(context.Background(), f, task, dataDir, nil)
	if r.Fatal == nil || r.Counts.Errors == 0 || r.Counts.StrmRemoved != 0 {
		t.Fatalf("root failure: %+v", r)
	}
	if readFile(t, filepath.Join(out, "episode.strm")) == "" {
		t.Fatal("root failure removed existing file")
	}
	m, _ := loadManifest(manifestPath(dataDir, task.ID), task.ID)
	if len(m.Entries) != 1 {
		t.Fatalf("root failure changed manifest: %+v", m.Entries)
	}
}
