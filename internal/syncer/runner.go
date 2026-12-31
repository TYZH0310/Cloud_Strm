package syncer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"cloudstrm/internal/quark"
	"cloudstrm/internal/store"
)

type Remote interface {
	ListAll(ctx context.Context, parentFID string) ([]quark.File, error)
	OpenDownload(ctx context.Context, fid string) (io.ReadCloser, error)
}

const (
	MaxLogLines = 1000
)

// Counts is both persisted with a run and returned by the API.
type Counts struct {
	DirectoriesScanned int   `json:"directories_scanned"`
	FilesScanned       int   `json:"files_scanned"`
	VideosMatched      int   `json:"videos_matched"`
	VideosFiltered     int   `json:"videos_filtered"`
	SidecarsMatched    int   `json:"sidecars_matched"`
	StrmWritten        int   `json:"strm_written"`
	StrmUnchanged      int   `json:"strm_unchanged"`
	StrmRemoved        int   `json:"strm_removed"`
	SidecarsDownloaded int   `json:"sidecars_downloaded"`
	SidecarsUnchanged  int   `json:"sidecars_unchanged"`
	SidecarsRemoved    int   `json:"sidecars_removed"`
	BytesDownloaded    int64 `json:"bytes_downloaded"`
	Warnings           int   `json:"warnings"`
	Errors             int   `json:"errors"`
}

type LogLine struct {
	Time    time.Time `json:"time"`
	Level   string    `json:"level"` // info | warn | error
	Message string    `json:"message"`
}

// Run is one execution record. Logs are omitted from list responses by the API.
type Run struct {
	ID            string     `json:"id"`
	TaskID        string     `json:"task_id"`
	TaskName      string     `json:"task_name"`
	Trigger       string     `json:"trigger"` // manual | schedule
	Status        string     `json:"status"`  // running | success | partial | failed | canceled
	StartedAt     time.Time  `json:"started_at"`
	FinishedAt    *time.Time `json:"finished_at,omitempty"`
	Error         string     `json:"error,omitempty"`
	Counts        Counts     `json:"counts"`
	Logs          []LogLine  `json:"logs,omitempty"`
	LogsTruncated bool       `json:"logs_truncated"`
}

func (r Run) Summary() Run {
	r.Logs = nil
	return r
}

// SyncReport is the low-level output of a run; Manager maps it to run status.
type SyncReport struct {
	Counts        Counts
	Logs          []LogLine
	LogsTruncated bool
	Fatal         error
}

type engine struct {
	ctx         context.Context
	task        store.Task
	remote      Remote
	root        string
	manifestLoc string
	manifest    Manifest
	videoExts   map[string]bool
	sidecarExts map[string]bool
	minBytes    int64
	seen        map[string]bool
	visitedDirs map[string]bool
	claimed     map[string]string
	counts      Counts
	logs        []LogLine
	logsCut     bool
	incomplete  bool
	fatalErr    error
	now         func() time.Time
}

