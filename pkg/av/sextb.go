package av

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
)

// defaultSextbBase 是 sextb 主站。站点部署在 Cloudflare 托管质询之后：
// tls-client 指纹仍可能收到 403，需要注入浏览器导出的 cf_clearance
// （与出口 IP + UA 绑定，见 POST /api/av/cf-cookie）后才能正常抓取。
const defaultSextbBase = "https://sextb.net"

// sextbHitsTTL 是「番号 → 搜索结果」缓存的存活时间。
// Probe / ResolveVariant / Resolve 会复用同一份搜索结果，避免重复触发质询。
const sextbHitsTTL = 5 * time.Minute

// SextbSource 是 sextb.net 数据源实现。
// 变体体系：ltx（LTX Decensored，slug 以 -rm 结尾、标题含 [LTX]）与 normal（原片）。
type SextbSource struct {
	http *HTTPClient
	base string

	mu   sync.RWMutex
	hits map[string]sextbHitsEntry // 规范化番号 → 搜索结果
}

type sextbHitsEntry struct {
	hits []sextbHit
	at   time.Time
}

// sextbHit 是 /ajax/search 返回的单条命中。
type sextbHit struct {
	Code     string          `json:"code"` // 详情页 slug，如 "fns-278-rm"
	Name     string          `json:"name"`
	Poster   string          `json:"poster"`
	Runtimes json.RawMessage `json:"runtimes"` // 分钟数，字符串或数字
}

type sextbSearchResp struct {
	Hits       []sextbHit `json:"hits"`
	TotalPages int        `json:"totalPages"`
}

// NewSextbSource 构造 sextb 源；domain 支持裸域名或完整 URL，为空用默认站点。
func NewSextbSource(hc *HTTPClient, domain string) *SextbSource {
	base := defaultSextbBase
	if d := strings.TrimSpace(domain); d != "" {
		if strings.HasPrefix(d, "http://") || strings.HasPrefix(d, "https://") {
			base = strings.TrimRight(d, "/")
		} else {
			base = "https://" + strings.TrimRight(d, "/")
		}
	}
	return &SextbSource{http: hc, base: base, hits: map[string]sextbHitsEntry{}}
}

// Name 实现 Source。
func (s *SextbSource) Name() string { return "sextb" }

// Search 实现 Source：站内 AJAX 搜索（不经 Cloudflare 质询页，但接口同样受 CF 保护）。
func (s *SextbSource) Search(ctx context.Context, q Query) ([]Video, error) {
	q = q.normalized()
	kw := strings.TrimSpace(q.Keyword)
	if kw == "" {
		return nil, fmt.Errorf("sextb search: empty keyword")
	}
	hits, _, err := s.ajaxSearch(ctx, kw, q.Page)
	if err != nil {
		return nil, err
	}
	s.cacheHits(normalizeCode(kw), hits)
	videos := make([]Video, 0, len(hits))
	seen := map[string]bool{}
	for _, h := range hits {
		v, ok := s.hitToVideo(h)
		if !ok || seen[v.Code] {
			continue // 同一番号的 ltx/原片两卡在列表里只保留一条
		}
		seen[v.Code] = true
		videos = append(videos, v)
	}
	return applyLimit(videos, q.Limit), nil
}

// LTX 实现 LTXProvider：站内搜索 "ltx" 后只保留 LTX 命中（-rm slug /
// 标题含 [LTX]、Reducing Mosaic、Decensored），按番号去重。
func (s *SextbSource) LTX(ctx context.Context, q Query) ([]Video, error) {
	q = q.normalized()
	hits, _, err := s.ajaxSearch(ctx, "ltx", q.Page)
	if err != nil {
		return nil, err
	}
	videos := make([]Video, 0, len(hits))
	seen := map[string]bool{}
	for _, h := range hits {
		if !sextbIsLTX(h) {
			continue
		}
		v, ok := s.hitToVideo(h)
		if !ok || seen[v.Code] {
			continue
		}
		seen[v.Code] = true
		videos = append(videos, v)
	}
	return applyLimit(videos, q.Limit), nil
}

