package asmr

import (
	"context"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	pathpkg "path"
	"regexp"
	"strings"
)

// 文章正文里的播放器可能不是 abyssplayer 直链：部分文章（如日南系列）内嵌
// short.icu 之类的短链 iframe。短链可能与 abyssplayer 共用同一 slug，也可能
// 通过 JS/meta 跳转或嵌套 iframe 落到播放器，需要服务端逐层展开。

const (
	maxEmbedDepth    = 3
	maxEmbedHops     = 10
	maxIframeTargets = 6
)

var (
	iframeSrcRe     = regexp.MustCompile(`(?i)<iframe[^>]*\bsrc\s*=\s*["']([^"']+)["']`)
	directMediaRe   = regexp.MustCompile(`(?i)(?:https?:)?//[^\s"'<>\\]+?\.(?:mp4|m3u8)(?:\?[^\s"'<>\\]*)?`)
	relativeMediaRe = regexp.MustCompile(`(?i)["']((?:/|\./|\.\./)[^"'<>\s\\]+?\.(?:mp4|m3u8)(?:\?[^"'<>\s\\]*)?)["']`)
	redirectRe      = regexp.MustCompile(`(?i)(?:window\.|document\.|self\.)?location(?:\.href)?\s*=\s*["']([^"']+)["']|location\.(?:replace|assign)\(\s*["']([^"']+)["']\s*\)`)
	metaRefreshRe   = regexp.MustCompile(`(?i)<meta[^>]+http-equiv\s*=\s*["']?refresh["']?[^>]*content\s*=\s*["']([^"']+)["']`)
	abyssSlugRe     = regexp.MustCompile(`^[A-Za-z0-9_-]{4,64}$`)
	pageEscapes     = strings.NewReplacer(
		`\/`, "/",
		`\u0026`, "&",
		`\u002F`, "/", `\u002f`, "/",
		`\u003D`, "=", `\u003d`, "=",
		`\u003F`, "?", `\u003f`, "?",
		`\u003A`, ":", `\u003a`, ":",
	)
)

// 与 abyssplayer 共用 slug 的短链域名：优先直连播放器，避免依赖可能失效的
// 短链域名（short.icu 已无法解析）。
var shortEmbedHosts = []string{"short.icu"}

// EmbedURLFromContent 优先取正文里的 abyssplayer 地址；没有时取第一个
// iframe 的 src（含 short.icu 等短链），避免广告等无关 iframe 抢先生效。
func EmbedURLFromContent(content string) string {
	if player := PlayerURLFromContent(content); player != "" {
		return player
	}
	for _, src := range iframeSrcsFromContent(content) {
		if u, err := url.Parse(src); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
			return src
		}
	}
	return ""
}

func iframeSrcsFromContent(content string) []string {
	matches := iframeSrcRe.FindAllStringSubmatch(content, maxIframeTargets)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		src := html.UnescapeString(strings.TrimSpace(m[1]))
		if strings.HasPrefix(src, "//") {
			src = "https:" + src
		}
		if src != "" {
			out = append(out, src)
		}
	}
	return out
}

// streamsForEmbed 把 iframe 地址解析为可播放源：直连播放器直接解析，
// 短链先按 slug 尝试播放器直链，再跟随跳转/嵌套 iframe，最后找直链媒体。
func (c *Client) streamsForEmbed(ctx context.Context, embed, referer string) ([]Stream, error) {
	walk := &embedWalk{seen: make(map[string]bool)}
	streams, err := c.resolveEmbed(ctx, embed, referer, walk, 0)
	if err != nil {
		return nil, err
	}
	c.cacheStreams(embed, streams)
	return streams, nil
}

type embedWalk struct {
	seen map[string]bool
	hops int
}

