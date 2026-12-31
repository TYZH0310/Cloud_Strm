package syncer

import (
	"fmt"
	"net/url"
	"path"
	"strings"
	"unicode/utf8"
)

const (
	AllowedKindVideo   = "video"
	AllowedKindSidecar = "sidecar"
)

// StreamURL builds the public .strm line for a source file. Every path segment
// is percent-encoded, while the already-normalised site URL and its optional
// base path are kept intact.
func StreamURL(taskSiteURL, prefix, mountPath, sourceRelPath string) (string, error) {
	if err := ValidateRelativeRemotePath(sourceRelPath); err != nil {
		return "", err
	}
	parts := make([]string, 0, 8)
	for _, raw := range []string{prefix, mountPath} {
		for _, seg := range strings.Split(strings.Trim(raw, "/"), "/") {
			if seg != "" {
				parts = append(parts, url.PathEscape(seg))
			}
		}
	}
	for _, seg := range strings.Split(sourceRelPath, "/") {
		parts = append(parts, url.PathEscape(seg))
	}
	return strings.TrimRight(taskSiteURL, "/") + "/" + strings.Join(parts, "/"), nil
}

// ValidateRelativeRemotePath rejects anything that could escape an output
// directory if it were later used as a local path. Remote names may contain
// spaces, unicode and URL-significant punctuation, but never path separators.
func ValidateRelativeRemotePath(rel string) error {
	if rel == "" {
		return fmt.Errorf("相对路径为空")
	}
	if !utf8.ValidString(rel) {
		return fmt.Errorf("路径不是有效的 UTF-8")
	}
	if strings.HasPrefix(rel, "/") || strings.Contains(rel, "\\") || strings.ContainsRune(rel, 0) {
		return fmt.Errorf("路径包含不允许的字符")
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("路径包含空段、. 或 ..")
		}
		for _, r := range seg {
			if r < 0x20 || r == 0x7f {
				return fmt.Errorf("路径包含控制字符")
			}
		}
	}
	return nil
}

// ValidSourceName validates a single filename returned by Quark before joining
// it to a relative path.
func ValidSourceName(name string) error {
	if name == "" || name == "." || name == ".." || !utf8.ValidString(name) {
		return fmt.Errorf("文件名无效")
	}
	if strings.ContainsAny(name, "/\\") || strings.ContainsRune(name, 0) {
		return fmt.Errorf("文件名包含路径分隔符")
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("文件名包含控制字符")
		}
	}
	return nil
}

// SplitExtension uses the last dot and ignores dotfiles such as ".mp4".
func SplitExtension(name string) (base, ext string) {
	i := strings.LastIndexByte(name, '.')
	if i <= 0 || i == len(name)-1 {
		return name, ""
	}
	return name[:i], strings.ToLower(name[i+1:])
}

// StrmPathForVideo replaces the final extension with ".strm" and preserves
// directories and the rest of the original basename.
func StrmPathForVideo(sourceRel string) (string, error) {
	if err := ValidateRelativeRemotePath(sourceRel); err != nil {
		return "", err
	}
	dir, name := path.Split(sourceRel)
	base, ext := SplitExtension(name)
	if ext == "" || base == "" {
		return "", fmt.Errorf("视频文件名没有可用扩展名")
	}
	return dir + base + ".strm", nil
}

func FilenameExt(name string) string {
	_, ext := SplitExtension(name)
	return ext
}
