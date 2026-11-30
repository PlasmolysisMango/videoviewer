package av

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const javggSearchFixture = `<html><body>
<div class="result-item"><article>
  <div class="image"><a href="/jav/fns-278/"><img src="https://javcode.net/fns-278.webp" alt="FNS-278"></a></div>
  <div class="details"><div class="title"><a href="/jav/fns-278/">FNS-278</a></div></div>
</article></div>
<div class="result-item"><article>
  <div class="image"><a href="/jav/fns-278-reduce-mosaic-ltx/"><img src="https://javcode.net/fns-278-ltx.webp" alt="FNS-278 Reduce Mosaic LTX"></a></div>
  <div class="details"><div class="title"><a href="/jav/fns-278-reduce-mosaic-ltx/">FNS-278 Reduce Mosaic LTX</a></div></div>
</article></div>
<div class="result-item"><article>
  <div class="image"><a href="/jav/other-999/"><img src="/o.jpg" alt="OTHER-999"></a></div>
  <div class="details"><div class="title"><a href="/jav/other-999/">OTHER-999</a></div></div>
</article></div>
</body></html>`

func javggPostFixture(embed string) string {
	return `<html><head><meta property="og:title" content="FNS-278 Reduce Mosaic LTX - Sample"></head><body>` +
		`<iframe class='metaframe rptss' id='playaa' src='` + embed + `' frameborder='0'></iframe>` +
		`<a href="/star/akari">Akari Tsumugi</a><a href="/genre/drama">Drama</a>` +
		`</body></html>`
}

