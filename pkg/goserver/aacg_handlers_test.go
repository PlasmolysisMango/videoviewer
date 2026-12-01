package goserver

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"videoviewer/pkg/aacg"
)

// AACG handler 测试：fixture 形状对齐真实站点结构（同 pkg/aacg 测试约定），
// 域名一律 .invalid、正文中性。通过种子缓存跳过镜像发现，并给客户端注入
// httptest Transport（绕开 dialPublic 的 loopback 拦截），不触真实网络。

const (
	aacgTestBlogTitle = `<h1 class="blog-title">Fixture Site</h1>`
	aacgTestCardOne   = `<article itemscope itemtype="http://schema.org/BlogPosting"><meta itemprop="url mainEntityOfPage" content="/archives/11/" /><a href="/archives/11/"><div class="post-card" id="post-card-11"><script type="text/javascript">loadBannerDirect('https://pic.example.invalid/one.jpeg', '', document.querySelector('#post-card-11'));</script><h2 class="post-card-title" itemprop="headline">First headline</h2><span itemprop="datePublished" content="2026-10-03T17:37:24+00:00">2026 年 10 月 03 日</span></div></a></article>`
	aacgTestCardTwo   = `<article itemscope itemtype="http://schema.org/BlogPosting"><meta itemprop="url mainEntityOfPage" content="/archives/12/" /><a href="/archives/12/"><div class="post-card" id="post-card-12"><script type="text/javascript">loadBannerDirect('', '', document.querySelector('#post-card-12'));</script><h2 class="post-card-title" itemprop="headline">Second headline</h2><span itemprop="datePublished" content="2026-10-03T17:30:00+00:00">2026 年 10 月 03 日</span></div></a></article>`

	aacgTestHomeInfo1 = `<span class="page-info"> 1/3 </span>`
	aacgTestHomeInfo2 = `<span class="page-info"> 2/3 </span>`
	aacgTestHomeNav1  = `<ul class="page-navigator"><li class="active"><a href="/">1</a></li><li><a href="/page/2/">2</a></li><li class="next"><a href="/page/2/">next</a></li></ul>`
	aacgTestHomeNav2  = `<ul class="page-navigator"><li class="prev"><a href="/">prev</a></li><li><a href="/">1</a></li><li class="active"><a href="/page/2/">2</a></li><li class="next"><a href="/page/3/">next</a></li></ul>`

	aacgTestNavbar = `<nav id="navbar"><a href="/">Home</a><a href="/category/news/">News</a><a href="/category/fun/">Fun</a></nav>`

	aacgTestBreadcrumb   = `<div class="nav-breadcrumb-wrap"><a class="action-butn" href="/">Home</a><a class="action-butn" href="/category/news/">News</a></div>`
	aacgTestCategoryInfo = `<span class="page-info"> 1/5 </span>`
	aacgTestCategoryNav  = `<ul class="page-navigator"><li class="active"><a href="/category/news/">1</a></li><li class="next"><a href="/category/news/2/">next</a></li></ul>`

	aacgTestSearchHeading = `<h1 class="blog-title">Articles matching 51</h1>`
	aacgTestSearchCrumbs  = `<div class="archive-nav-breadcrumb-wrap"><div class="nav-breadcrumb-wrap"></div></div>`
	aacgTestSearchInfo    = `<span class="page-info"> 1/20 </span>`
	aacgTestSearchNav     = `<ul class="page-navigator"><li class="active"><a href="/search/51/">1</a></li><li class="next"><a href="/search/51/2/">next</a></li></ul>`

	aacgTestArticleHeadline = `<h1 class="post-title" itemprop="name headline">Fixture headline</h1>`
	aacgTestArticleDate     = `<meta itemprop="datePublished" content="2026-01-02T03:04:05+07:00" />`
	aacgTestArticleCover    = `<meta itemprop="image" content="https://img.example.invalid/cover.jpeg" />`
	aacgTestPlayerConfig    = `{"video":{"url":"https://cdn.example.invalid/main.m3u8","type":"hls"},"video_h265":{"url":"https://cdn2.example.invalid/backup.m3u8","type":"hls"}}`
)

func aacgTestIndex(parts ...string) string {
	return `<div id="index" role="main">` + strings.Join(parts, "") + `</div>`
}

func aacgTestArchive(parts ...string) string {
	return `<div id="archive" role="main">` + strings.Join(parts, "") + `</div>`
}

func aacgTestPageNav(info, nav string) string {
	return `<div class="page-nav">` + info + nav + `</div>`
}

func aacgTestPage(body string) string {
	return `<html><body>` + body + `</body></html>`
}

func aacgTestArticlePage() string {
	return `<!doctype html><html><head><meta name="description" content="Fixture summary." /></head><body><div id="post" role="main">` +
		`<article itemscope itemtype="https://schema.org/BlogPosting">` +
		aacgTestArticleHeadline + aacgTestArticleDate + aacgTestArticleCover +
		`<div class="post-content" itemprop="articleBody"><p>First paragraph.</p>` +
		`<div class="dplayer" data-config='` + aacgTestPlayerConfig + `'></div>` +
		`<p>See <a href="/archives/12/">later post</a> for details.</p>` +
		`<p><img src="/usr/plugins/tbxw/zw.png?v=3" data-xuid="1" data-xkrkllgl="https://pic.example.invalid/body.jpeg" /></p>` +
		`<div class="post-near"><nav><span class="prev"><a href="/archives/9/" title="Earlier post"><span class="post-near-span"><span class="prev-t">上一篇: </span><br><span>previous entry</span></span></a></span><span class="next"><a href="/archives/21/">Later entry</a></span></nav></div>` +
		`</div></article></div></body></html>`
}

// aacgTestHomePage 可识别镜像首页（title 含 51吃瓜 + 首页文章项）。
func aacgTestHomePage() string {
	return `<!doctype html><html><head><title>51吃瓜网 - fixture</title></head><body>` + aacgTestIndex(aacgTestCardOne) + `</body></html>`
}

// aacgTestFlakyUpstream 构造发现链路网络级瞬断的上游：/entry 在 hijack 后立即
// 断连（客户端侧表现为 EOF/连接重置一类），/ 是可识别首页；记录各路径命中数。
func aacgTestFlakyUpstream(t *testing.T) (*httptest.Server, func(string) int) {
	t.Helper()
	var mu sync.Mutex
	hits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()
		switch r.URL.Path {
		case "/entry":
			hijacker, ok := w.(http.Hijacker)
			if !ok {
				t.Error("hijack unsupported")
				return
			}
			conn, _, err := hijacker.Hijack()
			if err != nil {
				t.Errorf("hijack: %v", err)
				return
			}
			conn.Close()
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, aacgTestHomePage())
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func(path string) int {
		mu.Lock()
		defer mu.Unlock()
		return hits[path]
	}
}

