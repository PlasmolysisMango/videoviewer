package av

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/PuerkitoBio/goquery"
)

// defaultJavggBase 是 JavGG 主站。站点为 WordPress（Dooplay 主题），
// 同一番号的普通版与 LTX 无码版是两篇独立文章（slug 后缀 -reduce-mosaic-ltx）。
const defaultJavggBase = "https://javgg.net"

// javggAbjavBase 是 abjav.xyz 播放器站点基地址：详情页嵌入 /e/{filecode}，
// 其 POST /api/stream 返回带 token 的 HLS 主播放列表（token 绑定请求方出口 IP）。
const javggAbjavBase = "https://abjav.xyz"

// JavggSource 是 JavGG 数据源实现，主要提供 LTX 无码片源。
// 站点本身不受 Cloudflare 质询，但媒体 CDN 需要带 token 的地址，故每次解析
// 都从 abjav 的 /api/stream 现场获取。
type JavggSource struct {
	http      *HTTPClient
	base      string // 如 https://javgg.net
	abjavBase string // 测试可指向 stub
	abjavHost string // 允许的 abjav 主机后缀，测试可指向 127.0.0.1
}

// NewJavggSource 构造 JavGG 源，base 为空时使用默认站点。
func NewJavggSource(hc *HTTPClient, base string) *JavggSource {
	if strings.TrimSpace(base) == "" {
		base = defaultJavggBase
	}
	return &JavggSource{
		http:      hc,
		base:      strings.TrimRight(base, "/"),
		abjavBase: javggAbjavBase,
		abjavHost: "abjav.xyz",
	}
}

// Name 实现 Source。
func (s *JavggSource) Name() string { return "javgg" }

// javggPost 是搜索结果中的一篇文章（普通版或 LTX 版）。
type javggPost struct {
	url   string
	title string
	ltx   bool
}

func (s *JavggSource) searchURL(keyword string, page int) string {
	if page > 1 {
		return fmt.Sprintf("%s/page/%d/?s=%s", s.base, page, url.QueryEscape(keyword))
	}
	return fmt.Sprintf("%s/?s=%s", s.base, url.QueryEscape(keyword))
}

func (s *JavggSource) latestURL(page int) string {
	if page > 1 {
		return fmt.Sprintf("%s/page/%d/", s.base, page)
	}
	return s.base + "/"
}