// Latest 实现 Source：/new-releases 列表（分页 /pg-N）。
func (s *SextbSource) Latest(ctx context.Context, q Query) ([]Video, error) {
	q = q.normalized()
	u := s.base + "/new-releases"
	if q.Page > 1 {
		u = fmt.Sprintf("%s/pg-%d", u, q.Page)
	}
	body, err := s.http.GetWithRetry(ctx, u, s.base+"/", 2)
	if err != nil {
		return nil, sextbChallengeErr(u, err)
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	videos := s.parseTrayItems(doc)
	return applyLimit(videos, q.Limit), nil
}

// Detail 实现 Source：解析 og 标签与分类/演员标签。
func (s *SextbSource) Detail(ctx context.Context, code string) (*Video, error) {
	code = normalizeCode(code)
	slug := s.pickHit(ctx, code, "").Code
	html, pageURL, err := s.fetchDetail(ctx, slug)
	if err != nil {
		return nil, err
	}
	title := ogTitle(html)
	v := &Video{
		Code:      code,
		Title:     stripCodeFromTitle(title, ExtractCode(title)),
		CoverURL:  absURL(s.base, ogImage(html)),
		DetailURL: pageURL,
		Source:    s.Name(),
	}
	if t := ExtractCode(title); t != "" {
		v.Code = t
	}
	if doc, derr := goquery.NewDocumentFromReader(strings.NewReader(html)); derr == nil {
		v.Actresses = collectTexts(doc, "a[href*='pornstar'], a[href*='actress']")
		v.Tags = collectTexts(doc, "a[href*='genre'], a[href*='tag']")
	}
	return v, nil
}

// Probe 实现 Prober：一次搜索结果归纳变体（-rm → ltx，其余 → normal）。
// 搜索失败/无命中时回退直接探测 /{code}-rm 与 /{code} 详情页是否存在。
func (s *SextbSource) Probe(ctx context.Context, code string) (*ProbeResult, error) {
	code = normalizeCode(code)
	hits, err := s.searchHits(ctx, code)
	if err != nil {
		return nil, err
	}
	matched := hitsForCode(hits, code)
	if len(matched) == 0 {
		// 冷缓存/搜索不可用：直接探测两种 slug。
		var perr error
		matched, perr = s.probeSlugs(ctx, code)
		if perr != nil {
			return nil, perr
		}
	}

	seen := map[string]bool{}
	variants := make([]VariantInfo, 0, 2)
	for _, h := range matched {
		kind := "normal"
		if sextbIsLTX(h) {
			kind = "ltx"
		}
		if seen[kind] {
			continue
		}
		seen[kind] = true
		variants = append(variants, VariantInfo{Kind: kind, Label: variantLabel(kind), Available: true})
	}
	if len(variants) == 0 {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, code)
	}
	sortVariants(variants)
	return &ProbeResult{Code: code, Source: s.Name(), Variants: variants}, nil
}

// Resolve 实现 Source：探测可用变体后逐变体解析（ltx 优先）并合并去重。
func (s *SextbSource) Resolve(ctx context.Context, code string) ([]Stream, error) {
	p, err := s.Probe(ctx, code)
	if err != nil {
		return nil, err
	}
	var (
		all     []Stream
		seen    = map[string]bool{}
		lastErr error
	)
	for _, v := range p.Variants {
		if !v.Available {
			continue
		}
		streams, rerr := s.ResolveVariant(ctx, code, v.Kind)
		if rerr != nil {
			lastErr = rerr
			continue
		}
		for _, st := range streams {
			if seen[st.URL] {
				continue
			}
			seen[st.URL] = true
			all = append(all, st)
		}
	}
	if len(all) == 0 {
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, ErrNoStream
	}
	return all, nil
}