// aacgTestForwardPage 入口转发页：脚本联动锚点，forwardingURL 从这里取落地地址。
const aacgTestForwardPage = `<script>document.getElementById('forward').click()</script><a id="forward" href="/landing">跳转</a>`

type aacgTestRoute struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	Badge string `json:"badge"`
}

// aacgTestConfigScript 复刻站点 window.appConfig 混淆（AES-256-CBC + PKCS7，
// key = sha256(keyStr)，正文 base64(iv||ciphertext)），供发现链路 fixture 使用。
func aacgTestConfigScript(key string, payload []byte) string {
	sum := sha256.Sum256([]byte(key))
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		panic(err) // sha256 恒为 32 字节，不可达
	}
	iv := bytes.Repeat([]byte{0x5a}, aes.BlockSize)
	padding := aes.BlockSize - len(payload)%aes.BlockSize
	padded := append(append([]byte(nil), payload...), bytes.Repeat([]byte{byte(padding)}, padding)...)
	encoded := make([]byte, aes.BlockSize+len(padded))
	copy(encoded, iv)
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(encoded[aes.BlockSize:], padded)
	return `window.appConfig = {data: "` + base64.StdEncoding.EncodeToString(encoded) + `", key: "` + key + `"};`
}

// aacgTestDiscoveryPage 生成落地页：内联 appConfig 指向给定的镜像路由。
func aacgTestDiscoveryPage(routes ...aacgTestRoute) string {
	payload, err := json.Marshal(map[string][]aacgTestRoute{"domain": routes})
	if err != nil {
		panic(err)
	}
	return `<script>` + aacgTestConfigScript("fixture-key", payload) + `</script>`
}

// useTempDataDir 把持久化目录指向测试临时目录并在结束后还原
// （持久化写盘测试不得触碰真实的 ~/.videoviewer）。
func useTempDataDir(t *testing.T) {
	t.Helper()
	dataDirMu.Lock()
	prev := dataDir
	dataDir = t.TempDir()
	dataDirMu.Unlock()
	t.Cleanup(func() {
		dataDirMu.Lock()
		dataDir = prev
		dataDirMu.Unlock()
	})
}

// aacgTestUpstream 起一个按路径分发 fixture 的上游并记录请求路径。
func aacgTestUpstream(t *testing.T, routes map[string]string) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		body, ok := routes[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), paths...)
	}
}

// newAacgTestServer 构造带测试客户端（注入 loopback Transport）与已种子
// 目标缓存（跳过 Discover）的 Server。
func newAacgTestServer(t *testing.T, upstream *httptest.Server) *Server {
	t.Helper()
	client, err := aacg.New(aacg.Options{
		EntryURL:  upstream.URL + "/",
		Transport: upstream.Client().Transport,
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{aacg: client}
	s.aacgTarget = aacg.Target{URL: upstream.URL + "/"}
	s.aacgAt = time.Now()
	return s
}

func aacgGetJSON(t *testing.T, h http.HandlerFunc, target string) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, target, nil))
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	return rec.Code, body
}

func aacgWantString(t *testing.T, body map[string]any, key, want string) {
	t.Helper()
	if got := body[key]; got != want {
		t.Fatalf("%s = %v, want %q", key, got, want)
	}
}

func aacgWantNum(t *testing.T, body map[string]any, key string, want float64) {
	t.Helper()
	if got := body[key]; got != want {
		t.Fatalf("%s = %v, want %v", key, got, want)
	}
}

// aacgWantStrings 断言 body[key] 是恰好等于 want（顺序一致）的字符串数组。
func aacgWantStrings(t *testing.T, body map[string]any, key string, want ...string) {
	t.Helper()
	raw, ok := body[key].([]any)
	if !ok {
		t.Fatalf("%s = %v, want array", key, body[key])
	}
	got := make([]string, 0, len(raw))
	for _, v := range raw {
		str, ok := v.(string)
		if !ok {
			t.Fatalf("%s item = %v, want string", key, v)
		}
		got = append(got, str)
	}
	if len(got) != len(want) {
		t.Fatalf("%s = %v, want %v", key, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s = %v, want %v", key, got, want)
		}
	}
}

func aacgWantItems(t *testing.T, body map[string]any, want int) []map[string]any {
	t.Helper()
	raw, ok := body["items"].([]any)
	if !ok {
		t.Fatalf("items = %v, want array", body["items"])
	}
	if len(raw) != want {
		t.Fatalf("len(items) = %d, want %d", len(raw), want)
	}
	items := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("item = %v, want object", item)
		}
		items = append(items, m)
	}
	return items
}

func aacgWantPaths(t *testing.T, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("requests = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("requests = %v, want %v", got, want)
		}
	}
}

// aacgWantPathSet 与 aacgWantPaths 相同但忽略请求顺序（并行探测下顺序不定）。
func aacgWantPathSet(t *testing.T, got []string, want ...string) {
	t.Helper()
	g := append([]string(nil), got...)
	w := append([]string(nil), want...)
	sort.Strings(g)
	sort.Strings(w)
	if !reflect.DeepEqual(g, w) {
		t.Fatalf("requests = %v, want %v (any order)", got, want)
	}
}

func TestAacgHomeHandler(t *testing.T) {
	upstream, paths := aacgTestUpstream(t, map[string]string{
		"/":        aacgTestPage(aacgTestBlogTitle + aacgTestIndex(aacgTestCardOne, aacgTestCardTwo, aacgTestPageNav(aacgTestHomeInfo1, aacgTestHomeNav1))),
		"/page/2/": aacgTestPage(aacgTestBlogTitle + aacgTestIndex(aacgTestCardOne, aacgTestPageNav(aacgTestHomeInfo2, aacgTestHomeNav2))),
	})
	s := newAacgTestServer(t, upstream)

	code, body := aacgGetJSON(t, s.handleAacgHome, "/api/aacg/home?page=2")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %v", code, body)
	}
	aacgWantString(t, body, "title", "Fixture Site")
	aacgWantString(t, body, "site", upstream.URL+"/")
	aacgWantNum(t, body, "page", 2)
	aacgWantNum(t, body, "maxPage", 3)
	if body["hasNext"] != true || body["hasPrev"] != true {
		t.Fatalf("hasNext/hasPrev = %v/%v, want true/true", body["hasNext"], body["hasPrev"])
	}
	items := aacgWantItems(t, body, 1)
	aacgWantString(t, items[0], "title", "First headline")
	aacgWantString(t, items[0], "url", upstream.URL+"/archives/11/")
	aacgWantString(t, items[0], "cover_url", "https://pic.example.invalid/one.jpeg")
	aacgWantString(t, items[0], "published_at", "2026-10-03T17:37:24+00:00")
	aacgWantPaths(t, paths(), "/page/2/")

	// page 缺省/非法归一到 1，且不再触发任何发现请求（缓存命中）。
	code, body = aacgGetJSON(t, s.handleAacgHome, "/api/aacg/home?page=0")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %v", code, body)
	}
	aacgWantNum(t, body, "page", 1)
	aacgWantItems(t, body, 2)
	aacgWantPaths(t, paths(), "/page/2/", "/")
}