// RunTask performs one complete incremental scan. It is exported so tests and
// callers can drive the engine directly; the Manager wraps it with persistence
// of run history and concurrency control.
func RunTask(ctx context.Context, remote Remote, task store.Task, dataDir string, now func() time.Time) SyncReport {
	if now == nil {
		now = time.Now
	}
	e := &engine{
		ctx:         ctx,
		task:        task,
		remote:      remote,
		manifestLoc: manifestPath(dataDir, task.ID),
		videoExts:   make(map[string]bool),
		sidecarExts: make(map[string]bool),
		seen:        make(map[string]bool),
		visitedDirs: make(map[string]bool),
		claimed:     make(map[string]string),
		now:         now,
	}
	for _, x := range task.VideoExtensions {
		e.videoExts[x] = true
	}
	for _, x := range task.SidecarExtensions {
		e.sidecarExts[x] = true
	}
	e.minBytes = task.MinFileSizeMB << 20

	if err := os.MkdirAll(filepath.Dir(e.manifestLoc), 0o700); err != nil {
		return e.fail(fmt.Errorf("创建任务数据目录失败: %w", err))
	}
	m, err := loadManifest(e.manifestLoc, task.ID)
	if err != nil {
		return e.fail(err)
	}
	e.manifest = m

	root, err := prepareRoot(task.OutputDir)
	if err != nil {
		return e.fail(err)
	}
	e.root = root

	walkErr := e.walkDir(task.RootFID, "", true)
	if walkErr != nil {
		if ctx.Err() != nil {
			// Cancellation is not an operational failure. Keep any changes already
			// applied and persist the manifest below so written files stay owned.
			e.info("运行已取消，保留已完成的进度")
		} else if e.fatalErr == nil {
			e.fatalErr = walkErr
		}
	}

	if e.fatalErr == nil && ctx.Err() == nil && !e.incomplete && e.counts.Errors == 0 {
		e.prune()
	}
	if ctx.Err() == nil && e.incomplete {
		e.info("扫描不完整，本次跳过清理以保护已有文件")
	} else if ctx.Err() == nil && e.counts.Errors > 0 {
		e.info("本次运行出现错误，跳过清理以保护已有文件")
	}

	if err := saveManifest(e.manifestLoc, e.manifest); err != nil {
		e.errorf("保存任务清单失败: %v", err)
	}
	if e.fatalErr != nil {
		e.errorf("%v", e.fatalErr)
	}
	e.info("运行统计：视频命中 %d（过滤 %d），STRM 写入 %d / 未变 %d / 清理 %d；旁挂下载 %d / 未变 %d / 清理 %d；错误 %d，警告 %d",
		e.counts.VideosMatched, e.counts.VideosFiltered,
		e.counts.StrmWritten, e.counts.StrmUnchanged, e.counts.StrmRemoved,
		e.counts.SidecarsDownloaded, e.counts.SidecarsUnchanged, e.counts.SidecarsRemoved,
		e.counts.Errors, e.counts.Warnings)
	return e.report(nil)
}

func (e *engine) fail(err error) SyncReport {
	e.errorf("%v", err)
	e.fatalErr = err
	return e.report(nil)
}

func (e *engine) report(fatal error) SyncReport {
	if fatal != nil && e.fatalErr == nil {
		e.fatalErr = fatal
	}
	return SyncReport{Counts: e.counts, Logs: e.logs, LogsTruncated: e.logsCut, Fatal: e.fatalErr}
}

func (e *engine) log(level, msg string) {
	if len(e.logs) >= MaxLogLines {
		e.logsCut = true
		return
	}
	e.logs = append(e.logs, LogLine{Time: e.now().UTC(), Level: level, Message: msg})
}
func (e *engine) info(format string, args ...any) { e.log("info", fmt.Sprintf(format, args...)) }
func (e *engine) warnf(format string, args ...any) {
	e.counts.Warnings++
	e.log("warn", fmt.Sprintf(format, args...))
}
func (e *engine) errorf(format string, args ...any) {
	e.counts.Errors++
	e.log("error", fmt.Sprintf(format, args...))
}

