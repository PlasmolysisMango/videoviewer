// Package asmrgay integrates asmrgay.com (ASMR 基佬中心), an OpenList file
// site, through its JSON API: directory browsing (fs/list), keyword search
// (fs/search) and playable link resolution (fs/get). Works are HLS playlists
// (*.m3u8 with TS audio segments) or plain audio/video files served from a
// public CORS-enabled media host.
package asmrgay

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	pathpkg "path"
	"strings"
	"sync"
	"time"
)

const (
	DefaultBaseURL = "https://www.asmrgay.com"

	userAgent    = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"
	maxJSONBytes = 8 << 20

	listCacheTTL = 3 * time.Minute
	getCacheTTL  = 10 * time.Minute
)

// DefaultBaseURLs 是同一套 OpenList 后端的可用入口；主站不可达时按序切换。
var DefaultBaseURLs = []string{
	"https://www.asmrgay.com",
	"https://www.asmrd.com",
	"https://two.asmr.gay",
}

// Options configures a Client.
type Options struct {
	// BaseURLs overrides the mirror list; empty uses DefaultBaseURLs.
	BaseURLs []string
	Proxy    string
	Timeout  time.Duration
	// Transport is a trusted override; proxy settings belong to the injected transport.
	Transport http.RoundTripper
}

// Item 是 OpenList 的一个文件或目录。
type Item struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	IsDir    bool   `json:"is_dir"`
	Size     int64  `json:"size"`
	Modified string `json:"modified"`
	Type     int    `json:"type"`
	RawURL   string `json:"raw_url,omitempty"`
}

// ListPage 是目录/搜索的分页结果。
type ListPage struct {
	Items   []Item
	Page    int
	PerPage int
	Total   int
	HasNext bool
}

type Client struct {
	http  *http.Client
	bases []string

	mu      sync.Mutex
	current int

	cacheMu sync.Mutex
	lists   map[string]listEntry
	gets    map[string]getEntry
}

type listEntry struct {
	at   time.Time
	page ListPage
}

type getEntry struct {
	at   time.Time
	item Item
}

func New(opts Options) (*Client, error) {
	bases := opts.BaseURLs
	if len(bases) == 0 {
		bases = DefaultBaseURLs
	}
	normalized := make([]string, 0, len(bases))
	for _, raw := range bases {
		base := strings.TrimRight(strings.TrimSpace(raw), "/")
		u, err := url.Parse(base)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			continue
		}
		normalized = append(normalized, base)
	}
	if len(normalized) == 0 {
		return nil, fmt.Errorf("asmrgay: no valid base url")
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 40 * time.Second
	}
	transport := opts.Transport
	if transport == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.DialContext = (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext
		tr.TLSHandshakeTimeout = 15 * time.Second
		tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
		if opts.Proxy != "" {
			if pu, err := url.Parse(opts.Proxy); err == nil {
				tr.Proxy = http.ProxyURL(pu)
			}
		}
		transport = tr
	}
	return &Client{
		http:  &http.Client{Transport: transport, Timeout: timeout},
		bases: normalized,
		lists: make(map[string]listEntry),
		gets:  make(map[string]getEntry),
	}, nil
}

// BaseURLs 返回规范化后的入口列表（首个为当前优先入口）。
func (c *Client) BaseURLs() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]string, 0, len(c.bases))
	for i := range c.bases {
		out = append(out, c.bases[(c.current+i)%len(c.bases)])
	}
	return out
}

// List 列出目录；page 从 1 起。
func (c *Client) List(ctx context.Context, rawPath string, page, perPage int) (ListPage, error) {
	clean, err := CleanPath(rawPath)
	if err != nil {
		return ListPage{}, err
	}
	page, perPage = normalizePage(page, perPage)
	key := fmt.Sprintf("list|%s|%d|%d", clean, page, perPage)
	if cached, ok := c.cachedList(key); ok {
		return cached, nil
	}
	payload := map[string]any{
		"path": clean, "password": "", "page": page, "per_page": perPage, "refresh": false,
	}
	var data fsData
	if err := c.post(ctx, "/api/fs/list", payload, &data); err != nil {
		return ListPage{}, err
	}
	items := make([]Item, 0, len(data.Content))
	for _, entry := range data.Content {
		items = append(items, entry.toItem(clean))
	}
	res := ListPage{
		Items:   items,
		Page:    page,
		PerPage: perPage,
		Total:   data.Total,
		HasNext: data.Total > page*perPage,
	}
	c.cacheList(key, res)
	return res, nil
}