func TestAacgCategoriesHandler(t *testing.T) {
	upstream, paths := aacgTestUpstream(t, map[string]string{
		"/": aacgTestPage(aacgTestNavbar + aacgTestBlogTitle + aacgTestIndex(aacgTestCardOne, aacgTestPageNav(aacgTestHomeInfo1, aacgTestHomeNav1))),
	})
	s := newAacgTestServer(t, upstream)

	code, body := aacgGetJSON(t, s.handleAacgCategories, "/api/aacg/categories")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %v", code, body)
	}
	aacgWantString(t, body, "site", upstream.URL+"/")
	raw, ok := body["categories"].([]any)
	if !ok || len(raw) != 2 {
		t.Fatalf("categories = %v, want 2 entries", body["categories"])
	}
	first, _ := raw[0].(map[string]any)
	aacgWantString(t, first, "name", "News")
	aacgWantString(t, first, "url", upstream.URL+"/category/news/")
	second, _ := raw[1].(map[string]any)
	aacgWantString(t, second, "url", upstream.URL+"/category/fun/")
	aacgWantPaths(t, paths(), "/")
}

func TestAacgFeedHandler(t *testing.T) {
	upstream, paths := aacgTestUpstream(t, map[string]string{
		"/category/news/": aacgTestPage(aacgTestArchive(aacgTestBreadcrumb, aacgTestCardOne, aacgTestPageNav(aacgTestCategoryInfo, aacgTestCategoryNav))),
	})
	s := newAacgTestServer(t, upstream)

	target := "/api/aacg/feed?" + url.Values{"url": {upstream.URL + "/category/news/"}, "page": {"1"}}.Encode()
	code, body := aacgGetJSON(t, s.handleAacgFeed, target)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %v", code, body)
	}
	aacgWantString(t, body, "title", "News")
	aacgWantNum(t, body, "page", 1)
	aacgWantNum(t, body, "maxPage", 5)
	if body["hasNext"] != true {
		t.Fatalf("hasNext = %v, want true", body["hasNext"])
	}
	aacgWantItems(t, body, 1)
	aacgWantPaths(t, paths(), "/category/news/")

	// 缺少 url → 400
	code, _ = aacgGetJSON(t, s.handleAacgFeed, "/api/aacg/feed")
	if code != http.StatusBadRequest {
		t.Fatalf("missing url status = %d, want 400", code)
	}

	// 非 feed 形态 URL 被表单校验拒绝 → 502
	bad := "/api/aacg/feed?" + url.Values{"url": {upstream.URL + "/archives/11/"}}.Encode()
	code, _ = aacgGetJSON(t, s.handleAacgFeed, bad)
	if code != http.StatusBadGateway {
		t.Fatalf("bad feed url status = %d, want 502", code)
	}
}

func TestAacgSearchHandler(t *testing.T) {
	upstream, paths := aacgTestUpstream(t, map[string]string{
		"/search/51/": aacgTestPage(aacgTestSearchHeading + aacgTestArchive(aacgTestSearchCrumbs, aacgTestCardOne, aacgTestPageNav(aacgTestSearchInfo, aacgTestSearchNav))),
	})
	s := newAacgTestServer(t, upstream)

	code, body := aacgGetJSON(t, s.handleAacgSearch, "/api/aacg/search?q=51")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %v", code, body)
	}
	aacgWantString(t, body, "title", "Articles matching 51")
	aacgWantNum(t, body, "page", 1)
	aacgWantNum(t, body, "maxPage", 20)
	if body["hasNext"] != true {
		t.Fatalf("hasNext = %v, want true", body["hasNext"])
	}
	aacgWantItems(t, body, 1)
	aacgWantPaths(t, paths(), "/search/51/")

	// 缺少 q → 400
	code, _ = aacgGetJSON(t, s.handleAacgSearch, "/api/aacg/search")
	if code != http.StatusBadRequest {
		t.Fatalf("missing q status = %d, want 400", code)
	}
}