// ResolveVariant 实现 VariantResolver：仅解析指定变体（ltx / normal）的直链 MP4。
func (s *SextbSource) ResolveVariant(ctx context.Context, code, variant string) ([]Stream, error) {
	code = normalizeCode(code)
	switch variant {
	case "", "ltx", "normal":
	default:
		return nil, fmt.Errorf("%w: variant %s", ErrNotImplemented, variant)
	}

	hit := s.pickHit(ctx, code, variant)
	isLTX := sextbIsLTX(hit)
	html, pageURL, err := s.fetchDetail(ctx, hit.Code)
	if err != nil {
		return nil, err
	}
	if sextbUpdatingLinks(html) {
		return nil, fmt.Errorf("%w: sextb still updating links for %s", ErrNoStream, code)
	}
	ctxData, ok := parseSextbPlayerContext(html)
	if !ok {
		return nil, fmt.Errorf("%w: player context not found on %s", ErrNoStream, pageURL)
	}
	if len(ctxData.servers) == 0 {
		return nil, fmt.Errorf("%w: no player servers for %s", ErrNoStream, code)
	}

	streams := make([]Stream, 0, 2)
	var playerErr error
	for _, srv := range orderSextbServers(ctxData.servers) {
		st, rerr := s.resolveServer(ctx, pageURL, ctxData, srv)
		if rerr != nil {
			var ch *HTTPError
			if errors.As(rerr, &ch) && (ch.Status == http.StatusForbidden || ch.Status == http.StatusServiceUnavailable) {
				playerErr = sextbChallengeErr(pageURL, rerr)
			} else {
				playerErr = rerr
			}
			continue
		}
		st.Source = s.Name()
		st.LTX = isLTX
		st.Format = "mp4"
		streams = append(streams, *st)
		if len(streams) >= 2 {
			break
		}
	}
	if len(streams) == 0 {
		if playerErr != nil {
			return nil, playerErr
		}
		return nil, ErrNoStream
	}
	return streams, nil
}

// ---- 搜索与缓存 ----

func (s *SextbSource) ajaxSearch(ctx context.Context, keyword string, page int) ([]sextbHit, int, error) {
	form := url.Values{"q": {keyword}, "page": {fmt.Sprint(page)}}
	body, err := s.http.PostForm(ctx, s.base+"/ajax/search", s.base+"/", form,
		map[string]string{"X-Requested-With": "XMLHttpRequest"})
	if err != nil {
		return nil, 0, sextbChallengeErr(s.base+"/ajax/search", err)
	}
	var resp sextbSearchResp
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, 0, fmt.Errorf("sextb search: decode json: %w", err)
	}
	return resp.Hits, resp.TotalPages, nil
}

// searchHits 返回指定番号的搜索结果（带 TTL 缓存）。
func (s *SextbSource) searchHits(ctx context.Context, code string) ([]sextbHit, error) {
	key := normalizeCode(code)
	s.mu.RLock()
	e, ok := s.hits[key]
	s.mu.RUnlock()
	if ok && time.Since(e.at) < sextbHitsTTL {
		return e.hits, nil
	}
	hits, _, err := s.ajaxSearch(ctx, key, 1)
	if err != nil {
		return nil, err
	}
	s.cacheHits(key, hits)
	return hits, nil
}

// cacheHits 按番号索引搜索结果（同一批命中可能被多个 key 复用）。
func (s *SextbSource) cacheHits(key string, hits []sextbHit) {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hits == nil {
		s.hits = map[string]sextbHitsEntry{}
	}
	s.hits[key] = sextbHitsEntry{hits: hits, at: now}
	for _, h := range hits {
		if c := hitCode(h); c != "" {
			s.hits[c] = sextbHitsEntry{hits: hits, at: now}
			s.hits[sextbSlugBase(h.Code)] = sextbHitsEntry{hits: hits, at: now}
		}
	}
}

func (s *SextbSource) hitToVideo(h sextbHit) (Video, bool) {
	slug := strings.TrimSpace(h.Code)
	if slug == "" {
		return Video{}, false
	}
	title := cleanText(h.Name)
	code := ExtractCode(title)
	if code == "" {
		code = strings.ToUpper(sextbSlugBase(slug))
	}
	v := Video{
		Code:      code,
		Title:     stripCodeFromTitle(title, code),
		CoverURL:  absURL(s.base, h.Poster),
		DetailURL: s.base + "/" + slug,
		Source:    s.Name(),
	}
	if mins := sextbRuntimeMinutes(h.Runtimes); mins > 0 {
		v.Duration = time.Duration(mins) * time.Minute
	}
	return v, true
}

