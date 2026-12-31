package app

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"

	"cloudstrm/internal/quark"
	"cloudstrm/internal/store"
	"cloudstrm/internal/syncer"
)

// pathSegments splits a normalized, decoded task path into non-empty segments.
// Task URL prefixes and mount paths are stored decoded by store validation.
func pathSegments(value string) []string {
	trimmed := strings.Trim(value, "/")
	if trimmed == "" {
		return nil
	}
	parts := strings.Split(trimmed, "/")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// requestPathSegments returns decoded path segments straight from the escaped
// request target. Encoded slashes are rejected so each segment remains one
// source file name and cannot alter the cloud path structure.
func requestPathSegments(r *http.Request) ([]string, bool) {
	escaped := r.URL.EscapedPath()
	if escaped == "" || escaped == "/" || !strings.HasPrefix(escaped, "/") {
		return nil, false
	}
	rawParts := strings.Split(strings.TrimPrefix(escaped, "/"), "/")
	parts := make([]string, 0, len(rawParts))
	for _, raw := range rawParts {
		part, err := url.PathUnescape(raw)
		if err != nil || part == "" || strings.ContainsAny(part, `/\`) {
			return nil, false
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return nil, false
	}
	return parts, true
}

// taskPlaybackPrefixes returns the path prefixes a playback request may use.
// The site URL may contain a reverse-proxy base path; some mounts strip that
// path before forwarding, while others preserve it. Accept either form.
func taskPlaybackPrefixes(task store.Task) [][]string {
	core := make([]string, 0, 4)
	core = append(core, pathSegments(task.URLPrefix)...)
	core = append(core, pathSegments(task.MountPath)...)
	if len(core) == 0 {
		return nil
	}
	prefixes := [][]string{core}
	if site, err := url.Parse(task.SiteURL); err == nil {
		if base := pathSegments(site.Path); len(base) > 0 {
			withBase := make([]string, 0, len(base)+len(core))
			withBase = append(withBase, base...)
			withBase = append(withBase, core...)
			prefixes = append(prefixes, withBase)
		}
	}
	return prefixes
}

func startsWithPathSegments(actual, prefix []string) bool {
	if len(prefix) == 0 || len(actual) <= len(prefix) {
		return false
	}
	for i := range prefix {
		if actual[i] != prefix[i] {
			return false
		}
	}
	return true
}

// resolvePlayback maps a generated .strm URL back to the video's FID through
// the per-task manifests written by the sync engine. The second return value
// reports whether any task owns the URL prefix, even if no entry exists yet.
func (s *Server) resolvePlayback(parts []string) (syncer.ManifestEntry, string, bool, error) {
	snapshot := s.store.Snapshot()
	prefixMatched := false
	for _, task := range snapshot.Tasks {
		sourceRel := ""
		matched := false
		for _, prefix := range taskPlaybackPrefixes(task) {
			if startsWithPathSegments(parts, prefix) {
				sourceRel = strings.Join(parts[len(prefix):], "/")
				matched = true
				break
			}
		}
		if !matched || syncer.ValidateRelativeRemotePath(sourceRel) != nil {
			continue
		}
		prefixMatched = true
		entry, ok, err := syncer.LookupStreamEntry(s.dataDir, task.ID, sourceRel)
		if err != nil {
			return syncer.ManifestEntry{}, "", true, fmt.Errorf("读取任务 %s 的播放清单失败: %w", task.ID, err)
		}
		if ok {
			return entry, task.ID, true, nil
		}
	}
	return syncer.ManifestEntry{}, "", prefixMatched, nil
}

// tryServePlayback handles a public STRM playback URL with a short-lived
// upstream redirect. It is called before serving embedded static files. A
// false result means the URL is unrelated to any task and should fall through
// to normal static/UI handling.
func (s *Server) tryServePlayback(w http.ResponseWriter, r *http.Request) bool {
	if s.store == nil || s.quark == nil {
		return false
	}
	parts, ok := requestPathSegments(r)
	if !ok {
		return false
	}
	entry, taskID, prefixMatched, err := s.resolvePlayback(parts)
	if err != nil {
		log.Printf("播放映射失败: %v", err)
		http.Error(w, "播放服务暂时不可用，请查看 Cloud STRM 服务日志", http.StatusInternalServerError)
		return true
	}
	if !prefixMatched {
		return false
	}
	if taskID == "" || entry.SourceFID == "" {
		http.Error(w, "找不到对应的 STRM 播放映射，请先成功运行同步任务", http.StatusNotFound)
		return true
	}
	status := s.quark.Status()
	if !status.Connected || status.ReauthNeeded {
		http.Error(w, "夸克TV 尚未连接或登录已失效", http.StatusServiceUnavailable)
		return true
	}
	link, err := s.quark.PlayURL(r.Context(), entry.SourceFID)
	if err != nil {
		if errors.Is(err, quark.ErrNotLoggedIn) || errors.Is(err, quark.ErrReauthNeeded) {
			http.Error(w, "夸克TV 尚未连接或登录已失效", http.StatusServiceUnavailable)
			return true
		}
		// Some files have no transcoding stream. Keep a fallback to the
		// original download URL rather than failing playback outright.
		log.Printf("获取转码播放地址失败 task=%s fid=%s，尝试原始下载地址: %v", taskID, entry.SourceFID, err)
		link, err = s.quark.DownloadURL(r.Context(), entry.SourceFID)
		if err != nil {
			log.Printf("获取播放地址失败 task=%s fid=%s: %v", taskID, entry.SourceFID, err)
			http.Error(w, "暂时无法获取播放地址，请查看 Cloud STRM 服务日志", http.StatusBadGateway)
			return true
		}
	}
	// Never let browsers, players, or a CDN cache a redirect containing a
	// short-lived upstream download URL.
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, link, http.StatusFound)
	return true
}
