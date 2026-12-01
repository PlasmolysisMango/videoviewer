// Package asmr integrates the asmr1.cc WordPress site (categories/tags/feed/
// article) and resolves its abyssplayer.com embeds into playable MP4 streams.
package asmr

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	DefaultBaseURL = "https://www.asmr1.cc"

	userAgent      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0.0.0 Safari/537.36"
	maxJSONBytes   = 4 << 20
	maxPlayerBytes = 2 << 20
	feedPageSize   = 20
)

// Options configures a Client.
type Options struct {
	BaseURL string
	Proxy   string
	Timeout time.Duration
	// Transport is a trusted override; proxy settings belong to the injected transport.
	Transport http.RoundTripper
}

type Client struct {
	http  *http.Client // JSON/HTML requests, bounded timeout
	media *http.Client // stream relay: no overall timeout (large MP4 bodies)
	base  string

	mu     sync.Mutex
	cats   []Category
	catsAt time.Time

	streamMu    sync.Mutex
	streamCache map[string]streamEntry
}

type streamEntry struct {
	at      time.Time
	streams []Stream
}

func New(opts Options) (*Client, error) {
	base := strings.TrimRight(strings.TrimSpace(opts.BaseURL), "/")
	if base == "" {
		base = DefaultBaseURL
	}
	if u, err := url.Parse(base); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("asmr: invalid base url: %s", base)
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

	mediaTransport := transport
	if t, ok := transport.(*http.Transport); ok {
		mediaTransport = t.Clone()
	}
	media := &http.Client{Transport: mediaTransport}
	// 短链/播放器解析会跟随跳转：逐跳校验目标，避免被引向内网。
	jsonClient := &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 6 {
				return fmt.Errorf("asmr: too many redirects")
			}
			if req.URL == nil || !publicHost(req.URL.Hostname()) {
				return fmt.Errorf("asmr: redirect to disallowed host")
			}
			return nil
		},
	}
	if jar, perr := cookiejar.New(nil); perr == nil {
		jsonClient.Jar = jar
	}

	return &Client{
		http:        jsonClient,
		media:       media,
		base:        base,
		streamCache: make(map[string]streamEntry),
	}, nil
}

func (c *Client) get(ctx context.Context, raw string, limit int64) ([]byte, http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json, text/html;q=0.9,*/*;q=0.8")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, resp.Header, fmt.Errorf("asmr: %s: HTTP %d %s", raw, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, resp.Header, err
	}
	return body, resp.Header, nil
}

func (c *Client) getJSON(ctx context.Context, raw string, out any) (http.Header, error) {
	body, header, err := c.get(ctx, raw, maxJSONBytes)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return nil, fmt.Errorf("asmr: decode %s: %w", raw, err)
	}
	return header, nil
}

// FetchMedia 转发上游媒体请求（带 Referer 与 Range），用于本机 MP4 中继。
// 仅允许 asmr 站点视频托管域名（*.sssrr.org）；重定向目标由 net/http 跟随。
func (c *Client) FetchMedia(ctx context.Context, raw, referer, rangeHdr string) (*http.Response, error) {
	pu, err := url.Parse(raw)
	if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || !hostSuffix(pu.Hostname(), "sssrr.org") {
		return nil, fmt.Errorf("asmr: media host not allowed: %s", raw)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	if referer != "" {
		// 上游对 Origin 头返回 404（CDN 按 Origin 判定非法来源），只带 Referer。
		req.Header.Set("Referer", referer)
	}
	if rangeHdr != "" {
		req.Header.Set("Range", rangeHdr)
	}
	resp, err := c.media.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		resp.Body.Close()
		return nil, fmt.Errorf("asmr: media %s: upstream status %s", raw, resp.Status)
	}
	return resp, nil
}

func (c *Client) cacheStreams(key string, streams []Stream) {
	c.streamMu.Lock()
	defer c.streamMu.Unlock()
	if c.streamCache == nil {
		c.streamCache = make(map[string]streamEntry)
	}
	if len(c.streamCache) > 256 {
		for k := range c.streamCache {
			delete(c.streamCache, k)
		}
	}
	c.streamCache[key] = streamEntry{at: time.Now(), streams: streams}
}

// cachedStreams 复用短时解析结果：CDN 域名可能轮换，过长缓存会保留失效地址。
func (c *Client) cachedStreams(key string) ([]Stream, bool) {
	c.streamMu.Lock()
	defer c.streamMu.Unlock()
	entry, ok := c.streamCache[key]
	if !ok || time.Since(entry.at) > 5*time.Minute {
		return nil, false
	}
	return entry.streams, true
}

func hostSuffix(host, suffix string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	return host == suffix || strings.HasSuffix(host, "."+suffix)
}
