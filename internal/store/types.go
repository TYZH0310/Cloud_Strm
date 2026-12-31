package store

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/robfig/cron/v3"
)

var (
	DefaultSchedule    = "0 4 * * *"
	DefaultURLPrefix   = "/d"
	DefaultVideoExts   = []string{"mp4", "mkv", "avi", "mov", "wmv", "flv", "ts", "m2ts", "rmvb", "webm", "mpg", "mpeg", "m4v", "3gp"}
	DefaultSidecarExts = []string{"ass", "srt", "vtt", "sub", "ssa", "sup", "nfo", "xml", "json", "jpg", "jpeg", "png", "webp", "gif", "bmp"}
	extensionPattern   = regexp.MustCompile(`^[a-z0-9]{1,12}$`)
	ScheduleParser     = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
)

// Task is one virtual mount: a QuarkTV folder mapped to a local directory.
type Task struct {
	ID                string    `json:"id"`
	Name              string    `json:"name"`
	SiteURL           string    `json:"site_url"`
	URLPrefix         string    `json:"url_prefix"`
	MountPath         string    `json:"mount_path"`
	RootFID           string    `json:"root_fid"`
	OutputDir         string    `json:"output_dir"`
	Schedule          string    `json:"schedule"`
	Enabled           bool      `json:"enabled"`
	VideoExtensions   []string  `json:"video_extensions"`
	SidecarExtensions []string  `json:"sidecar_extensions"`
	MinFileSizeMB     int64     `json:"min_file_size_mb"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

func cloneTask(t Task) Task {
	out := t
	out.VideoExtensions = append([]string(nil), t.VideoExtensions...)
	out.SidecarExtensions = append([]string(nil), t.SidecarExtensions...)
	return out
}

func defaultTask() Task {
	return Task{
		URLPrefix:         DefaultURLPrefix,
		Schedule:          DefaultSchedule,
		Enabled:           true,
		VideoExtensions:   append([]string{}, DefaultVideoExts...),
		SidecarExtensions: append([]string{}, DefaultSidecarExts...),
	}
}

// ApplyDefaults fills omitted optional fields in an API payload. Explicit
// false for Enabled is preserved by decoding into a pointer in the handler.
func (t *Task) ApplyDefaults() {
	d := defaultTask()
	if strings.TrimSpace(t.Schedule) == "" {
		t.Schedule = d.Schedule
	}
	if len(t.VideoExtensions) == 0 {
		t.VideoExtensions = d.VideoExtensions
	}
	if t.SidecarExtensions == nil {
		t.SidecarExtensions = d.SidecarExtensions
	}
}

func ParseSchedule(spec string) (cron.Schedule, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, fmt.Errorf("执行计划不能为空")
	}
	sched, err := ScheduleParser.Parse(spec)
	if err != nil {
		return nil, fmt.Errorf("无效的执行计划（需要 5 段 cron，例如 0 4 * * *，或 @every 6h）: %w", err)
	}
	if strings.HasPrefix(strings.ToLower(spec), "@every") {
		fields := strings.Fields(spec)
		if len(fields) != 2 {
			return nil, fmt.Errorf("无效的 @every 计划")
		}
		d, err := time.ParseDuration(fields[1])
		if err != nil {
			return nil, fmt.Errorf("无效的 @every 间隔: %w", err)
		}
		if d < time.Minute {
			return nil, fmt.Errorf("@every 间隔不能短于 1 分钟")
		}
	}
	return sched, nil
}

func normalizeExtensions(in []string) ([]string, error) {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, group := range in {
		for _, token := range strings.FieldsFunc(group, func(r rune) bool {
			return r == ',' || r == ';'
		}) {
			ext := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(token), "."))
			if ext == "" {
				continue
			}
			if !extensionPattern.MatchString(ext) {
				return nil, fmt.Errorf("扩展名 %q 无效（仅允许 1–12 位小写字母或数字）", token)
			}
			if ext == "strm" {
				return nil, fmt.Errorf("扩展名 strm 为输出专用，不能作为输入扩展名")
			}
			if !seen[ext] {
				seen[ext] = true
				out = append(out, ext)
			}
		}
	}
	return out, nil
}

// normalizeURLPath keeps literal decoded path segments and returns a path that
// starts with a single slash. Empty/"/" is returned as "" when allowEmpty.
func normalizeURLPath(value string, allowEmpty bool) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" || value == "/" {
		if allowEmpty {
			return "", nil
		}
		return "", fmt.Errorf("不能为空")
	}
	if !strings.HasPrefix(value, "/") {
		return "", fmt.Errorf("必须以 / 开头")
	}
	if strings.ContainsAny(value, "?#\\") {
		return "", fmt.Errorf("不能包含 ?、# 或反斜杠")
	}
	parts := strings.Split(strings.TrimRight(value, "/"), "/")
	segs := make([]string, 0, len(parts))
	for i, p := range parts {
		if i == 0 {
			continue
		}
		if p == "" {
			return "", fmt.Errorf("不能包含连续的斜杠")
		}
		if p == "." || p == ".." {
			return "", fmt.Errorf("不能包含 . 或 .. 路径段")
		}
		for _, r := range p {
			if r < 0x20 || r == 0x7f {
				return "", fmt.Errorf("不能包含控制字符")
			}
		}
		if !utf8.ValidString(p) {
			return "", fmt.Errorf("必须是有效的 UTF-8 文本")
		}
		segs = append(segs, p)
	}
	return "/" + strings.Join(segs, "/"), nil
}

func normalizeSiteURL(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("不能为空")
	}
	if strings.ContainsAny(value, " \t\r\n") {
		return "", fmt.Errorf("不能包含空白字符")
	}
	u, err := url.Parse(value)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("必须是完整的 http(s) 地址，例如 https://media.example.com")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("仅支持 http 或 https")
	}
	if u.User != nil {
		return "", fmt.Errorf("不能包含用户名或密码")
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", fmt.Errorf("不能包含查询参数或锚点")
	}
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = strings.TrimRight(u.RawPath, "/")
	return strings.TrimRight(u.String(), "/"), nil
}

// canonicalPath resolves symlinks in the longest existing prefix so overlap
// checks still work for directories that will be created on the first run.
func canonicalPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	abs = filepath.Clean(abs)
	existing := abs
	suffix := ""
	for {
		resolved, err := filepath.EvalSymlinks(existing)
		if err == nil {
			return filepath.Clean(filepath.Join(resolved, suffix)), nil
		}
		if !os.IsNotExist(err) {
			// Permission or other errors: fall back to the syntactic path.
			return abs, nil
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return abs, nil
		}
		suffix = filepath.Join(filepath.Base(existing), suffix)
		existing = parent
	}
}

func pathWithin(parent, child string) bool {
	if runtime.GOOS == "windows" {
		parent = strings.ToLower(parent)
		child = strings.ToLower(child)
	}
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// ValidateAndNormalize validates a task and updates all normalised fields.
// all is the current task list; excludeID is the task being edited ("" for new).
func ValidateAndNormalize(t *Task, all []Task, excludeID, dataDir string) error {
	if !utf8.ValidString(t.Name) {
		return fmt.Errorf("任务名称必须是有效的 UTF-8 文本")
	}
	t.Name = strings.TrimSpace(t.Name)
	if t.Name == "" {
		return fmt.Errorf("任务名称不能为空")
	}
	if utf8.RuneCountInString(t.Name) > 100 {
		return fmt.Errorf("任务名称不能超过 100 个字符")
	}
	for _, r := range t.Name {
		if unicode.IsControl(r) {
			return fmt.Errorf("任务名称不能包含控制字符")
		}
	}
	site, err := normalizeSiteURL(t.SiteURL)
	if err != nil {
		return fmt.Errorf("站点 URL %w", err)
	}
	t.SiteURL = site
	prefix, err := normalizeURLPath(t.URLPrefix, true)
	if err != nil {
		return fmt.Errorf("URL 前缀%w", err)
	}
	t.URLPrefix = prefix
	mount, err := normalizeURLPath(t.MountPath, false)
	if err != nil {
		return fmt.Errorf("挂载路径%w", err)
	}
	t.MountPath = mount
	t.RootFID = strings.TrimSpace(t.RootFID)
	if t.RootFID == "" {
		t.RootFID = "0"
	}
	if len(t.RootFID) > 128 || strings.ContainsAny(t.RootFID, " \t\r\n/\\") {
		return fmt.Errorf("夸克根目录 FID 无效（可直接填写 0 表示根目录）")
	}

	rawSchedule := strings.TrimSpace(t.Schedule)
	if _, err := ParseSchedule(rawSchedule); err != nil {
		return err
	}
	t.Schedule = rawSchedule

	video, err := normalizeExtensions(t.VideoExtensions)
	if err != nil {
		return fmt.Errorf("视频扩展名: %w", err)
	}
	if len(video) == 0 {
		return fmt.Errorf("视频扩展名至少需要填写一个")
	}
	side, err := normalizeExtensions(t.SidecarExtensions)
	if err != nil {
		return fmt.Errorf("旁挂扩展名: %w", err)
	}
	sideSet := map[string]bool{}
	for _, e := range side {
		sideSet[e] = true
	}
	for _, e := range video {
		if sideSet[e] {
			return fmt.Errorf("扩展名 .%s 不能同时出现在视频和旁挂列表中", e)
		}
	}
	if len(video)+len(side) > 128 {
		return fmt.Errorf("扩展名总数过多")
	}
	t.VideoExtensions, t.SidecarExtensions = video, side
	if t.MinFileSizeMB < 0 || t.MinFileSizeMB > 1024*1024 {
		return fmt.Errorf("最小文件大小必须在 0 到 1048576 MB 之间")
	}

	out := strings.TrimSpace(t.OutputDir)
	if out == "" {
		return fmt.Errorf("本地输出目录不能为空")
	}
	if !filepath.IsAbs(out) {
		return fmt.Errorf("本地输出目录必须是绝对路径（容器内请填写已映射的路径，例如 /strm）")
	}
	out = filepath.Clean(out)
	if filepath.Dir(out) == out {
		return fmt.Errorf("本地输出目录不能是磁盘根目录")
	}
	if st, err := os.Lstat(out); err == nil {
		if st.Mode()&os.ModeSymlink != 0 {
			// A symlinked mount root is intentional in many deployments. Follow it.
			st, err = os.Stat(out)
			if err != nil {
				return fmt.Errorf("本地输出目录无法访问: %w", err)
			}
		}
		if !st.IsDir() {
			return fmt.Errorf("本地输出目录已存在但不是文件夹")
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("本地输出目录无法访问: %w", err)
	}
	t.OutputDir = out

	outCanon, err := canonicalPath(out)
	if err != nil {
		return fmt.Errorf("无法解析本地输出目录: %w", err)
	}
	if dataDir != "" {
		dataCanon, err := canonicalPath(dataDir)
		if err == nil && (pathWithin(dataCanon, outCanon) || pathWithin(outCanon, dataCanon)) {
			return fmt.Errorf("本地输出目录不能与程序数据目录重叠")
		}
	}
	for _, other := range all {
		if other.ID == excludeID {
			continue
		}
		otherCanon, err := canonicalPath(other.OutputDir)
		if err != nil {
			otherCanon = filepath.Clean(other.OutputDir)
		}
		if pathWithin(outCanon, otherCanon) || pathWithin(otherCanon, outCanon) {
			return fmt.Errorf("本地输出目录与任务「%s」的目录重叠；每个任务必须使用互不包含的目录，以免清理时互相影响", other.Name)
		}
	}
	return nil
}