// Mounts 返回站点根目录下的挂载目录（asmr / asmr2 / asmr4 ...）。
func (c *Client) Mounts(ctx context.Context) ([]Item, error) {
	root, err := c.List(ctx, "/", 1, 100)
	if err != nil {
		return nil, err
	}
	mounts := make([]Item, 0, len(root.Items))
	for _, item := range root.Items {
		if item.IsDir {
			mounts = append(mounts, item)
		}
	}
	return mounts, nil
}

// Search 关键字搜索（OpenList 索引；未启用索引时回退到目录名匹配）。
func (c *Client) Search(ctx context.Context, query string, page, perPage int) (ListPage, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return ListPage{Page: 1, PerPage: perPage}, nil
	}
	page, perPage = normalizePage(page, perPage)
	payload := map[string]any{
		"parent": "/", "keywords": query, "scope": 0,
		"page": page, "per_page": perPage, "password": "",
	}
	var data fsData
	err := c.post(ctx, "/api/fs/search", payload, &data)
	if err != nil {
		if ctx.Err() != nil {
			return ListPage{}, err
		}
		// 索引未启用或搜索接口异常：退回挂载目录名匹配，保证可发现创作者。
		return c.fallbackSearch(ctx, query, perPage)
	}
	items := make([]Item, 0, len(data.Content))
	for _, entry := range data.Content {
		items = append(items, entry.toSearchItem())
	}
	return ListPage{
		Items:   items,
		Page:    page,
		PerPage: perPage,
		Total:   data.Total,
		HasNext: data.Total > page*perPage,
	}, nil
}

func (c *Client) fallbackSearch(ctx context.Context, query string, perPage int) (ListPage, error) {
	mounts, err := c.Mounts(ctx)
	if err != nil {
		return ListPage{}, err
	}
	needle := strings.ToLower(query)
	items := make([]Item, 0, 8)
	for _, mount := range mounts {
		if strings.Contains(strings.ToLower(mount.Name), needle) {
			items = append(items, mount)
			continue
		}
		page, err := c.List(ctx, mount.Path, 1, perPage)
		if err != nil {
			continue
		}
		for _, item := range page.Items {
			if strings.Contains(strings.ToLower(item.Name), needle) {
				items = append(items, item)
				if len(items) >= perPage {
					break
				}
			}
		}
		if len(items) >= perPage {
			break
		}
	}
	return ListPage{Items: items, Page: 1, PerPage: perPage, Total: len(items)}, nil
}

// Get 返回文件元信息与可播放直链（raw_url）。
func (c *Client) Get(ctx context.Context, rawPath string) (Item, error) {
	clean, err := CleanPath(rawPath)
	if err != nil {
		return Item{}, err
	}
	if cached, ok := c.cachedGet(clean); ok {
		return cached, nil
	}
	var data struct {
		Name     string `json:"name"`
		IsDir    bool   `json:"is_dir"`
		Size     int64  `json:"size"`
		Modified string `json:"modified"`
		Type     int    `json:"type"`
		RawURL   string `json:"raw_url"`
	}
	if err := c.post(ctx, "/api/fs/get", map[string]any{"path": clean, "password": ""}, &data); err != nil {
		return Item{}, err
	}
	item := Item{
		Name:     data.Name,
		Path:     clean,
		IsDir:    data.IsDir,
		Size:     data.Size,
		Modified: data.Modified,
		Type:     data.Type,
		RawURL:   strings.TrimSpace(data.RawURL),
	}
	if item.Name == "" {
		item.Name = pathpkg.Base(clean)
	}
	c.cacheGet(clean, item)
	return item, nil
}

// CleanPath 规范化 OpenList 路径（要求绝对路径，去掉 . / ..）。
func CleanPath(raw string) (string, error) {
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return "/", nil
	}
	if !strings.HasPrefix(clean, "/") {
		clean = "/" + clean
	}
	if strings.ContainsAny(clean, "\x00\r\n") {
		return "", errors.New("asmrgay: invalid path")
	}
	return pathpkg.Clean(clean), nil
}

