package quark

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// File is the subset of the Quark TV file record used by the sync engine.
type File struct {
	FID          string `json:"fid"`
	ParentFID    string `json:"parent_fid"`
	Name         string `json:"filename"`
	Size         int64  `json:"size"`
	IsDir        int    `json:"isdir"`
	Category     int    `json:"category"`
	FileType     string `json:"file_type"`
	UpdatedAt    int64  `json:"updated_at"` // milliseconds since epoch
	Duration     int64  `json:"duration"`
	ThumbnailURL string `json:"thumbnail_url,omitempty"`
}

func (f File) Directory() bool { return f.IsDir == 1 }

const listPageSize = 100

// ListAll returns every child of parentFID, walking all paginated responses.
// Any failed page is returned as an error so callers can suppress destructive
// cleanup for an incomplete directory scan.
func (c *Client) ListAll(ctx context.Context, parentFID string) ([]File, error) {
	if strings.TrimSpace(parentFID) == "" {
		parentFID = "0"
	}
	all := make([]File, 0, listPageSize)
	for page := 0; page < 100000; page++ {
		params := url.Values{
			"method":     {"list"},
			"parent_fid": {parentFID},
			"order_by":   {"3"},
			"desc":       {"1"},
			"category":   {""},
			"source":     {""},
			"ex_source":  {""},
			"list_all":   {"0"},
			"page_size":  {fmt.Sprintf("%d", listPageSize)},
			"page_index": {fmt.Sprintf("%d", page)},
		}
		body, err := c.signedGet(ctx, "/file", params)
		if err != nil {
			return nil, fmt.Errorf("列出夸克目录失败: %w", err)
		}
		var resp struct {
			Data struct {
				TotalCount int64  `json:"total_count"`
				Files      []File `json:"files"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &resp); err != nil {
			return nil, fmt.Errorf("夸克目录响应无法解析")
		}
		all = append(all, resp.Data.Files...)
		if int64(len(all)) >= resp.Data.TotalCount {
			return all, nil
		}
		if len(resp.Data.Files) == 0 {
			return nil, fmt.Errorf("夸克目录分页不完整（已获取 %d / %d 项）", len(all), resp.Data.TotalCount)
		}
	}
	return nil, fmt.Errorf("夸克目录分页层数过多，已中止")
}

// DownloadURL returns a fresh CDN URL for downloading the original file.
func (c *Client) DownloadURL(ctx context.Context, fid string) (string, error) {
	if strings.TrimSpace(fid) == "" {
		return "", fmt.Errorf("文件 fid 为空")
	}
	params := url.Values{
		"method":     {"download"},
		"group_by":   {"source"},
		"fid":        {fid},
		"resolution": {"low,normal,high,super,2k,4k"},
		"support":    {"dolby_vision"},
	}
	body, err := c.signedGet(ctx, "/file", params)
	if err != nil {
		return "", fmt.Errorf("获取夸克下载链接失败: %w", err)
	}
	var resp struct {
		Data struct {
			DownloadURL string `json:"download_url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", fmt.Errorf("夸克下载链接响应无法解析")
	}
	link := strings.TrimSpace(resp.Data.DownloadURL)
	if link == "" {
		return "", fmt.Errorf("夸克未返回下载链接")
	}
	u, err := url.Parse(link)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("夸克返回了无效的下载链接")
	}
	return link, nil
}

// PlayURL returns a browser/player-friendly streaming URL for a video. It uses
// the Quark TV "streaming" method, which returns a short-lived video-play URL
// rather than the attachment-style original download URL. That distinction is
// what lets a browser play a generated .strm link directly after the redirect.
func (c *Client) PlayURL(ctx context.Context, fid string) (string, error) {
	if strings.TrimSpace(fid) == "" {
		return "", fmt.Errorf("文件 fid 为空")
	}
	params := url.Values{
		"method":     {"streaming"},
		"group_by":   {"source"},
		"fid":        {fid},
		"resolution": {"low,normal,high,super,2k,4k"},
		"support":    {"dolby_vision"},
	}
	body, err := c.signedGet(ctx, "/file", params)
	if err != nil {
		return "", fmt.Errorf("获取夸克播放链接失败: %w", err)
	}
	var resp struct {
		Data struct {
			VideoInfo []struct {
				URL string `json:"url"`
			} `json:"video_info"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", fmt.Errorf("夸克播放链接响应无法解析")
	}
	for _, info := range resp.Data.VideoInfo {
		link := strings.TrimSpace(info.URL)
		if link == "" {
			continue
		}
		u, err := url.Parse(link)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			continue
		}
		return link, nil
	}
	return "", fmt.Errorf("夸克未返回可播放的转码地址")
}

// OpenDownload opens a streaming GET for the original file. The caller must
// close the response body. Error messages deliberately omit the signed CDN URL.
func (c *Client) OpenDownload(ctx context.Context, fid string) (io.ReadCloser, error) {
	link, err := c.DownloadURL(ctx, fid)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return nil, fmt.Errorf("构造下载请求失败")
	}
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "*/*")
	dl := *c.httpClient
	if dl.Timeout > 0 {
		dl.Timeout = 20 * time.Minute
	}
	resp, err := dl.Do(req)
	if err != nil {
		return nil, networkError("下载夸克文件失败", err)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		resp.Body.Close()
		return nil, fmt.Errorf("下载夸克文件失败: 上游返回 HTTP %d", resp.StatusCode)
	}
	return resp.Body, nil
}