func TestAacgArticleHandler(t *testing.T) {
	upstream, paths := aacgTestUpstream(t, map[string]string{
		"/archives/11/": aacgTestArticlePage(),
		"/archives/12/": aacgTestPage(`<div id="post" role="main"><article itemscope itemtype="https://schema.org/BlogPosting">` +
			aacgTestArticleHeadline +
			`<div class="post-content" itemprop="articleBody"><p>Only paragraph.</p></div></article></div>`),
	})
	s := newAacgTestServer(t, upstream)

	target := "/api/aacg/article?" + url.Values{"url": {upstream.URL + "/archives/11/"}}.Encode()
	code, body := aacgGetJSON(t, s.handleAacgArticle, target)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %v", code, body)
	}
	aacgWantString(t, body, "title", "Fixture headline")
	aacgWantString(t, body, "url", upstream.URL+"/archives/11/")
	aacgWantString(t, body, "summary", "Fixture summary.")
	aacgWantString(t, body, "cover_url", "https://img.example.invalid/cover.jpeg")
	aacgWantString(t, body, "published_at", "2026-01-02T03:04:05+07:00")
	aacgWantString(t, body, "content", "First paragraph.\n\nSee later post for details.")
	parts, ok := body["content_parts"].([]any)
	if !ok || len(parts) != 4 {
		t.Fatalf("content_parts = %v, want 4 entries", body["content_parts"])
	}
	textPart, _ := parts[0].(map[string]any)
	aacgWantString(t, textPart, "text", "First paragraph.\n\nSee ")
	aacgWantString(t, textPart, "url", "")
	aacgWantString(t, textPart, "image_url", "")
	linkPart, _ := parts[1].(map[string]any)
	aacgWantString(t, linkPart, "text", "later post")
	aacgWantString(t, linkPart, "url", upstream.URL+"/archives/12/")
	aacgWantString(t, linkPart, "image_url", "")
	tailPart, _ := parts[2].(map[string]any)
	aacgWantString(t, tailPart, "text", " for details.")
	aacgWantString(t, tailPart, "url", "")
	aacgWantString(t, tailPart, "image_url", "")
	imagePart, _ := parts[3].(map[string]any)
	aacgWantString(t, imagePart, "text", "")
	aacgWantString(t, imagePart, "url", "")
	aacgWantString(t, imagePart, "image_url", "https://pic.example.invalid/body.jpeg")
	prev, ok := body["prev"].(map[string]any)
	if !ok {
		t.Fatalf("prev = %v, want object", body["prev"])
	}
	aacgWantString(t, prev, "title", "Earlier post")
	aacgWantString(t, prev, "url", upstream.URL+"/archives/9/")
	next, ok := body["next"].(map[string]any)
	if !ok {
		t.Fatalf("next = %v, want object", body["next"])
	}
	aacgWantString(t, next, "title", "Later entry")
	aacgWantString(t, next, "url", upstream.URL+"/archives/21/")
	videos, ok := body["videos"].([]any)
	if !ok || len(videos) != 1 {
		t.Fatalf("videos = %v, want 1 entry", body["videos"])
	}
	video, _ := videos[0].(map[string]any)
	aacgWantString(t, video, "url", "https://cdn.example.invalid/main.m3u8")
	aacgWantString(t, video, "type", "hls")
	sources, ok := video["sources"].([]any)
	if !ok || len(sources) != 2 ||
		sources[0] != "https://cdn.example.invalid/main.m3u8" ||
		sources[1] != "https://cdn2.example.invalid/backup.m3u8" {
		t.Fatalf("sources = %v, want [main backup]", video["sources"])
	}
	// 文章响应同时把媒体主机注册进 HLS 代理白名单（probe/播放的前置条件）。
	if !s.aacgMediaHostAllowed("cdn.example.invalid") || !s.aacgMediaHostAllowed("cdn2.example.invalid") {
		t.Fatalf("article media hosts not registered: %v", s.aacgMediaHosts)
	}
	s.aacgMediaMu.Lock()
	registered := len(s.aacgMediaHosts)
	s.aacgMediaMu.Unlock()
	if registered != 2 {
		t.Fatalf("registered media hosts = %d, want 2", registered)
	}
	aacgWantPaths(t, paths(), "/archives/11/")

	// 缺少 url → 400
	code, _ = aacgGetJSON(t, s.handleAacgArticle, "/api/aacg/article")
	if code != http.StatusBadRequest {
		t.Fatalf("missing url status = %d, want 400", code)
	}

	// 旧文章模板无 post-near：键仍在，值为 null。
	code, body = aacgGetJSON(t, s.handleAacgArticle, "/api/aacg/article?"+url.Values{"url": {upstream.URL + "/archives/12/"}}.Encode())
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %v", code, body)
	}
	aacgWantString(t, body, "content", "Only paragraph.")
	if body["prev"] != nil || body["next"] != nil {
		t.Fatalf("prev/next = %v/%v, want null/null", body["prev"], body["next"])
	}
	aacgWantPaths(t, paths(), "/archives/11/", "/archives/12/")
}

// aacgTestVideoArticlePage 生成视频地址指向定制上游的文章页（HLS 代理测试用）。
func aacgTestVideoArticlePage(videoURL string) string {
	return aacgTestPage(`<div id="post" role="main"><article itemscope itemtype="https://schema.org/BlogPosting">` +
		aacgTestArticleHeadline +
		`<div class="post-content" itemprop="articleBody"><p>Fixture paragraph.</p>` +
		`<div class="dplayer" data-config='{"video":{"url":"` + videoURL + `","type":"hls"},"video_h265":[]}'></div>` +
		`</div></article></div>`)
}

// aacgTestProxyURL 解析改写后的代理 URL，须指向 httptest 请求的默认 Host。
func aacgTestProxyURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host != "example.com" || !strings.HasPrefix(u.Path, "/api/hls/") {
		t.Fatalf("proxy URL %q, %v", raw, err)
	}
	return u
}

// aacgTestProxyURI 从 #EXT-X-KEY / #EXT-X-MAP 行中取出改写后的 URI 并解析。
func aacgTestProxyURI(t *testing.T, line string) *url.URL {
	t.Helper()
	start := strings.Index(line, `URI="`)
	if start < 0 {
		t.Fatalf("no URI in %q", line)
	}
	rest := line[start+5:]
	end := strings.Index(rest, `"`)
	if end < 0 {
		t.Fatalf("unterminated URI in %q", line)
	}
	return aacgTestProxyURL(t, rest[:end])
}