// stubJavgg 提供 JavGG 搜索页、文章页（iframe 指向同一 stub 的 abjav 播放器）、
// abjav /api/stream 与 HLS 主播放列表。
func stubJavgg(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var hits []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits = append(hits, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		origin := "http://" + r.Host

		switch {
		case r.URL.Path == "/":
			_, _ = w.Write([]byte(javggSearchFixture))
		case strings.HasPrefix(r.URL.Path, "/page/"):
			_, _ = w.Write([]byte(`<html><body></body></html>`))
		case r.URL.Path == "/jav/fns-278/":
			_, _ = w.Write([]byte(javggPostFixture(origin + "/e/normalCode")))
		case r.URL.Path == "/jav/fns-278-reduce-mosaic-ltx/":
			_, _ = w.Write([]byte(javggPostFixture(origin + "/e/ltxCode")))
		case strings.HasPrefix(r.URL.Path, "/e/"):
			_, _ = w.Write([]byte("<html>embed</html>"))
		case r.URL.Path == "/api/stream":
			body, _ := io.ReadAll(r.Body)
			filecode := "normalCode"
			if strings.Contains(string(body), "ltxCode") {
				filecode = "ltxCode"
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"streaming_url":%q}`, origin+"/hls/"+filecode+"/master.m3u8?token=abc")
		case strings.HasPrefix(r.URL.Path, "/hls/") && strings.HasSuffix(r.URL.Path, "/master.m3u8"):
			_, _ = w.Write([]byte("#EXTM3U\n" +
				"#EXT-X-STREAM-INF:BANDWIDTH=900000,RESOLUTION=854x480\nindex_480.m3u8?token=abc\n" +
				"#EXT-X-STREAM-INF:BANDWIDTH=2600000,RESOLUTION=1920x1080\nindex_1080.m3u8?token=abc\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func newJavggTestSource(t *testing.T, srv *httptest.Server) *JavggSource {
	t.Helper()
	hc, err := NewHTTPClient(Options{})
	if err != nil {
		t.Fatalf("http client: %v", err)
	}
	src := NewJavggSource(hc, srv.URL)
	src.abjavBase = srv.URL
	src.abjavHost = "127.0.0.1"
	return src
}

// TestJavggSearchAndProbe 验证搜索解析与 LTX/普通版两种文章归纳为变体。
func TestJavggSearchAndProbe(t *testing.T) {
	srv, _ := stubJavgg(t)
	src := newJavggTestSource(t, srv)

	videos, err := src.Search(context.Background(), Query{Keyword: "FNS-278"})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(videos) != 3 {
		t.Fatalf("videos = %d, want 3", len(videos))
	}
	if videos[0].Code != "FNS-278" || videos[0].Source != "javgg" {
		t.Fatalf("bad first video: %+v", videos[0])
	}
	if videos[1].Title != "Reduce Mosaic LTX" {
		t.Fatalf("ltx title = %q", videos[1].Title)
	}
	if videos[1].CoverURL != "https://javcode.net/fns-278-ltx.webp" {
		t.Fatalf("cover = %q", videos[1].CoverURL)
	}

	res, err := src.Probe(context.Background(), "FNS-278")
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	var kinds []string
	for _, v := range res.Variants {
		kinds = append(kinds, v.Kind)
	}
	if got := strings.Join(kinds, ","); got != "ltx,normal" {
		t.Fatalf("variants = %s, want ltx,normal", got)
	}

	if _, err := src.Probe(context.Background(), "ZZZ-999"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("probe unknown code err = %v, want ErrNotFound", err)
	}
}

// TestJavggResolveVariant 验证 ltx/normal 分别解析对应文章，且流带 LTX 标记。
func TestJavggResolveVariant(t *testing.T) {
	srv, _ := stubJavgg(t)
	src := newJavggTestSource(t, srv)

	ltxStreams, err := src.ResolveVariant(context.Background(), "FNS-278", "ltx")
	if err != nil {
		t.Fatalf("resolve ltx: %v", err)
	}
	if len(ltxStreams) != 2 {
		t.Fatalf("ltx streams = %d, want 2", len(ltxStreams))
	}
	for _, s := range ltxStreams {
		if !s.LTX || !s.Uncensored || s.Format != "hls" || s.Source != "javgg" {
			t.Fatalf("bad ltx stream: %+v", s)
		}
		if !strings.Contains(s.URL, "/hls/ltxCode/") {
			t.Fatalf("ltx stream url = %s, want ltxCode master", s.URL)
		}
	}

	normalStreams, err := src.ResolveVariant(context.Background(), "FNS-278", "normal")
	if err != nil {
		t.Fatalf("resolve normal: %v", err)
	}
	if len(normalStreams) != 2 {
		t.Fatalf("normal streams = %d, want 2", len(normalStreams))
	}
	for _, s := range normalStreams {
		if s.LTX || s.Uncensored {
			t.Fatalf("normal stream flagged ltx: %+v", s)
		}
		if !strings.Contains(s.URL, "/hls/normalCode/") {
			t.Fatalf("normal stream url = %s, want normalCode master", s.URL)
		}
	}

	all, err := src.Resolve(context.Background(), "FNS-278")
	if err != nil {
		t.Fatalf("resolve all: %v", err)
	}
	if len(all) != 4 {
		t.Fatalf("all streams = %d, want 4 (normal+ltx)", len(all))
	}

	if _, err := src.ResolveVariant(context.Background(), "FNS-278", "cnsub"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cnsub err = %v, want ErrNotFound", err)
	}
}

// TestJavggDetail 验证详情页元数据解析。
func TestJavggDetail(t *testing.T) {
	srv, _ := stubJavgg(t)
	src := newJavggTestSource(t, srv)

	v, err := src.Detail(context.Background(), "fns-278")
	if err != nil {
		t.Fatalf("detail: %v", err)
	}
	if v.Code != "FNS-278" || v.Source != "javgg" {
		t.Fatalf("bad detail: %+v", v)
	}
	if len(v.Actresses) != 1 || v.Actresses[0] != "Akari Tsumugi" {
		t.Fatalf("actresses = %v", v.Actresses)
	}
	if len(v.Tags) != 1 || v.Tags[0] != "Drama" {
		t.Fatalf("tags = %v", v.Tags)
	}
}

// TestJavggLTX 验证 LTX 枚举只保留 LTX 文章、按番号去重且分页请求正确。
func TestJavggLTX(t *testing.T) {
	srv, hits := stubJavgg(t)
	src := newJavggTestSource(t, srv)

	videos, err := src.LTX(context.Background(), Query{Page: 1, Limit: 10})
	if err != nil {
		t.Fatalf("ltx: %v", err)
	}
	if len(videos) != 1 {
		t.Fatalf("videos = %d, want 1: %+v", len(videos), videos)
	}
	v := videos[0]
	if v.Code != "FNS-278" || v.Source != "javgg" {
		t.Fatalf("bad ltx video: %+v", v)
	}
	if v.Title != "Reduce Mosaic LTX" {
		t.Fatalf("title = %q", v.Title)
	}
	if !strings.HasSuffix(v.DetailURL, "/jav/fns-278-reduce-mosaic-ltx/") {
		t.Fatalf("detail = %q", v.DetailURL)
	}
	if v.CoverURL != "https://javcode.net/fns-278-ltx.webp" {
		t.Fatalf("cover = %q", v.CoverURL)
	}

	if !containsHit(*hits, "GET /?s=ltx") {
		t.Fatalf("未按 ltx 关键词请求: %v", *hits)
	}

	empty, err := src.LTX(context.Background(), Query{Page: 2, Limit: 10})
	if err != nil {
		t.Fatalf("ltx page2: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("page2 videos = %d, want 0", len(empty))
	}
	if !containsHit(*hits, "GET /page/2/?s=ltx") {
		t.Fatalf("未请求第 2 页: %v", *hits)
	}
}

func containsHit(hits []string, want string) bool {
	for _, h := range hits {
		if h == want {
			return true
		}
	}
	return false
}

// TestJavggIsLTX 覆盖 LTX 识别规则。
func TestJavggIsLTX(t *testing.T) {
	cases := []struct {
		slug, title string
		want        bool
	}{
		{"fns-278-reduce-mosaic-ltx", "FNS-278 Reduce Mosaic LTX", true},
		{"abc-123-ltx", "ABC-123", true},
		{"abc-123", "[LTX] [Reducing Mosaic] ABC-123", true},
		{"abc-123", "ABC-123 Decensored", true},
		{"abc-123", "ABC-123", false},
	}
	for _, c := range cases {
		if got := javggIsLTX(c.slug, c.title); got != c.want {
			t.Fatalf("javggIsLTX(%q,%q) = %v, want %v", c.slug, c.title, got, c.want)
		}
	}
}