// Search 实现 Source：WordPress 搜索页 ?s={keyword}。
func (s *JavggSource) Search(ctx context.Context, q Query) ([]Video, error) {
	q = q.normalized()
	kw := strings.TrimSpace(q.Keyword)
	if kw == "" {
		return nil, fmt.Errorf("javgg search: empty keyword")
	}
	body, err := s.http.GetWithRetry(ctx, s.searchURL(kw, q.Page), s.base+"/", 2)
	if err != nil {
		return nil, err
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	return applyLimit(javggSearchVideos(doc, s.base), q.Limit), nil
}

// LTX 实现 LTXProvider：用站内搜索枚举 LTX 文章（slug/标题含 LTX 标记），
// 按番号去重后返回；同一番号的普通版文章会被过滤掉。
func (s *JavggSource) LTX(ctx context.Context, q Query) ([]Video, error) {
	q = q.normalized()
	body, err := s.http.GetWithRetry(ctx, s.searchURL("ltx", q.Page), s.base+"/", 2)
	if err != nil {
		return nil, err
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	var (
		videos []Video
		seen   = map[string]bool{}
	)
	for _, it := range javggParseItems(doc, s.base) {
		if !it.post.ltx {
			continue
		}
		code := javggPostCode(it.post)
		if code == "" || seen[code] {
			continue
		}
		seen[code] = true
		videos = append(videos, Video{
			Code:      code,
			Title:     stripCodeFromTitle(it.post.title, code),
			CoverURL:  it.cover,
			DetailURL: it.post.url,
			Source:    s.Name(),
		})
	}
	return applyLimit(videos, q.Limit), nil
}

// Latest 实现 Source：首页“New JAV”区块（article.item）。
func (s *JavggSource) Latest(ctx context.Context, q Query) ([]Video, error) {
	q = q.normalized()
	body, err := s.http.GetWithRetry(ctx, s.latestURL(q.Page), s.base+"/", 2)
	if err != nil {
		return nil, err
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	return applyLimit(javggLatestVideos(doc, s.base), q.Limit), nil
}

// Detail 实现 Source：优先普通版文章，解析 og:title/og:image 与演员/标签。
func (s *JavggSource) Detail(ctx context.Context, code string) (*Video, error) {
	code = normalizeCode(code)
	posts, err := s.findPosts(ctx, code)
	if err != nil {
		return nil, err
	}
	var lastErr error
	for _, p := range posts {
		body, err := s.http.GetWithRetry(ctx, p.url, s.base+"/", 2)
		if err != nil {
			lastErr = err
			continue
		}
		html := string(body)
		v := &Video{Code: code, Source: s.Name(), DetailURL: p.url}
		if t := ogTitle(html); t != "" {
			if c := ExtractCode(t); c != "" {
				v.Code = c
			}
			v.Title = stripCodeFromTitle(t, v.Code)
		}
		v.CoverURL = ogImage(html)
		if doc, err := goquery.NewDocumentFromReader(strings.NewReader(html)); err == nil {
			// 演员/分类只取信息栏（页面侧栏另有大量无关 /star/、/tag/ 链接）。
			v.Actresses = collectTexts(doc, ".jav-cast-row a[href*='/star/']")
			if len(v.Actresses) == 0 {
				v.Actresses = collectTexts(doc, "a[href*='/star/']")
			}
			v.Tags = collectTexts(doc, ".jav-cat-row a")
			if len(v.Tags) == 0 {
				v.Tags = collectTexts(doc, "a[href*='/genre/'], a[href*='/tag/']")
			}
		}
		return v, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("%w: %s", ErrNotFound, code)
}

// Probe 轻量探测变体：搜索该番号，按文章标题/slug 归纳普通版与 LTX 版。
func (s *JavggSource) Probe(ctx context.Context, code string) (*ProbeResult, error) {
	code = normalizeCode(code)
	posts, err := s.searchPosts(ctx, code)
	if err != nil {
		return nil, err
	}
	if len(posts) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, code)
	}
	var hasLTX, hasNormal bool
	for _, p := range posts {
		if p.ltx {
			hasLTX = true
		} else {
			hasNormal = true
		}
	}
	variants := make([]VariantInfo, 0, 2)
	if hasLTX {
		variants = append(variants, VariantInfo{Kind: "ltx", Label: variantLabel("ltx"), Available: true})
	}
	if hasNormal {
		variants = append(variants, VariantInfo{Kind: "normal", Label: variantLabel("normal"), Available: true})
	}
	if len(variants) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, code)
	}
	sortVariants(variants)
	return &ProbeResult{Code: code, Source: s.Name(), Variants: variants}, nil
}

// ResolveVariant 解析指定变体的播放流（按需加载）。
func (s *JavggSource) ResolveVariant(ctx context.Context, code, variant string) ([]Stream, error) {
	code = normalizeCode(code)
	switch variant {
	case "", "ltx", "normal":
	default:
		return nil, fmt.Errorf("%w: javgg variant %q", ErrNotFound, variant)
	}
	posts, err := s.findPosts(ctx, code)
	if err != nil {
		return nil, err
	}
	target := javggPickPost(posts, variant)
	if target == nil {
		return nil, fmt.Errorf("%w: no %s variant for %s", ErrNotFound, variant, code)
	}
	return s.resolvePost(ctx, *target)
}