func (c *Client) resolveEmbed(ctx context.Context, embed, referer string, walk *embedWalk, depth int) ([]Stream, error) {
	embed = strings.TrimSpace(embed)
	if strings.HasPrefix(embed, "//") {
		embed = "https:" + embed
	}
	eu, err := url.Parse(embed)
	if err != nil || (eu.Scheme != "http" && eu.Scheme != "https") || eu.Host == "" {
		return nil, fmt.Errorf("asmr: invalid embed url: %s", embed)
	}
	if depth > maxEmbedDepth {
		return nil, fmt.Errorf("asmr: embed too deep: %s", embed)
	}
	if walk.seen[embed] {
		return nil, fmt.Errorf("asmr: embed loop at %s", embed)
	}
	walk.seen[embed] = true

	if hostSuffix(eu.Hostname(), "abyssplayer.com") {
		return c.ResolveStreams(ctx, embed)
	}
	if !publicHost(eu.Hostname()) {
		return nil, fmt.Errorf("asmr: embed host not allowed: %s", embed)
	}
	if streams, ok := c.cachedStreams(embed); ok {
		return streams, nil
	}

	if candidate := shortLinkCandidate(embed); candidate != "" && !walk.seen[candidate] {
		walk.seen[candidate] = true
		walk.hops++
		if streams, err := c.ResolveStreams(ctx, candidate); err == nil && len(streams) > 0 {
			c.cacheStreams(embed, streams)
			return streams, nil
		}
	}

	walk.hops++
	if walk.hops > maxEmbedHops {
		return nil, fmt.Errorf("asmr: too many embed hops")
	}
	body, final, err := c.getFollowing(ctx, embed, referer)
	if err != nil {
		if candidate := slugCandidate(embed); candidate != "" && !walk.seen[candidate] {
			walk.seen[candidate] = true
			if streams, serr := c.ResolveStreams(ctx, candidate); serr == nil && len(streams) > 0 {
				c.cacheStreams(embed, streams)
				return streams, nil
			}
		}
		return nil, err
	}
	page := unescapePage(string(body))

	if fu, perr := url.Parse(final); perr == nil && hostSuffix(fu.Hostname(), "abyssplayer.com") {
		if streams, perr := parsePlayerPage(body, final); perr == nil && len(streams) > 0 {
			c.cacheStreams(embed, streams)
			return streams, nil
		}
	}
	if player := extractPlayerURL(final, page); player != "" && !walk.seen[player] {
		if streams, perr := c.ResolveStreams(ctx, player); perr == nil && len(streams) > 0 {
			c.cacheStreams(embed, streams)
			return streams, nil
		}
	}
	if depth < maxEmbedDepth {
		targets := redirectTargets(final, page)
		targets = append(targets, iframeTargets(final, page)...)
		for _, target := range targets {
			if target == "" || target == embed || walk.seen[target] {
				continue
			}
			if streams, terr := c.resolveEmbed(ctx, target, final, walk, depth+1); terr == nil && len(streams) > 0 {
				c.cacheStreams(embed, streams)
				return streams, nil
			}
		}
	}
	if stream := extractDirectStream(final, page, final); stream != nil {
		c.cacheStreams(embed, []Stream{*stream})
		return []Stream{*stream}, nil
	}
	return nil, fmt.Errorf("asmr: no playable source in %s", embed)
}

// shortLinkCandidate 把已知短链域名上的 slug 映射为 abyssplayer 播放器地址。
func shortLinkCandidate(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	known := false
	for _, host := range shortEmbedHosts {
		if hostSuffix(u.Hostname(), host) {
			known = true
			break
		}
	}
	if !known {
		return ""
	}
	return abyssCandidateForSlug(u)
}

// slugCandidate 在任意域名上按 slug 猜播放器地址，仅用于短链请求失败时兜底。
func slugCandidate(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return abyssCandidateForSlug(u)
}

func abyssCandidateForSlug(u *url.URL) string {
	slug := pathpkg.Base(strings.TrimRight(u.Path, "/"))
	if slug == "." || slug == "/" || !abyssSlugRe.MatchString(slug) {
		return ""
	}
	return "https://player.abyssplayer.com/" + slug
}

// extractPlayerURL 在跳转后的页面中查找 abyssplayer 播放器地址。
// 页面可能把 URL 写成 JSON 转义形式（"https:\/\/..."）。
func extractPlayerURL(finalURL, body string) string {
	if match := playerURLRe.FindString(finalURL); match != "" {
		return normalizePlayerURL(match)
	}
	if match := playerURLRe.FindString(unescapePage(body)); match != "" {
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

func unescapePage(text string) string {
	return pageEscapes.Replace(text)
}

// redirectTargets 提取页面里的 JS 跳转与 meta refresh 目标（已解析为绝对地址）。
func redirectTargets(finalURL, page string) []string {
	var out []string
	seen := make(map[string]bool)
	add := func(raw string) {
		target := resolveReference(finalURL, raw)
		if target == "" || seen[target] {
			return
		}
		if u, err := url.Parse(target); err != nil || !publicHost(u.Hostname()) {
			return
		}
		seen[target] = true
		out = append(out, target)
	}
	for _, m := range redirectRe.FindAllStringSubmatch(page, 4) {
		raw := m[1]
		if raw == "" {
			raw = m[2]
		}
		add(raw)
	}
	for _, m := range metaRefreshRe.FindAllStringSubmatch(page, 2) {
		content := m[1]
		if i := strings.Index(strings.ToLower(content), "url="); i >= 0 {
			add(strings.Trim(strings.TrimSpace(content[i+4:]), `"'`))
		}
	}
	return out
}

func iframeTargets(finalURL, page string) []string {
	srcs := iframeSrcsFromContent(page)
	out := make([]string, 0, len(srcs))
	for _, src := range srcs {
		if target := resolveReference(finalURL, src); target != "" {
			out = append(out, target)
		}
	}
	return out
}

// resolveReference 把页面里的相对/协议相对地址解析为绝对 HTTP(S) 地址。
func resolveReference(base, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	if strings.HasPrefix(ref, "//") {
		ref = "https:" + ref
	}
	bu, err := url.Parse(base)
	if err != nil {
		return ""
	}
	ru, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	abs := bu.ResolveReference(ru)
	if (abs.Scheme != "http" && abs.Scheme != "https") || abs.Host == "" {
		return ""
	}
	return abs.String()
}

// extractDirectStream 兜底：短链最终落到 mp4/m3u8 直链时直接作为播放源。
func extractDirectStream(finalURL, body, referer string) *Stream {
	candidates := []string{finalURL}
	candidates = append(candidates, directMediaRe.FindAllString(body, 4)...)
	for _, m := range relativeMediaRe.FindAllStringSubmatch(body, 4) {
		candidates = append(candidates, m[1])
	}
	for _, raw := range candidates {
		raw = resolveReference(finalURL, html.UnescapeString(raw))
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil {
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