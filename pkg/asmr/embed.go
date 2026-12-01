package asmr

import (
	"context"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// 文章正文里的播放器可能不是 abyssplayer 直链：部分文章（如日南系列）内嵌
// short.icu 之类的短链 iframe，需服务端跟随跳转后再找真正的播放器地址。

var (
	iframeSrcRe   = regexp.MustCompile(`(?i)<iframe[^>]*\bsrc\s*=\s*["']([^"']+)["']`)
	directMediaRe = regexp.MustCompile(`(?i)(?:https?:)?//[^\s"'<>\\]+?\.(?:mp4|m3u8)(?:\?[^\s"'<>\\]*)?`)
)

// EmbedURLFromContent 优先取正文里的 abyssplayer 地址；没有时取第一个
// iframe 的 src（含 short.icu 等短链），避免广告等无关 iframe 抢先生效。
func EmbedURLFromContent(content string) string {
	if player := PlayerURLFromContent(content); player != "" {
		return player
	}
	if m := iframeSrcRe.FindStringSubmatch(content); len(m) == 2 {
		src := html.UnescapeString(strings.TrimSpace(m[1]))
		if strings.HasPrefix(src, "//") {
			src = "https:" + src
		}
		if u, err := url.Parse(src); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
			return src
		}
	}
	return ""
}

// streamsForEmbed 把 iframe 地址解析为可播放源：直连播放器直接解析，
// 短链先跟随跳转，再从最终页面/跳转目标中找播放器或直链媒体。
func (c *Client) streamsForEmbed(ctx context.Context, embed, referer string) ([]Stream, error) {
	eu, err := url.Parse(embed)
	if err != nil || (eu.Scheme != "http" && eu.Scheme != "https") || eu.Host == "" {
		return nil, fmt.Errorf("asmr: invalid embed url: %s", embed)
	}
	if hostSuffix(eu.Hostname(), "abyssplayer.com") {
		return c.ResolveStreams(ctx, embed)
	}
	if !publicHost(eu.Hostname()) {
		return nil, fmt.Errorf("asmr: embed host not allowed: %s", embed)
	}
	if streams, ok := c.cachedStreams(embed); ok {
		return streams, nil
	}

	body, final, err := c.getFollowing(ctx, embed, referer)
	if err != nil {
		return nil, err
	}
	if fu, perr := url.Parse(final); perr == nil && hostSuffix(fu.Hostname(), "abyssplayer.com") {
		streams, perr := parsePlayerPage(body, final)
		if perr == nil {
			c.cacheStreams(embed, streams)
			return streams, nil
		}
	}
	if player := extractPlayerURL(final, string(body)); player != "" {
		streams, perr := c.ResolveStreams(ctx, player)
		if perr == nil {
			c.cacheStreams(embed, streams)
			return streams, nil
		}
	}
	if stream := extractDirectStream(final, string(body), referer); stream != nil {
		c.cacheStreams(embed, []Stream{*stream})
		return []Stream{*stream}, nil
	}
	return nil, fmt.Errorf("asmr: no playable source in %s", embed)
}

// extractPlayerURL 在跳转后的页面中查找 abyssplayer 播放器地址。
// 页面可能把 URL 写成 JSON 转义形式（"https:\/\/..."）。
func extractPlayerURL(finalURL, body string) string {
	if match := playerURLRe.FindString(finalURL); match != "" {
		return normalizePlayerURL(match)
	}
	unescaped := strings.ReplaceAll(body, `\/`, "/")
	if match := playerURLRe.FindString(unescaped); match != "" {
		return normalizePlayerURL(match)
	}
	return ""
}

func normalizePlayerURL(match string) string {
	if strings.HasPrefix(match, "//") {
		return "https:" + match
	}
	return match
}

// extractDirectStream 兜底：短链最终落到 mp4/m3u8 直链时直接作为播放源。
func extractDirectStream(finalURL, body, referer string) *Stream {
	candidates := []string{finalURL}
	candidates = append(candidates, directMediaRe.FindAllString(body, 4)...)
	for _, raw := range candidates {
		raw = strings.TrimSpace(raw)
		if strings.HasPrefix(raw, "//") {
			raw = "https:" + raw
		}
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			continue
		}
		lower := strings.ToLower(u.Path)
		format := ""
		switch {
		case strings.HasSuffix(lower, ".m3u8"):
			format = "hls"
		case strings.HasSuffix(lower, ".mp4"):
			format = "mp4"
		}
		if format == "" {
			continue
		}
		return &Stream{URL: raw, Referer: referer, Format: format}
	}
	return nil
}

// getFollowing 请求短链并跟随跳转，返回最终页面内容与最终 URL。
func (c *Client) getFollowing(ctx context.Context, raw, referer string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	final := raw
	if resp.Request != nil && resp.Request.URL != nil {
		final = resp.Request.URL.String()
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, final, fmt.Errorf("asmr: %s: HTTP %d", raw, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPlayerBytes))
	if err != nil {
		return nil, final, err
	}
	return body, final, nil
}

// publicHost 拒绝内网/回环地址，避免文章内容把服务端请求引向内网。
func publicHost(host string) bool {
	host = strings.TrimSpace(host)
	if host == "" || strings.EqualFold(host, "localhost") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified())
	}
	return true
}