// Resolve 实现 Source：聚合普通版与 LTX 版文章的可播放流（按 URL 去重）。
func (s *JavggSource) Resolve(ctx context.Context, code string) ([]Stream, error) {
	code = normalizeCode(code)
	posts, err := s.findPosts(ctx, code)
	if err != nil {
		return nil, err
	}
	var (
		all     []Stream
		seen    = map[string]bool{}
		lastErr error
	)
	for _, p := range posts {
		streams, err := s.resolvePost(ctx, p)
		if err != nil {
			lastErr = err
			continue
		}
		for _, st := range streams {
			if st.URL == "" || seen[st.URL] {
				continue
			}
			seen[st.URL] = true
			all = append(all, st)
		}
	}
	if len(all) > 0 {
		return all, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, ErrNoStream
}

// searchPosts 搜索番号并返回匹配同番号的文章（普通版 + LTX 版）。
func (s *JavggSource) searchPosts(ctx context.Context, code string) ([]javggPost, error) {
	body, err := s.http.GetWithRetry(ctx, s.searchURL(code, 1), s.base+"/", 2)
	if err != nil {
		return nil, err
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	var out []javggPost
	for _, it := range javggParseItems(doc, s.base) {
		if sameCode(normalizeCode(javggPostCode(it.post)), code) {
			out = append(out, it.post)
		}
	}
	return out, nil
}

// findPosts 在搜索无命中时回退到按 slug 直接构造文章地址，交给详情页确认存在性。
func (s *JavggSource) findPosts(ctx context.Context, code string) ([]javggPost, error) {
	posts, err := s.searchPosts(ctx, code)
	if err != nil {
		return nil, err
	}
	if len(posts) > 0 {
		return posts, nil
	}
	base := strings.ToLower(code)
	return []javggPost{
		{url: fmt.Sprintf("%s/jav/%s/", s.base, base), title: base},
		{url: fmt.Sprintf("%s/jav/%s-reduce-mosaic-ltx/", s.base, base), title: base + " Reduce Mosaic LTX", ltx: true},
	}, nil
}

// javggPickPost 按变体选择文章；variant 为空时优先 LTX（用户的核心需求）。
func javggPickPost(posts []javggPost, variant string) *javggPost {
	var normal, ltx *javggPost
	for i := range posts {
		if posts[i].ltx {
			if ltx == nil {
				ltx = &posts[i]
			}
		} else if normal == nil {
			normal = &posts[i]
		}
	}
	switch variant {
	case "ltx":
		return ltx
	case "normal":
		return normal
	}
	if ltx != nil {
		return ltx
	}
	return normal
}

// resolvePost 抓取文章页并解析其中可播放的嵌入播放器。
func (s *JavggSource) resolvePost(ctx context.Context, p javggPost) ([]Stream, error) {
	body, err := s.http.GetWithRetry(ctx, p.url, s.base+"/", 2)
	if err != nil {
		return nil, err
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	var lastErr error
	for _, embed := range javggIframes(doc) {
		u, err := url.Parse(embed)
		if err != nil {
			continue
		}
		if !hostHasSuffix(u.Hostname(), s.abjavHost) {
			continue
		}
		streams, err := s.resolveAbjav(ctx, embed)
		if err != nil {
			lastErr = err
			continue
		}
		for i := range streams {
			streams[i].Source = s.Name()
			streams[i].Format = "hls"
			streams[i].LTX = p.ltx
			streams[i].Uncensored = p.ltx
		}
		return streams, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("%w: no abjav embed in %s", ErrNoStream, p.url)
}

// resolveAbjav 通过 abjav.xyz 的 /api/stream 换取带 token 的 HLS 主播放列表。
// 嵌入页先 GET 一次以建立会话 Cookie（接口校验来源页），filecode 取自 /e/{code}。
func (s *JavggSource) resolveAbjav(ctx context.Context, embedURL string) ([]Stream, error) {
	if _, err := s.http.GetWithRetry(ctx, embedURL, s.base+"/", 1); err != nil {
		return nil, fmt.Errorf("javgg: abjav embed: %w", err)
	}
	filecode := lastPathSegment(embedURL)
	if filecode == "" {
		return nil, fmt.Errorf("javgg: abjav filecode missing in %s", embedURL)
	}
	payload, err := json.Marshal(map[string]any{
		"filecode": filecode,
		"device":   "web",
		"codecs":   []map[string]any{{"k": "h264", "ok": true, "hw": true}},
	})
	if err != nil {
		return nil, err
	}
	body, err := s.http.PostJSON(ctx, s.abjavBase+"/api/stream", map[string]string{
		"Referer":          embedURL,
		"Origin":           s.abjavBase,
		"X-Requested-With": "XMLHttpRequest",
	}, payload)
	if err != nil {
		return nil, fmt.Errorf("javgg: abjav api: %w", err)
	}
	var resp struct {
		StreamingURL string `json:"streaming_url"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("javgg: abjav response: %w", err)
	}
	if strings.TrimSpace(resp.StreamingURL) == "" {
		return nil, fmt.Errorf("%w: abjav returned empty streaming_url", ErrNoStream)
	}
	streams, err := FetchStreams(ctx, s.http, resp.StreamingURL, "")
	if err != nil {
		return nil, fmt.Errorf("javgg: fetch abjav playlist: %w", err)
	}
	return streams, nil
}

// javggSearchItem 是搜索结果页的一张卡片。
type javggSearchItem struct {
	post  javggPost
	cover string
}

// javggParseItems 解析搜索结果页（Dooplay 主题 div.result-item 卡片）。
func javggParseItems(doc *goquery.Document, base string) []javggSearchItem {
	var items []javggSearchItem
	seen := map[string]bool{}
	doc.Find("div.result-item").Each(func(_ int, item *goquery.Selection) {
		a := item.Find(".title a").First()
		href, _ := a.Attr("href")
		if href == "" {
			href, _ = item.Find("a[href*='/jav/']").First().Attr("href")
		}
		if href == "" || !strings.Contains(href, "/jav/") {
			return
		}
		href = javggAbsURL(base, href)
		if seen[href] {
			return
		}
		seen[href] = true
		title := strings.TrimSpace(a.Text())
		if title == "" {
			title, _ = item.Find("img").First().Attr("alt")
		}
		items = append(items, javggSearchItem{
			post: javggPost{
				url:   href,
				title: title,
				ltx:   javggIsLTX(lastPathSegment(href), title),
			},
			cover: firstAttr(item, ".image img", "src"),
		})
	})
	return items
}

// javggSearchVideos 把搜索结果解析为 Video 列表。
func javggSearchVideos(doc *goquery.Document, base string) []Video {
	var videos []Video
	for _, it := range javggParseItems(doc, base) {
		code := javggPostCode(it.post)
		videos = append(videos, Video{
			Code:      code,
			Title:     stripCodeFromTitle(it.post.title, code),
			CoverURL:  it.cover,
			DetailURL: it.post.url,
			Source:    "javgg",
		})
	}
	return videos
}

// javggLatestVideos 解析首页 article.item 卡片（h3 链接为番号，data-src 为封面）。
func javggLatestVideos(doc *goquery.Document, base string) []Video {
	var videos []Video
	seen := map[string]bool{}
	doc.Find("article.item").Each(func(_ int, item *goquery.Selection) {
		a := item.Find("h3 a").First()
		href, _ := a.Attr("href")
		if href == "" || !strings.Contains(href, "/jav/") {
			return
		}
		href = javggAbsURL(base, href)
		code := normalizeCode(ExtractCode(a.Text()))
		if code == "" {
			code = normalizeCode(ExtractCode(lastPathSegment(href)))
		}
		if code == "" || seen[code] {
			return
		}
		seen[code] = true
		img := pickImgSrc(item.Find("img").First())
		videos = append(videos, Video{
			Code:      code,
			Title:     strings.TrimSpace(item.Find(".titlecontent").First().Text()),
			CoverURL:  img,
			DetailURL: href,
			Source:    "javgg",
		})
	})
	return videos
}

// javggPostCode 取文章番号：优先标题，其次 slug。
func javggPostCode(p javggPost) string {
	if c := ExtractCode(p.title); c != "" {
		return normalizeCode(c)
	}
	return normalizeCode(ExtractCode(lastPathSegment(p.url)))
}

// javggIsLTX 判断文章是否 LTX 无码版（slug 含 reduce-mosaic / 标题含 LTX 标记）。
func javggIsLTX(slug, title string) bool {
	s := strings.ToLower(slug)
	if strings.Contains(s, "reduce-mosaic") || strings.HasSuffix(s, "-ltx") {
		return true
	}
	t := strings.ToLower(title)
	return strings.Contains(t, "reduce mosaic") || strings.Contains(t, "[ltx]") || strings.Contains(t, "decensored")
}

// javggIframes 提取文章页的播放器 iframe 地址（去重，保持页面顺序）。
func javggIframes(doc *goquery.Document) []string {
	var out []string
	seen := map[string]bool{}
	doc.Find("iframe").Each(func(_ int, sel *goquery.Selection) {
		src, _ := sel.Attr("src")
		if src == "" {
			src, _ = sel.Attr("data-src")
		}
		src = strings.TrimSpace(src)
		if !strings.HasPrefix(src, "http://") && !strings.HasPrefix(src, "https://") {
			return
		}
		if seen[src] {
			return
		}
		seen[src] = true
		out = append(out, src)
	})
	return out
}

func javggAbsURL(base, href string) string {
	if strings.HasPrefix(href, "http://") || strings.HasPrefix(href, "https://") {
		return href
	}
	if strings.HasPrefix(href, "/") {
		return strings.TrimRight(base, "/") + href
	}
	return strings.TrimRight(base, "/") + "/" + href
}

// hostHasSuffix 报告主机是否等于 suffix 或以 "."+suffix 结尾。
func hostHasSuffix(host, suffix string) bool {
	host = strings.ToLower(host)
	suffix = strings.ToLower(suffix)
	return host == suffix || strings.HasSuffix(host, "."+suffix)
}

var _ Source = (*JavggSource)(nil)
var _ Prober = (*JavggSource)(nil)
var _ VariantResolver = (*JavggSource)(nil)
var _ LTXProvider = (*JavggSource)(nil)