// --- wire types ---

type wireItem struct {
	Name     string `json:"name"`
	Parent   string `json:"parent"`
	IsDir    bool   `json:"is_dir"`
	Size     int64  `json:"size"`
	Modified string `json:"modified"`
	Type     int    `json:"type"`
}

type fsData struct {
	Content []wireItem `json:"content"`
	Total   int        `json:"total"`
}

func (w wireItem) toItem(dir string) Item {
	return Item{
		Name:     w.Name,
		Path:     pathpkg.Join(dir, w.Name),
		IsDir:    w.IsDir,
		Size:     w.Size,
		Modified: w.Modified,
		Type:     w.Type,
	}
}

func (w wireItem) toSearchItem() Item {
	parent := w.Parent
	if parent == "" {
		parent = "/"
	}
	return Item{
		Name:     w.Name,
		Path:     pathpkg.Join(parent, w.Name),
		IsDir:    w.IsDir,
		Size:     w.Size,
		Modified: w.Modified,
		Type:     w.Type,
	}
}

// --- API transport with mirror failover ---

type apiStatusError struct {
	status int
	body   string
}

func (e *apiStatusError) Error() string {
	return fmt.Sprintf("asmrgay: upstream status %d %s", e.status, e.body)
}

func (c *Client) post(ctx context.Context, api string, payload, out any) error {
	c.mu.Lock()
	start := c.current
	c.mu.Unlock()

	var lastErr error
	for i := 0; i < len(c.bases); i++ {
		idx := (start + i) % len(c.bases)
		err := c.postOne(ctx, c.bases[idx]+api, payload, out)
		if err == nil {
			c.mu.Lock()
			c.current = idx
			c.mu.Unlock()
			return nil
		}
		lastErr = err
		if ctx.Err() != nil || !retryable(err) {
			return err
		}
	}
	return lastErr
}

func (c *Client) postOne(ctx context.Context, endpoint string, payload, out any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)

	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONBytes))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		snippet := strings.TrimSpace(string(raw))
		if len(snippet) > 200 {
			snippet = snippet[:200]
		}
		return &apiStatusError{status: resp.StatusCode, body: snippet}
	}
	var env struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("asmrgay: decode %s: %w", endpoint, err)
	}
	if env.Code != http.StatusOK {
		return fmt.Errorf("asmrgay: %s: %s", endpoint, strings.TrimSpace(env.Message))
	}
	if out != nil && len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return fmt.Errorf("asmrgay: decode data %s: %w", endpoint, err)
		}
	}
	return nil
}

// retryable 只切换镜像于网络错误和网关类状态码；业务错误（如路径不存在）直接返回。
func retryable(err error) bool {
	var statusErr *apiStatusError
	if errors.As(err, &statusErr) {
		switch statusErr.status {
		case http.StatusForbidden, http.StatusTooManyRequests, http.StatusInternalServerError,
			http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		}
		return false
	}
	var urlErr *url.Error
	return errors.As(err, &urlErr)
}

func normalizePage(page, perPage int) (int, int) {
	if page < 1 {
		page = 1
	}
	if perPage <= 0 || perPage > 100 {
		perPage = 30
	}
	return page, perPage
}

func (c *Client) cachedList(key string) (ListPage, bool) {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	entry, ok := c.lists[key]
	if !ok || time.Since(entry.at) > listCacheTTL {
		return ListPage{}, false
	}
	page := entry.page
	page.Items = append([]Item(nil), page.Items...)
	return page, true
}

func (c *Client) cacheList(key string, page ListPage) {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	if len(c.lists) > 256 {
		c.lists = make(map[string]listEntry)
	}
	c.lists[key] = listEntry{at: time.Now(), page: page}
}

func (c *Client) cachedGet(path string) (Item, bool) {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	entry, ok := c.gets[path]
	if !ok || time.Since(entry.at) > getCacheTTL {
		return Item{}, false
	}
	return entry.item, true
}

func (c *Client) cacheGet(path string, item Item) {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	if len(c.gets) > 256 {
		c.gets = make(map[string]getEntry)
	}
	c.gets[path] = getEntry{at: time.Now(), item: item}
}