func joinRel(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

func (e *engine) walkDir(parentFID, relDir string, root bool) error {
	if err := e.ctx.Err(); err != nil {
		return err
	}
	if parentFID == "" {
		parentFID = "0"
	}
	if e.visitedDirs[parentFID] {
		e.incomplete = true
		e.errorf("目录引用出现循环或重复（fid=%s），本次跳过清理", parentFID)
		return nil
	}
	e.visitedDirs[parentFID] = true
	items, err := e.remote.ListAll(e.ctx, parentFID)
	if err != nil {
		if e.ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			if e.ctx.Err() != nil {
				return e.ctx.Err()
			}
		}
		display := "/"
		if relDir != "" {
			display = "/" + relDir
		}
		if root {
			e.fatalErr = fmt.Errorf("列出根目录失败: %w", err)
			return e.fatalErr
		}
		e.incomplete = true
		e.errorf("无法列出夸克目录 %s: %v；本次不清理旧文件", display, err)
		return nil
	}
	e.counts.DirectoriesScanned++
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Name == items[j].Name {
			return items[i].FID < items[j].FID
		}
		return items[i].Name < items[j].Name
	})
	for i := range items {
		if err := e.ctx.Err(); err != nil {
			return err
		}
		it := items[i]
		if err := ValidSourceName(it.Name); err != nil {
			e.warnf("跳过名称不受支持的条目 %q（%s）", it.Name, err)
			continue
		}
		rel := joinRel(relDir, it.Name)
		if it.Directory() {
			if it.FID == "" {
				e.incomplete = true
				e.errorf("夸克目录 %q 缺少 fid，本次不清理旧文件", "/"+rel)
				continue
			}
			if err := e.walkDir(it.FID, rel, false); err != nil {
				return err
			}
			continue
		}
		e.counts.FilesScanned++
		ext := FilenameExt(it.Name)
		if ext == "" {
			continue
		}
		switch {
		case e.videoExts[ext]:
			e.counts.VideosMatched++
			if e.minBytes > 0 && it.Size < e.minBytes {
				e.counts.VideosFiltered++
				continue
			}
			if err := e.processVideo(it, rel); err != nil {
				return err
			}
		case e.sidecarExts[ext]:
			e.counts.SidecarsMatched++
			if err := e.processSidecar(it, rel); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *engine) claimTarget(targetRel, key string) bool {
	norm := targetRel
	if runtime.GOOS == "windows" {
		norm = strings.ToLower(norm)
	}
	if prev, ok := e.claimed[norm]; ok && prev != key {
		e.errorf("多个来源会生成同一个本地文件 %q，已跳过其中一个；请调整扩展名过滤以避免同名冲突", targetRel)
		return false
	}
	e.claimed[norm] = key
	return true
}

func (e *engine) processVideo(it quark.File, sourceRel string) error {
	if err := e.ctx.Err(); err != nil {
		return err
	}
	if it.FID == "" {
		e.errorf("视频 %q 缺少 fid，无法生成", sourceRel)
		return nil
	}
	targetRel, err := StrmPathForVideo(sourceRel)
	if err != nil {
		e.errorf("无法生成 %q 的 STRM 文件名: %v", sourceRel, err)
		return nil
	}
	key := manifestKey(KindStrm, targetRel)
	if !e.claimTarget(targetRel, "source:"+sourceRel) {
		return nil
	}
	streamURL, err := StreamURL(e.task.SiteURL, e.task.URLPrefix, e.task.MountPath, sourceRel)
	if err != nil {
		e.errorf("无法生成 %q 的播放地址: %v", sourceRel, err)
		return nil
	}
	want := []byte(streamURL + "\n")
	entry := ManifestEntry{
		Kind:            KindStrm,
		RelPath:         targetRel,
		RemotePath:      sourceRel,
		SourceFID:       it.FID,
		SourceSize:      it.Size,
		SourceUpdatedAt: it.UpdatedAt,
		LocalSize:       int64(len(want)),
		StreamURL:       streamURL,
	}
	_, managed := e.manifest.Entries[key]
	target, fi, err := e.safeLocalPath(targetRel)
	if err != nil {
		e.errorf("STRM 目标 %q 不安全或无法访问: %v", targetRel, err)
		return nil
	}
	if fi != nil {
		if !fi.Mode().IsRegular() {
			if managed {
				e.errorf("STRM 目标 %q 被非普通文件占用，已跳过", targetRel)
			} else {
				e.warnf("STRM 目标 %q 已存在且不是普通文件，不覆盖", targetRel)
			}
			return nil
		}
		if sameFileContent(target, want, fi.Size()) {
			if !managed {
				// Existing content is byte-for-byte what we would generate; adopt it
				// into the manifest without rewriting the file.
				e.info("清单外文件 %q 与应生成的 STRM 内容一致，已纳入管理", targetRel)
			}
			e.manifest.Entries[key] = entry
			e.seen[key] = true
			e.counts.StrmUnchanged++
			return nil
		}
		if !managed {
			e.warnf("目标 %q 已存在且不属于本任务，不覆盖用户文件", targetRel)
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		e.errorf("创建 STRM 目录失败 %q: %v", filepath.Dir(targetRel), err)
		return nil
	}
	if err := store.WriteFileAtomic(target, want, 0o644); err != nil {
		e.errorf("写入 STRM %q 失败: %v", targetRel, err)
		return nil
	}
	e.manifest.Entries[key] = entry
	e.seen[key] = true
	e.counts.StrmWritten++
	return nil
}

func sameFileContent(path string, want []byte, size int64) bool {
	if size != int64(len(want)) {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	got := make([]byte, len(want))
	if _, err := io.ReadFull(f, got); err != nil {
		return false
	}
	return bytes.Equal(got, want)
}

func (e *engine) processSidecar(it quark.File, sourceRel string) error {
	if err := e.ctx.Err(); err != nil {
		return err
	}
	if it.FID == "" {
		e.errorf("旁挂文件 %q 缺少 fid，无法下载", sourceRel)
		return nil
	}
	key := manifestKey(KindSidecar, sourceRel)
	if !e.claimTarget(sourceRel, "source:"+sourceRel) {
		return nil
	}
	old, managed := e.manifest.Entries[key]
	target, fi, err := e.safeLocalPath(sourceRel)
	if err != nil {
		e.errorf("旁挂目标 %q 不安全或无法访问: %v", sourceRel, err)
		return nil
	}
	if fi != nil && fi.Mode()&os.ModeSymlink != 0 {
		e.errorf("旁挂目标 %q 是符号链接，已跳过且不覆盖", sourceRel)
		return nil
	}
	if fi != nil && !fi.Mode().IsRegular() {
		e.errorf("旁挂目标 %q 被非普通文件占用，已跳过", sourceRel)
		return nil
	}
	if managed && old.SourceFID == it.FID && old.SourceSize == it.Size && old.SourceUpdatedAt == it.UpdatedAt && fi != nil && fi.Size() == it.Size {
		e.seen[key] = true
		e.counts.SidecarsUnchanged++
		return nil
	}
	if fi != nil && !managed {
		e.warnf("旁挂目标 %q 已存在且不属于本任务，不覆盖用户文件", sourceRel)
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		e.errorf("创建旁挂目录失败 %q: %v", filepath.Dir(sourceRel), err)
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".cloudstrm-dl-*.tmp")
	if err != nil {
		e.errorf("创建旁挂临时文件失败 %q: %v", sourceRel, err)
		return nil
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	body, err := e.remote.OpenDownload(e.ctx, it.FID)
	if err != nil {
		cleanup()
		if e.ctx.Err() != nil {
			return e.ctx.Err()
		}
		e.errorf("下载旁挂 %q 失败: %v", sourceRel, err)
		return nil
	}
	n, copyErr := io.Copy(tmp, body)
	closeErr := body.Close()
	if copyErr != nil || closeErr != nil {
		cleanup()
		if e.ctx.Err() != nil {
			return e.ctx.Err()
		}
		if copyErr == nil {
			copyErr = closeErr
		}
		e.errorf("下载旁挂 %q 中断: %v", sourceRel, copyErr)
		return nil
	}
	if it.Size > 0 && n != it.Size {
		cleanup()
		e.errorf("下载旁挂 %q 大小不匹配（期望 %d 字节，实际 %d 字节）", sourceRel, it.Size, n)
		return nil
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		e.errorf("落盘旁挂 %q 失败: %v", sourceRel, err)
		return nil
	}
	if err := tmp.Chmod(0o644); err != nil {
		cleanup()
		e.errorf("设置旁挂权限失败 %q: %v", sourceRel, err)
		return nil
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		e.errorf("关闭旁挂临时文件失败 %q: %v", sourceRel, err)
		return nil
	}
	if err := os.Rename(tmpName, target); err != nil {
		_ = os.Remove(tmpName)
		e.errorf("写入旁挂 %q 失败: %v", sourceRel, err)
		return nil
	}
	e.manifest.Entries[key] = ManifestEntry{
		Kind:            KindSidecar,
		RelPath:         sourceRel,
		RemotePath:      sourceRel,
		SourceFID:       it.FID,
		SourceSize:      it.Size,
		SourceUpdatedAt: it.UpdatedAt,
		LocalSize:       n,
	}
	e.seen[key] = true
	e.counts.SidecarsDownloaded++
	e.counts.BytesDownloaded += n
	return nil
}

// prune removes only paths recorded in this task's manifest that were absent
// from a fully successful scan. It is never called after a listing/network/FS error.
func (e *engine) prune() {
	keys := make([]string, 0, len(e.manifest.Entries))
	for k := range e.manifest.Entries {
		if !e.seen[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	dirs := make(map[string]bool)
	for _, key := range keys {
		entry := e.manifest.Entries[key]
		target, fi, err := e.safeLocalPath(entry.RelPath)
		if err != nil {
			e.warnf("清理旧文件 %q 被跳过（目标不安全或不可访问）: %v", entry.RelPath, err)
			continue
		}
		if fi == nil {
			delete(e.manifest.Entries, key)
			continue
		}
		if !fi.Mode().IsRegular() {
			e.warnf("清理旧文件 %q 被跳过（目标不再是普通文件）", entry.RelPath)
			continue
		}
		if err := os.Remove(target); err != nil {
			if os.IsNotExist(err) {
				delete(e.manifest.Entries, key)
				continue
			}
			e.errorf("清理旧文件 %q 失败: %v", entry.RelPath, err)
			continue
		}
		delete(e.manifest.Entries, key)
		if entry.Kind == KindStrm {
			e.counts.StrmRemoved++
		} else if entry.Kind == KindSidecar {
			e.counts.SidecarsRemoved++
		}
		dirs[filepath.Dir(target)] = true
	}
	// Remove only directories emptied by this cleanup, never the output root.
	list := make([]string, 0, len(dirs))
	for d := range dirs {
		list = append(list, d)
	}
	sort.Slice(list, func(i, j int) bool {
		return len(list[i]) > len(list[j])
	})
	for _, d := range list {
		for d != e.root && pathWithinLocal(e.root, d) {
			info, err := os.Lstat(d)
			if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				break
			}
			if err := os.Remove(d); err != nil {
				break
			}
			d = filepath.Dir(d)
		}
	}
}

func prepareRoot(outputDir string) (string, error) {
	if err := os.MkdirAll(outputDir, 0o755); err != nil {
		return "", fmt.Errorf("创建本地输出目录失败: %w", err)
	}
	st, err := os.Stat(outputDir)
	if err != nil {
		return "", fmt.Errorf("无法访问本地输出目录: %w", err)
	}
	if !st.IsDir() {
		return "", fmt.Errorf("本地输出目录不是文件夹")
	}
	root, err := filepath.EvalSymlinks(outputDir)
	if err != nil {
		return "", fmt.Errorf("无法解析本地输出目录: %w", err)
	}
	return filepath.Clean(root), nil
}

func pathWithinLocal(root, p string) bool {
	if runtime.GOOS == "windows" {
		root = strings.ToLower(root)
		p = strings.ToLower(p)
	}
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// safeLocalPath joins a slash-separated relative path under root, refusing
// traversal, backslashes, symlinked components, and non-directory parents.
func (e *engine) safeLocalPath(rel string) (string, os.FileInfo, error) {
	if err := ValidateRelativeRemotePath(rel); err != nil {
		return "", nil, err
	}
	segs := strings.Split(rel, "/")
	if runtime.GOOS == "windows" {
		for _, seg := range segs {
			if strings.ContainsAny(seg, `<>:"|?*`) || strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") {
				return "", nil, fmt.Errorf("文件名在 Windows 本地文件系统上不受支持")
			}
		}
	}
	cur := e.root
	var finalInfo os.FileInfo
	for i, seg := range segs {
		cur = filepath.Join(cur, seg)
		if !pathWithinLocal(e.root, cur) || cur == e.root {
			return "", nil, fmt.Errorf("路径越出输出目录")
		}
		info, err := os.Lstat(cur)
		if os.IsNotExist(err) {
			// No existing descendant can exist beneath a missing parent. Finish
			// joining the remaining segments after syntax checks above.
			for _, rest := range segs[i+1:] {
				cur = filepath.Join(cur, rest)
				if !pathWithinLocal(e.root, cur) || cur == e.root {
					return "", nil, fmt.Errorf("路径越出输出目录")
				}
			}
			return cur, nil, nil
		}
		if err != nil {
			return "", nil, err
		}
		if i < len(segs)-1 {
			if info.Mode()&os.ModeSymlink != 0 {
				return "", nil, fmt.Errorf("父路径包含符号链接")
			}
			if !info.IsDir() {
				return "", nil, fmt.Errorf("父路径不是文件夹")
			}
		} else {
			finalInfo = info
		}
	}
	return cur, finalInfo, nil
}