func sextbRuntimeMinutes(raw json.RawMessage) int {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return 0
	}
	s = strings.Trim(s, `"`)
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	return n
}

// hitCode 返回命中对应的番号（标题优先，其次 slug）。
func hitCode(h sextbHit) string {
	if c := ExtractCode(h.Name); c != "" {
		return c
	}
	if base := sextbSlugBase(h.Code); base != "" {
		return strings.ToUpper(base)
	}
	return ""
}

// hitsForCode 过滤出属于指定番号的命中（容忍补零差异与 -rm 后缀）。
func hitsForCode(hits []sextbHit, code string) []sextbHit {
	var out []sextbHit
	for _, h := range hits {
		if sameCode(hitCode(h), code) || sameCode(strings.ToUpper(sextbSlugBase(h.Code)), code) {
			out = append(out, h)
		}
	}
	return out
}

func sextbSlugBase(slug string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(slug)), "-rm")
}

func sextbIsLTX(h sextbHit) bool {
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(h.Code)), "-rm") {
		return true
	}
	n := strings.ToLower(h.Name)
	return strings.Contains(n, "[ltx]") || strings.Contains(n, "reducing mosaic") || strings.Contains(n, "decensored")
}

// pickHit 选择目标变体的命中；搜索不可用时回退直接构造 slug。
func (s *SextbSource) pickHit(ctx context.Context, code, variant string) sextbHit {
	hits, _ := s.searchHits(ctx, code)
	matched := hitsForCode(hits, code)
	var normal, ltx *sextbHit
	for i := range matched {
		if sextbIsLTX(matched[i]) {
			if ltx == nil {
				ltx = &matched[i]
			}
		} else if normal == nil {
			normal = &matched[i]
		}
	}
	wantLTX := variant == "ltx" || (variant == "" && ltx != nil)
	if wantLTX && ltx != nil {
		return *ltx
	}
	if !wantLTX && normal != nil {
		return *normal
	}
	if ltx != nil {
		return *ltx
	}
	if normal != nil {
		return *normal
	}
	// 搜索无命中（或搜索被质询）：直接按 slug 构造，交给详情页确认存在性。
	base := strings.ToLower(code)
	if wantLTX {
		return sextbHit{Code: base + "-rm"}
	}
	return sextbHit{Code: base}
}