// HLS 代理的 AACG 通路：文章注册的主机经 aacg 网络栈取流并改写内层 URI；
// 内层主机随 playlist 注册放行；白名单外的未注册主机保持 403。
func TestAacgHlsProxy(t *testing.T) {
	const (
		playlistBody = "#EXTM3U\n" +
			"#EXT-X-VERSION:3\n" +
			"#EXT-X-TARGETDURATION:10\n" +
			"#EXT-X-KEY:METHOD=AES-128,URI=\"key.bin\"\n" +
			"#EXT-X-MAP:URI=\"https://inner.example.invalid/init.mp4\"\n" +
			"#EXTINF:10.0,\n" +
			"seg1.ts\n" +
			"#EXTINF:10.0,\n" +
			"seg2.ts\n" +
			"#EXT-X-ENDLIST\n"
		segmentBody = "\x47fixture-ts-payload"
	)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/archives/11/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, aacgTestVideoArticlePage("http://"+r.Host+"/media/main.m3u8"))
		case "/media/main.m3u8":
			fmt.Fprint(w, playlistBody)
		case "/media/seg1.ts":
			w.Header().Set("Content-Type", "video/mp2t")
			if rng := r.Header.Get("Range"); rng != "" {
				w.Header().Set("Accept-Ranges", "bytes")
				w.Header().Set("Content-Range", fmt.Sprintf("bytes 1-4/%d", len(segmentBody)))
				w.WriteHeader(http.StatusPartialContent)
				fmt.Fprint(w, segmentBody[1:5])
				return
			}
			fmt.Fprint(w, segmentBody)
		default:
			t.Errorf("unexpected upstream request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	s := newAacgTestServer(t, upstream)

	// 文章响应后媒体主机已注册（app 随后 probe/播放的前置条件）。
	code, body := aacgGetJSON(t, s.handleAacgArticle, "/api/aacg/article?"+url.Values{"url": {upstream.URL + "/archives/11/"}}.Encode())
	if code != http.StatusOK {
		t.Fatalf("article status = %d, body = %v", code, body)
	}
	if !s.aacgMediaHostAllowed("127.0.0.1") {
		t.Fatalf("article media host not registered")
	}
	if s.aacgMediaHostAllowed("inner.example.invalid") {
		t.Fatalf("playlist-inner host registered too early")
	}

	// playlist：经 aacg.Fetch 拉取 → 相对/内层 URI 改写为本代理 + 内层主机注册。
	rec := httptest.NewRecorder()
	s.handleHlsPlaylist(rec, httptest.NewRequest(http.MethodGet, "/api/hls/playlist?"+url.Values{"u": {upstream.URL + "/media/main.m3u8"}}.Encode(), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("playlist status = %d, body = %q", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/vnd.apple.mpegurl" {
		t.Fatalf("playlist Content-Type = %q", ct)
	}
	lines := strings.Split(rec.Body.String(), "\n")
	if len(lines) != 11 || lines[0] != "#EXTM3U" || lines[5] != "#EXTINF:10.0," || lines[9] != "#EXT-X-ENDLIST" {
		t.Fatalf("playlist body = %q", rec.Body.String())
	}
	if !s.aacgMediaHostAllowed("inner.example.invalid") {
		t.Fatalf("playlist-inner host not registered before response")
	}
	seg := aacgTestProxyURL(t, lines[6])
	if seg.Path != "/api/hls/segment/seg1.ts" || seg.Query().Get("u") != upstream.URL+"/media/seg1.ts" {
		t.Fatalf("segment line rewritten to %q", lines[6])
	}
	key := aacgTestProxyURI(t, lines[3])
	if key.Path != "/api/hls/segment/key.bin" || key.Query().Get("u") != upstream.URL+"/media/key.bin" {
		t.Fatalf("key URI rewritten to %q", lines[3])
	}
	init := aacgTestProxyURI(t, lines[4])
	if init.Path != "/api/hls/segment/init.mp4" || init.Query().Get("u") != "https://inner.example.invalid/init.mp4" {
		t.Fatalf("init URI rewritten to %q", lines[4])
	}

	// 改写出的分片 URL 直接可用：原文回传（内层主机已随 playlist 放行）。
	rec = httptest.NewRecorder()
	s.handleHlsSegment(rec, httptest.NewRequest(http.MethodGet, seg.String(), nil))
	if rec.Code != http.StatusOK || rec.Body.String() != segmentBody {
		t.Fatalf("segment status = %d, body = %q", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "video/mp2t" {
		t.Fatalf("segment Content-Type = %q", ct)
	}

	// 客户端 Range 原样转发上游，206/Content-Range/Accept-Ranges 原样回传
	// （EXT-X-BYTERANGE 与断点续传依赖；上游只有收到 Range 才回 206）。
	rangeReq := httptest.NewRequest(http.MethodGet, seg.String(), nil)
	rangeReq.Header.Set("Range", "bytes=1-4")
	rec = httptest.NewRecorder()
	s.handleHlsSegment(rec, rangeReq)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("range segment status = %d, body = %q", rec.Code, rec.Body.String())
	}
	if cr := rec.Header().Get("Content-Range"); cr != fmt.Sprintf("bytes 1-4/%d", len(segmentBody)) {
		t.Fatalf("Content-Range = %q", cr)
	}
	if ar := rec.Header().Get("Accept-Ranges"); ar != "bytes" {
		t.Fatalf("Accept-Ranges = %q", ar)
	}
	if rec.Body.String() != segmentBody[1:5] {
		t.Fatalf("range segment body = %q, want %q", rec.Body.String(), segmentBody[1:5])
	}

	// 未注册主机仍是 403；非法 scheme 仍是 400。
	rec = httptest.NewRecorder()
	s.handleHlsPlaylist(rec, httptest.NewRequest(http.MethodGet, "/api/hls/playlist?"+url.Values{"u": {"https://unregistered.example.invalid/x.m3u8"}}.Encode(), nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("unregistered host status = %d, want 403", rec.Code)
	}
	rec = httptest.NewRecorder()
	s.handleHlsSegment(rec, httptest.NewRequest(http.MethodGet, "/api/hls/segment?"+url.Values{"u": {"file:///etc/passwd"}}.Encode(), nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unsafe scheme status = %d, want 400", rec.Code)
	}
}

// probe：播放前动态选源的两阶段判定链（播放列表 + 分片级深度验证），
// 恒 200 只回判定结果，不代理内容。
func TestAacgProbeHandler(t *testing.T) {
	upstream, paths := aacgTestUpstream(t, map[string]string{
		"/media/good.m3u8": "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:10\n#EXTINF:10.0,\nseg1.ts\n#EXT-X-ENDLIST\n",
		"/media/seg1.ts":   "\x47fixture-ts",
		"/dead/list.m3u8":  "#EXTM3U\n#EXT-X-TARGETDURATION:10\n#EXTINF:10.0,\ngone.ts\n#EXT-X-ENDLIST\n",
		"/plain.html":      "<html>not a playlist</html>",
	})
	s := newAacgTestServer(t, upstream)
	s.registerAacgMediaHosts("127.0.0.1")
	good := upstream.URL + "/media/good.m3u8"
	missing := upstream.URL + "/missing.m3u8"
	plain := upstream.URL + "/plain.html"
	playlistOnly := upstream.URL + "/dead/list.m3u8"

	// 完播候选（分片可取）进 urls 与 playable；仅播放列表可用的候选（首分片
	// 404）只进 urls 且殿后。恒 200；并行探测，请求顺序不定，故按集合比较。
	target := "/api/aacg/probe?" + url.Values{"url": {missing, playlistOnly, good}}.Encode()
	code, body := aacgGetJSON(t, s.handleAacgProbe, target)
	if code != http.StatusOK {
		t.Fatalf("probe status = %d, body = %v", code, body)
	}
	aacgWantString(t, body, "url", good)
	aacgWantStrings(t, body, "urls", good, playlistOnly)
	aacgWantStrings(t, body, "playable", good)
	aacgWantPathSet(t, paths(),
		"/missing.m3u8", "/dead/list.m3u8", "/dead/gone.ts", "/media/good.m3u8", "/media/seg1.ts")

	// 非播放列表正文 / 未注册主机 / 非法 URL → 空串与空数组（后两者不发出请求）。
	target = "/api/aacg/probe?" + url.Values{"url": {plain, "https://unregistered.example.invalid/x.m3u8", "file:///etc/passwd"}}.Encode()
	code, body = aacgGetJSON(t, s.handleAacgProbe, target)
	if code != http.StatusOK {
		t.Fatalf("probe status = %d, body = %v", code, body)
	}
	aacgWantString(t, body, "url", "")
	aacgWantStrings(t, body, "urls")
	aacgWantStrings(t, body, "playable")
	aacgWantPathSet(t, paths(),
		"/missing.m3u8", "/dead/list.m3u8", "/dead/gone.ts", "/media/good.m3u8", "/media/seg1.ts", "/plain.html")

	// 参数个数校验：0 个或超过 4 个 → 400。
	if code, _ = aacgGetJSON(t, s.handleAacgProbe, "/api/aacg/probe"); code != http.StatusBadRequest {
		t.Fatalf("no-url status = %d, want 400", code)
	}
	many := "/api/aacg/probe?" + url.Values{"url": {good, good, good, good, good}}.Encode()
	if code, _ = aacgGetJSON(t, s.handleAacgProbe, many); code != http.StatusBadRequest {
		t.Fatalf("too-many status = %d, want 400", code)
	}
}

// 深度阶段细节：master 下钻最高码率变体、key 请求形态、BYTERANGE 精确
// Range 头、gzip 无关的轻量读取；key 不可达时降级为仅播放列表可用。
func TestAacgProbeHandlerDeep(t *testing.T) {
	var mu sync.Mutex
	ranges := map[string]string{}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ranges[r.URL.Path] = r.Header.Get("Range")
		mu.Unlock()
		switch r.URL.Path {
		case "/mas.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=800000,RESOLUTION=854x480\nlo.m3u8\n#EXT-X-STREAM-INF:BANDWIDTH=5600000,RESOLUTION=1920x1080\nhi.m3u8\n")
		case "/hi.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-TARGETDURATION:10\n#EXTINF:10.0,\nhi-0.ts\n#EXT-X-ENDLIST\n")
		case "/hi-0.ts":
			fmt.Fprint(w, "\x47hi")
		case "/lo.m3u8":
			t.Error("probe should descend to the highest-bandwidth variant only")
			http.NotFound(w, r)
		case "/enc/list.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"k.bin\"\n#EXTINF:10.0,\ne-0.ts\n#EXT-X-ENDLIST\n")
		case "/enc/k.bin":
			fmt.Fprint(w, "\x01\x02\x03\x04")
		case "/enc/e-0.ts":
			fmt.Fprint(w, "\x47enc")
		case "/encdead/list.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"k.bin\"\n#EXTINF:10.0,\ne-0.ts\n#EXT-X-ENDLIST\n")
		case "/encdead/k.bin":
			http.NotFound(w, r)
		case "/encdead/e-0.ts":
			fmt.Fprint(w, "\x47enc")
		case "/br/list.m3u8":
			fmt.Fprint(w, "#EXTM3U\n#EXT-X-BYTERANGE:100@10\n#EXTINF:10.0,\nb-0.ts\n#EXT-X-ENDLIST\n")
		case "/br/b-0.ts":
			fmt.Fprint(w, "\x47br")
		default:
			t.Errorf("unexpected upstream request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	s := newAacgTestServer(t, upstream)
	s.registerAacgMediaHosts("127.0.0.1")

	mas := upstream.URL + "/mas.m3u8"
	enc := upstream.URL + "/enc/list.m3u8"
	encDead := upstream.URL + "/encdead/list.m3u8"
	br := upstream.URL + "/br/list.m3u8"

	target := "/api/aacg/probe?" + url.Values{"url": {mas, enc, encDead, br}}.Encode()
	code, body := aacgGetJSON(t, s.handleAacgProbe, target)
	if code != http.StatusOK {
		t.Fatalf("probe status = %d, body = %v", code, body)
	}
	aacgWantString(t, body, "url", mas)
	aacgWantStrings(t, body, "urls", mas, enc, br, encDead)
	aacgWantStrings(t, body, "playable", mas, enc, br)

	mu.Lock()
	defer mu.Unlock()
	if got := ranges["/hi-0.ts"]; got != "bytes=0-1023" {
		t.Fatalf("variant segment Range = %q, want bytes=0-1023", got)
	}
	if got := ranges["/br/b-0.ts"]; got != "bytes=10-109" {
		t.Fatalf("byterange segment Range = %q, want bytes=10-109", got)
	}
	if got := ranges["/enc/k.bin"]; got != "" {
		t.Fatalf("key Range = %q, want none (small full fetch)", got)
	}
	if _, hit := ranges["/encdead/k.bin"]; !hit {
		t.Fatal("dead key was not requested")
	}
	if _, hit := ranges["/lo.m3u8"]; hit {
		t.Fatal("low-bandwidth variant fetched, want highest only")
	}
}

// aacgTestEncryptImage 复刻站点图片混淆（AES-128-CBC + PKCS7），供代理解密测试用。
func aacgTestEncryptImage(t *testing.T, plain []byte) []byte {
	t.Helper()
	block, err := aes.NewCipher([]byte("f5d965df75336270"))
	if err != nil {
		t.Fatal(err)
	}
	padding := aes.BlockSize - len(plain)%aes.BlockSize
	padded := append(append([]byte(nil), plain...), bytes.Repeat([]byte{byte(padding)}, padding)...)
	encrypted := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, []byte("97b60394abc2fbe1")).CryptBlocks(encrypted, padded)
	return encrypted
}

func TestAacgImageHandler(t *testing.T) {
	jpeg := []byte{0xFF, 0xD8, 0xFF, 0xE0, 'J', 'F', 'I', 'F', 1, 2, 3}
	encrypted := aacgTestEncryptImage(t, jpeg)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cover.jpeg":
			w.Write(encrypted)
		case "/no-image.bin":
			fmt.Fprint(w, "not an image")
		default:
			t.Errorf("unexpected image request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	s := newAacgTestServer(t, upstream)

	target := "/api/aacg/image?" + url.Values{"url": {upstream.URL + "/cover.jpeg"}}.Encode()
	rec := httptest.NewRecorder()
	s.handleAacgImage(rec, httptest.NewRequest(http.MethodGet, target, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Fatalf("Content-Type = %q, want image/jpeg", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=86400" {
		t.Fatalf("Cache-Control = %q, want public, max-age=86400", cc)
	}
	if !bytes.Equal(rec.Body.Bytes(), jpeg) {
		t.Fatalf("body = %x, want %x", rec.Body.Bytes(), jpeg)
	}

	// 缺少 url → 400
	code, _ := aacgGetJSON(t, s.handleAacgImage, "/api/aacg/image")
	if code != http.StatusBadRequest {
		t.Fatalf("missing url status = %d, want 400", code)
	}

	// 上游返回无法识别的载荷 → 502
	garbage := "/api/aacg/image?" + url.Values{"url": {upstream.URL + "/no-image.bin"}}.Encode()
	code, _ = aacgGetJSON(t, s.handleAacgImage, garbage)
	if code != http.StatusBadGateway {
		t.Fatalf("unrecognized payload status = %d, want 502", code)
	}
}

func TestAacgInvalidateOnFailure(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(upstream.Close)
	s := newAacgTestServer(t, upstream)

	code, _ := aacgGetJSON(t, s.handleAacgHome, "/api/aacg/home")
	if code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", code)
	}
	if s.aacgTarget.URL != "" || !s.aacgAt.IsZero() {
		t.Fatalf("target cache not invalidated: %+v @ %v", s.aacgTarget, s.aacgAt)
	}
}

func TestAacgClientUnavailable(t *testing.T) {
	s := &Server{}
	for name, h := range map[string]http.HandlerFunc{
		"home":       s.handleAacgHome,
		"categories": s.handleAacgCategories,
		"feed":       s.handleAacgFeed,
		"search":     s.handleAacgSearch,
		"article":    s.handleAacgArticle,
		"image":      s.handleAacgImage,
		"probe":      s.handleAacgProbe,
	} {
		code, _ := aacgGetJSON(t, h, "/api/aacg/"+name)
		if code != http.StatusServiceUnavailable {
			t.Fatalf("%s status = %d, want 503", name, code)
		}
	}
}

// 发现链路持续瞬断时的旧目标兜底：缓存过期后重发现失败，会话内旧目标若经
// Check 校验仍为可识别首页，则刷新缓存续用；旧目标不可用时返回原始发现错误。
func TestAacgUsableTargetStaleFallback(t *testing.T) {
	newStaleServer := func(t *testing.T, upstream *httptest.Server, stale string) *Server {
		t.Helper()
		client, err := aacg.New(aacg.Options{
			EntryURL:  upstream.URL + "/entry",
			Transport: upstream.Client().Transport,
		})
		if err != nil {
			t.Fatal(err)
		}
		s := &Server{aacg: client}
		s.aacgTarget = aacg.Target{URL: stale}
		s.aacgAt = time.Now().Add(-2 * aacgTargetTTL)
		return s
	}

	t.Run("stale target still usable", func(t *testing.T) {
		upstream, hits := aacgTestFlakyUpstream(t)
		s := newStaleServer(t, upstream, upstream.URL+"/")
		target, err := s.aacgUsableTarget(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if target.URL != upstream.URL+"/" {
			t.Fatalf("target = %+v, want stale %s", target, upstream.URL+"/")
		}
		if time.Since(s.aacgAt) >= aacgTargetTTL {
			t.Fatalf("stale fallback did not refresh aacgAt: %v", s.aacgAt)
		}
		if hits("/entry") < 2 {
			t.Fatalf("entry hits = %d, want discovery retries before fallback", hits("/entry"))
		}
		if hits("/") != 1 {
			t.Fatalf("stale verify hits = %d, want 1", hits("/"))
		}
	})

	t.Run("stale target unusable", func(t *testing.T) {
		upstream, hits := aacgTestFlakyUpstream(t)
		s := newStaleServer(t, upstream, upstream.URL+"/missing")
		target, err := s.aacgUsableTarget(context.Background())
		if err == nil || !strings.Contains(err.Error(), "aacg discover") {
			t.Fatalf("err = %v, want discovery failure", err)
		}
		if target.URL != "" {
			t.Fatalf("target = %+v, want empty on failure", target)
		}
		if hits("/entry") < 2 {
			t.Fatalf("entry hits = %d, want discovery retries before fallback", hits("/entry"))
		}
		if hits("/missing") != 1 {
			t.Fatalf("stale verify hits = %d, want 1", hits("/missing"))
		}
	})

	t.Run("stale target deduped against known list", func(t *testing.T) {
		upstream, hits := aacgTestFlakyUpstream(t)
		s := newStaleServer(t, upstream, upstream.URL+"/missing")
		s.aacgKnown = []aacg.Target{{URL: upstream.URL + "/missing"}}
		target, err := s.aacgUsableTarget(context.Background())
		if err == nil || target.URL != "" {
			t.Fatalf("target = %+v, err = %v, want discovery failure", target, err)
		}
		if hits("/missing") != 1 {
			t.Fatalf("stale verify hits = %d, want 1 (same URL deduped)", hits("/missing"))
		}
	})
}

// 镜像列表持久化：写回可读回；损坏/非法条目按无缓存或跳过处理。
func TestAacgTargetsPersistence(t *testing.T) {
	useTempDataDir(t)
	saved := []aacg.Target{
		{Name: "主站", URL: "https://a.example.invalid/", Badge: "推荐访问", Kind: "primary"},
		{Name: "备站", URL: "http://b.example.invalid/", Kind: "backup"},
	}
	saveAacgTargets(saved)
	if got := loadAacgTargets(); !reflect.DeepEqual(got, saved) {
		t.Fatalf("targets = %+v, want %+v", got, saved)
	}

	// 手改/损坏的文件：非法条目跳过，非 JSON 整体视为无缓存。
	path, err := aacgTargetsFile()
	if err != nil {
		t.Fatal(err)
	}
	raw := `{"targets":[{"name":"bad","url":"file:///etc/passwd"},{"name":"odd","url":"/relative"},{"name":"ok","url":"https://c.example.invalid/"}]}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadAacgTargets(); len(got) != 1 || got[0].URL != "https://c.example.invalid/" {
		t.Fatalf("filtered targets = %+v, want one https entry", got)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadAacgTargets(); got != nil {
		t.Fatalf("corrupt cache = %+v, want nil", got)
	}
}

// 冷启动兜底（模拟重启后内存缓存为空）：发现链路瞬断时回退到持久化列表中
// 仍可用的镜像，并刷新会话内目标缓存。
func TestAacgUsableTargetColdStartFallback(t *testing.T) {
	useTempDataDir(t)
	upstream, hits := aacgTestFlakyUpstream(t)
	client, err := aacg.New(aacg.Options{
		EntryURL:  upstream.URL + "/entry",
		Transport: upstream.Client().Transport,
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{aacg: client}
	s.aacgKnown = []aacg.Target{{Name: "恢复", URL: upstream.URL + "/", Kind: "primary"}}

	target, err := s.aacgUsableTarget(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if target.URL != upstream.URL+"/" {
		t.Fatalf("target = %+v, want known %s", target, upstream.URL+"/")
	}
	if s.aacgTarget.URL != target.URL || time.Since(s.aacgAt) >= aacgTargetTTL {
		t.Fatalf("known fallback did not refresh target cache: %+v @ %v", s.aacgTarget, s.aacgAt)
	}
	if hits("/entry") < 2 {
		t.Fatalf("entry hits = %d, want discovery retries before fallback", hits("/entry"))
	}
	if hits("/") != 1 {
		t.Fatalf("known verify hits = %d, want 1", hits("/"))
	}
}

// 发现链路完整可用时：逐个校验发现出的目标（不可用的跳过），选中后写回会话
// 缓存与持久化列表（跨重启兜底的数据来源）。
func TestAacgUsableTargetPersistsDiscovery(t *testing.T) {
	useTempDataDir(t)
	var mu sync.Mutex
	var paths []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/entry":
			fmt.Fprint(w, aacgTestForwardPage)
		case "/landing":
			fmt.Fprint(w, aacgTestDiscoveryPage(
				aacgTestRoute{Name: "主站", Value: "http://" + r.Host + "/missing", Badge: "推荐访问"},
				aacgTestRoute{Name: "备用线路", Value: "http://" + r.Host + "/home"},
			))
		case "/home":
			fmt.Fprint(w, aacgTestHomePage())
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	client, err := aacg.New(aacg.Options{
		EntryURL:  upstream.URL + "/entry",
		Transport: upstream.Client().Transport,
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{aacg: client}

	target, err := s.aacgUsableTarget(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if target.URL != upstream.URL+"/home" {
		t.Fatalf("target = %+v, want usable second route", target)
	}
	if s.aacgTarget != target || time.Since(s.aacgAt) >= aacgTargetTTL {
		t.Fatalf("target cache not set: %+v @ %v", s.aacgTarget, s.aacgAt)
	}
	want := []aacg.Target{
		{Name: "主站", URL: upstream.URL + "/missing", Badge: "推荐访问", Kind: "primary"},
		{Name: "备用线路", URL: upstream.URL + "/home", Kind: "primary"},
	}
	if !reflect.DeepEqual(s.aacgKnown, want) {
		t.Fatalf("known = %+v, want %+v", s.aacgKnown, want)
	}
	if got := loadAacgTargets(); !reflect.DeepEqual(got, want) {
		t.Fatalf("persisted = %+v, want %+v", got, want)
	}
	mu.Lock()
	got := append([]string(nil), paths...)
	mu.Unlock()
	aacgWantPaths(t, got, "/entry", "/landing", "/missing", "/home")
}

// home 抓取失败后的自愈：失效旧镜像缓存 → 重新发现 → 校验出可用新镜像后
// 重试内容抓取一次；响应 site 与目标缓存都指向新镜像。
func TestAacgHomeFreshTargetRetry(t *testing.T) {
	useTempDataDir(t)
	var mu sync.Mutex
	var paths []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/entry":
			fmt.Fprint(w, aacgTestForwardPage)
		case "/landing":
			fmt.Fprint(w, aacgTestDiscoveryPage(
				aacgTestRoute{Name: "主站", Value: "http://" + r.Host + "/category/dead/", Badge: "推荐访问"},
				aacgTestRoute{Name: "备用线路", Value: "http://" + r.Host + "/"},
			))
		case "/category/dead/":
			w.WriteHeader(http.StatusInternalServerError)
		case "/":
			fmt.Fprint(w, aacgTestHomePage())
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.Close)
	client, err := aacg.New(aacg.Options{
		EntryURL:  upstream.URL + "/entry",
		Transport: upstream.Client().Transport,
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{aacg: client}
	s.aacgTarget = aacg.Target{URL: upstream.URL + "/category/dead/"}
	s.aacgAt = time.Now()

	code, body := aacgGetJSON(t, s.handleAacgHome, "/api/aacg/home")
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %v", code, body)
	}
	aacgWantString(t, body, "site", upstream.URL+"/")
	aacgWantItems(t, body, 1)

	// 重试成功：目标缓存指向新镜像且未再被失效。
	if s.aacgTarget.URL != upstream.URL+"/" || time.Since(s.aacgAt) >= aacgTargetTTL {
		t.Fatalf("target cache = %+v @ %v, want fresh root target", s.aacgTarget, s.aacgAt)
	}
	mu.Lock()
	got := append([]string(nil), paths...)
	mu.Unlock()
	aacgWantPaths(t, got, "/category/dead/", "/entry", "/landing", "/category/dead/", "/", "/")
}

// 旧镜像域名兜底：feed 的 url 指向已轮换的旧主机时，把主机改写到当前镜像
// 重试一次；同源失败不做重复请求，重试仍失败照常 502。
func TestAacgFeedRebaseRetry(t *testing.T) {
	var deadMu sync.Mutex
	deadHits := 0
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		deadMu.Lock()
		deadHits++
		deadMu.Unlock()
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(dead.Close)

	upstream, paths := aacgTestUpstream(t, map[string]string{
		"/category/news/": aacgTestPage(aacgTestArchive(aacgTestBreadcrumb, aacgTestCardOne, aacgTestPageNav(aacgTestCategoryInfo, aacgTestCategoryNav))),
	})
	s := newAacgTestServer(t, upstream)

	// 旧主机 500 → 改写主机到当前镜像 → 重试成功。
	target := "/api/aacg/feed?" + url.Values{"url": {dead.URL + "/category/news/"}, "page": {"1"}}.Encode()
	code, body := aacgGetJSON(t, s.handleAacgFeed, target)
	if code != http.StatusOK {
		t.Fatalf("status = %d, body = %v", code, body)
	}
	aacgWantString(t, body, "title", "News")
	aacgWantItems(t, body, 1)

	// 同源失败（无改写空间）不重复请求；改写后仍失败照常 502。
	sameHost := "/api/aacg/feed?" + url.Values{"url": {upstream.URL + "/category/gone/"}}.Encode()
	if code, _ = aacgGetJSON(t, s.handleAacgFeed, sameHost); code != http.StatusBadGateway {
		t.Fatalf("same-host status = %d, want 502", code)
	}
	retryFails := "/api/aacg/feed?" + url.Values{"url": {dead.URL + "/category/void/"}}.Encode()
	if code, _ = aacgGetJSON(t, s.handleAacgFeed, retryFails); code != http.StatusBadGateway {
		t.Fatalf("retry-fail status = %d, want 502", code)
	}

	deadMu.Lock()
	hits := deadHits
	deadMu.Unlock()
	if hits != 2 {
		t.Fatalf("dead host hits = %d, want 2 (one per dead-host request)", hits)
	}
	aacgWantPaths(t, paths(), "/category/news/", "/category/gone/", "/category/void/")
}