// probeSlugs 在搜索无命中时直接请求候选详情页，确认哪些 slug 存在。
func (s *SextbSource) probeSlugs(ctx context.Context, code string) ([]sextbHit, error) {
	base := strings.ToLower(code)
	cands := []sextbHit{{Code: base}, {Code: base + "-rm"}}
	var (
		out        []sextbHit
		lastErr    error
		challenged bool
	)
	for _, c := range cands {
		html, _, err := s.fetchDetail(ctx, c.Code)
		if err != nil {
			lastErr = err
			if errors.Is(err, ErrChallenge) {
				challenged = true
			}
			continue
		}
		if sextbUpdatingLinks(html) {
			continue
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		if challenged {
			return nil, lastErr
		}
		return nil, lastErr // 可能是 ErrNotFound
	}
	return out, nil
}

// ---- 详情页与播放器 ----

// fetchDetail 拉取详情页 HTML，返回正文与实际 URL。
func (s *SextbSource) fetchDetail(ctx context.Context, slug string) (string, string, error) {
	u := s.base + "/" + strings.TrimLeft(slug, "/")
	body, err := s.http.GetWithRetry(ctx, u, s.base+"/", 2)
	if err != nil {
		return "", "", sextbChallengeErr(u, err)
	}
	html := string(body)
	if sextbUpdatingLinks(html) {
		return html, u, nil
	}
	if parseSextbPlayerContextOK(html) || ogTitleRe.MatchString(html) {
		return html, u, nil
	}
	return "", "", fmt.Errorf("%w: %s", ErrNotFound, u)
}

func parseSextbPlayerContextOK(html string) bool {
	return sextbFilmIDRe.MatchString(html) && sextbPTRe.MatchString(html) && sextbPKRe.MatchString(html)
}

// sextbUpdatingLinks 判断页面是否为「链接更新中」占位页。
func sextbUpdatingLinks(html string) bool {
	l := strings.ToLower(html)
	return strings.Contains(l, "coming-soon") ||
		strings.Contains(l, "we are updating the link for this movie") ||
		strings.Contains(l, "please come back later")
}

type sextbPlayerCtx struct {
	filmID  string
	pt      string
	pk      string
	servers []sextbServer
}

type sextbServer struct {
	name string // 按钮文本，如 "ST"
	id   string // data-id
}

var (
	sextbFilmIDRe  = regexp.MustCompile(`var\s+filmId\s*=\s*(\d+);`)
	sextbPTRe      = regexp.MustCompile(`window\.__pt\s*=\s*"([^"]+)";`)
	sextbPKRe      = regexp.MustCompile(`window\.__pk\s*=\s*"([^"]+)";`)
	sextbBtnRe     = regexp.MustCompile(`(?is)<button[^>]+class="[^"]*btn-player[^"]*"[^>]*data-id="(\d+)"[^>]*>(.*?)</button>`)
	sextbTagRe     = regexp.MustCompile(`<[^>]*>`)
	sextbIframeRe  = regexp.MustCompile(`(?is)<iframe[^>]*\bsrc=["']([^"']+)["']`)
	sextbSrcRe     = regexp.MustCompile(`(?is)\bsrc=["']([^"']+)["']`)
	sextbSTAssign  = regexp.MustCompile(`(?s)document\.getElementById\(['"][a-zA-Z0-9]*link['"]\)\.innerHTML\s*=\s*([^;]+);`)
	sextbSTStr     = regexp.MustCompile(`['"]([^'"]*)['"]`)
	sextbSTSubstr  = regexp.MustCompile(`\.substring\((\d+)\)`)
	sextbSTGetVide = regexp.MustCompile(`/get_vide[a-z0-9_]*\?`)
	sextbTBURLPlay = regexp.MustCompile(`(?is)var\s+urlPlay\s*=\s*['"]([^'"]+\.mp4[^'"]*)['"]`)
	sextbTBMP4     = regexp.MustCompile(`(?is)['"]((?:https?:)?//[^'"]+\.mp4[^'"]*)['"]`)
)

func parseSextbPlayerContext(html string) (sextbPlayerCtx, bool) {
	fm := sextbFilmIDRe.FindStringSubmatch(html)
	pm := sextbPTRe.FindStringSubmatch(html)
	km := sextbPKRe.FindStringSubmatch(html)
	if fm == nil || pm == nil || km == nil {
		return sextbPlayerCtx{}, false
	}
	c := sextbPlayerCtx{filmID: fm[1], pt: pm[1], pk: km[1]}
	for _, m := range sextbBtnRe.FindAllStringSubmatch(html, -1) {
		name := strings.TrimSpace(sextbTagRe.ReplaceAllString(m[2], ""))
		if name == "" || strings.EqualFold(name, "VIP") {
			continue
		}
		c.servers = append(c.servers, sextbServer{name: name, id: m[1]})
	}
	return c, true
}

// orderSextbServers 把可解析的托管源排到前面：ST（streamtape）> TB（turboplayers）。
func orderSextbServers(servers []sextbServer) []sextbServer {
	out := append([]sextbServer(nil), servers...)
	rank := func(name string) int {
		n := strings.ToUpper(name)
		switch {
		case n == "ST" || strings.Contains(n, "STREAM"):
			return 0
		case n == "TB" || strings.Contains(n, "TURBO"):
			return 1
		default:
			return 9
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return rank(out[i].name) < rank(out[j].name) })
	// 只保留本轮支持解析的托管源，避免为 DD/SW/FL/US/PP 浪费质询配额。
	kept := make([]sextbServer, 0, len(out))
	for _, srv := range out {
		if rank(srv.name) < 9 {
			kept = append(kept, srv)
		}
	}
	return kept
}

// resolveServer 请求 /ajax/player 解密播放器 HTML，并交给对应托管源解析出 MP4。
func (s *SextbSource) resolveServer(ctx context.Context, pageURL string, pc sextbPlayerCtx, srv sextbServer) (*Stream, error) {
	form := url.Values{"episode": {srv.id}, "filmId": {pc.filmID}, "pt": {pc.pt}}
	body, err := s.http.PostForm(ctx, s.base+"/ajax/player", pageURL, form,
		map[string]string{"X-Requested-With": "XMLHttpRequest"})
	if err != nil {
		return nil, sextbChallengeErr(pageURL, err)
	}
	var resp struct {
		Error     string `json:"error"`
		PlayerEnc string `json:"player_enc"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("sextb player: decode json: %w", err)
	}
	if resp.Error != "" {
		return nil, fmt.Errorf("sextb player %s: %s", srv.name, resp.Error)
	}
	if resp.PlayerEnc == "" {
		return nil, fmt.Errorf("sextb player %s: empty player_enc", srv.name)
	}
	html, err := sextbXORDecrypt(resp.PlayerEnc, pc.pk)
	if err != nil {
		return nil, fmt.Errorf("sextb player %s: decrypt: %w", srv.name, err)
	}
	iframe := sextbIframeURL(html)
	if iframe == "" {
		return nil, fmt.Errorf("sextb player %s: no iframe in decrypted html", srv.name)
	}
	if !strings.HasPrefix(iframe, "http://") && !strings.HasPrefix(iframe, "https://") {
		iframe = absURL(s.base, iframe)
	}

	var st *Stream
	switch {
	case strings.Contains(iframe, "streamtape"):
		st, err = s.resolveStreamtape(ctx, iframe, pageURL)
	case strings.Contains(iframe, "turboplayers"):
		st, err = s.resolveTurboplayers(ctx, iframe, pageURL)
	default:
		return nil, fmt.Errorf("%w: host of %s", ErrNotImplemented, iframe)
	}
	if err != nil {
		return nil, err
	}
	// 预检：直链必须可访问（Range 0-0），否则换下一个托管源。
	if err := s.preflight(ctx, st); err != nil {
		return nil, err
	}
	return st, nil
}

func sextbIframeURL(html string) string {
	m := sextbIframeRe.FindStringSubmatch(html)
	if m == nil {
		m = sextbSrcRe.FindStringSubmatch(html)
	}
	if m == nil {
		return ""
	}
	u := strings.TrimSpace(m[1])
	if strings.HasPrefix(u, "//") {
		u = "https:" + u
	}
	return u
}

// sextbXORDecrypt 对 player_enc 先 base64 解码，再以 pk 循环 XOR。
func sextbXORDecrypt(encoded, key string) (string, error) {
	raw := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, encoded)
	b, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		b, err = base64.RawStdEncoding.DecodeString(raw)
		if err != nil {
			return "", err
		}
	}
	if key == "" {
		return "", errors.New("empty xor key")
	}
	kb := []byte(key)
	for i := range b {
		b[i] ^= kb[i%len(kb)]
	}
	return string(b), nil
}

// resolveStreamtape 解析 streamtape 混淆的 innerHTML 拼接，重建 /get_video 直链。
func (s *SextbSource) resolveStreamtape(ctx context.Context, embedURL, referer string) (*Stream, error) {
	embedURL = strings.Replace(embedURL, "/v/", "/e/", 1)
	body, err := s.http.GetWithRetry(ctx, embedURL, referer, 2)
	if err != nil {
		return nil, err
	}
	html := string(body)

	var candidates []string
	for _, m := range sextbSTAssign.FindAllStringSubmatch(html, -1) {
		candidates = append(candidates, m[1])
	}
	link := ""
	for _, expr := range candidates {
		joined := sextbConcatJS(expr)
		if strings.Contains(joined, "get_video") {
			link = joined
			break
		}
		if link == "" && (strings.Contains(joined, "get_vide") || strings.Contains(joined, "token=")) {
			link = joined
		}
	}
	if link == "" {
		return nil, fmt.Errorf("%w: streamtape link not found", ErrNoStream)
	}
	link = sextbSTGetVide.ReplaceAllString(link, "/get_video?")
	abs := absURL(embedURL, link)
	if !strings.Contains(abs, "stream=1") {
		if strings.Contains(abs, "?") {
			abs += "&stream=1"
		} else {
			abs += "?stream=1"
		}
	}
	return &Stream{URL: abs, Referer: embedURL}, nil
}

// sextbConcatJS 求值 streamtape 的 "a" + ("b").substring(n) 字符串拼接。
func sextbConcatJS(expr string) string {
	var b strings.Builder
	for _, part := range strings.Split(expr, "+") {
		part = strings.TrimSpace(part)
		m := sextbSTStr.FindStringSubmatch(part)
		if m == nil {
			continue
		}
		val := m[1]
		for _, sub := range sextbSTSubstr.FindAllStringSubmatch(part, -1) {
			n := 0
			fmt.Sscanf(sub[1], "%d", &n)
			if n >= 0 && n < len(val) {
				val = val[n:]
			}
		}
		b.WriteString(val)
	}
	return b.String()
}

// resolveTurboplayers 从 embed 页提取 urlPlay MP4 直链。
func (s *SextbSource) resolveTurboplayers(ctx context.Context, embedURL, referer string) (*Stream, error) {
	body, err := s.http.GetWithRetry(ctx, embedURL, referer, 2)
	if err != nil {
		return nil, err
	}
	html := string(body)
	m := sextbTBURLPlay.FindStringSubmatch(html)
	if m == nil {
		m = sextbTBMP4.FindStringSubmatch(html)
	}
	if m == nil {
		return nil, fmt.Errorf("%w: turboplayers mp4 not found", ErrNoStream)
	}
	link := strings.ReplaceAll(m[1], `\/`, "/")
	abs := absURL(embedURL, link)
	return &Stream{URL: abs, Referer: embedURL}, nil
}

// preflight 用 Range 0-0 验证直链可下载（多数站点返回 206/200）。
func (s *SextbSource) preflight(ctx context.Context, st *Stream) error {
	resp, err := s.http.OpenStream(ctx, st.URL, st.Referer, "bytes=0-0")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("%w: preflight %d", ErrNoStream, resp.StatusCode)
	}
	return nil
}

// ---- 列表解析 ----

func (s *SextbSource) parseTrayItems(doc *goquery.Document) []Video {
	seen := map[string]bool{}
	var videos []Video
	doc.Find("div.tray-item").Each(func(_ int, sel *goquery.Selection) {
		a := sel.Find("a[href]").First()
		href, _ := a.Attr("href")
		if href == "" || !strings.HasPrefix(href, "/") {
			return
		}
		img := sel.Find("img").First()
		alt, _ := img.Attr("alt")
		cover, _ := img.Attr("data-src")
		if cover == "" {
			cover, _ = img.Attr("src")
		}
		code := strings.TrimSpace(sel.Find(".tray-item-code").First().Text())
		title := cleanText(alt)
		if c := ExtractCode(title); c != "" {
			code = c
		}
		if code == "" {
			code = strings.ToUpper(sextbSlugBase(lastPathSegment(href)))
		}
		if code == "" || seen[code] {
			return
		}
		seen[code] = true
		videos = append(videos, Video{
			Code:      code,
			Title:     stripCodeFromTitle(title, code),
			CoverURL:  absURL(s.base, cover),
			DetailURL: absURL(s.base, href),
			Source:    s.Name(),
		})
	})
	if len(videos) == 0 {
		// 结构变化时回退通用卡片解析。
		return parseVideoCards(doc, s.base, s.Name())
	}
	return videos
}

// ---- 错误映射 ----

// sextbChallengeErr 把 CF/WAF 拦截映射为 ErrChallenge，404 映射为 ErrNotFound。
func sextbChallengeErr(u string, err error) error {
	var he *HTTPError
	if errors.As(err, &he) {
		switch he.Status {
		case http.StatusForbidden, http.StatusServiceUnavailable:
			return fmt.Errorf("%w: http %d for %s", ErrChallenge, he.Status, u)
		case http.StatusNotFound:
			return fmt.Errorf("%w: %s", ErrNotFound, u)
		}
	}
	return err
}

var _ Source = (*SextbSource)(nil)
var _ Prober = (*SextbSource)(nil)
var _ VariantResolver = (*SextbSource)(nil)
var _ LTXProvider = (*SextbSource)(nil)
