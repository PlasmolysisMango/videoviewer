package av

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// sextbFixture 是按 sextb 协议构造的本地站点桩：
// /ajax/search → JSON 命中；详情页 → filmId/pt/pk + btn-player；
// /ajax/player → XOR 加密的播放器 HTML；托管源返回可预检的 MP4 直链。
type sextbFixture struct {
	t         *testing.T
	challenge bool // 全站返回 Cloudflare 质询页（403）
	updating  bool // 详情页为「链接更新中」占位页
	gotForm   string
	gotXHR    string
	gotRef    string
}

const sextbTestPK = "testpk123"

func (f *sextbFixture) xorEncrypt(plain string) string {
	kb := []byte(sextbTestPK)
	b := []byte(plain)
	for i := range b {
		b[i] ^= kb[i%len(kb)]
	}
	return base64.StdEncoding.EncodeToString(b)
}

func (f *sextbFixture) detailHTML(ltx bool) string {
	btn := `<button class="btn btn-player" data-id="101">ST</button><button class="btn btn-player" data-id="999">VIP</button>`
	if !ltx {
		btn = `<button class="btn btn-player" data-id="102">TB</button>`
	}
	title := "FNS-278 原片测试"
	if ltx {
		title = "[LTX] [Reducing Mosaic] FNS-278 测试标题"
	}
	return `<!DOCTYPE html><html><head>
<meta property="og:title" content="` + title + `">
<meta property="og:image" content="/img/cover.jpg">
</head><body>
<script>var filmId = 12345;</script>
<script>window.__pt = "pt-token";</script>
<script>window.__pk = "` + sextbTestPK + `";</script>
` + btn + `
<a href="/genre/ltx-encode-s69gd8nr">LTX</a>
<a href="/pornstar/abc">演员甲</a>
</body></html>`
}

func (f *sextbFixture) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.challenge {
			w.Header().Set("Content-Type", "text/html; charset=UTF-8")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`<html><head><title>Checking your browser...</title></head><body>cf-turnstile</body></html>`))
			return
		}
		switch r.URL.Path {
		case "/ajax/search":
			if r.Method != http.MethodPost {
				http.Error(w, "method", http.StatusMethodNotAllowed)
				return
			}
			f.gotForm = r.FormValue("q") + "|" + r.FormValue("page")
			f.gotXHR = r.Header.Get("X-Requested-With")
			f.gotRef = r.Header.Get("Referer")
			_, _ = w.Write([]byte(`{"hits":[
				{"code":"fns-278","name":"FNS-278 原片测试","poster":"/img/n.jpg","runtimes":"121"},
				{"code":"fns-278-rm","name":"[LTX] [Reducing Mosaic] FNS-278 特殊无码测试","poster":"/img/rm.jpg","runtimes":120}
			],"totalPages":1}`))
		case "/fns-278":
			_, _ = w.Write([]byte(f.detailHTML(false)))
		case "/fns-278-rm":
			if f.updating {
				_, _ = w.Write([]byte(`<html><body><div class="coming-soon">please come back later</div></body></html>`))
				return
			}
			_, _ = w.Write([]byte(f.detailHTML(true)))
		case "/ajax/player":
			if err := r.ParseForm(); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			var iframe string
			switch r.FormValue("episode") {
			case "101":
				iframe = `<iframe src="/streamtape/v/abc"></iframe>`
			case "102":
				iframe = `<iframe src="/turboplayers/embed/xyz"></iframe>`
			default:
				_, _ = w.Write([]byte(`{"error":"bad episode"}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"player_enc": f.xorEncrypt(iframe)})
		case "/streamtape/e/abc", "/streamtape/v/abc":
			_, _ = w.Write([]byte(`<html><body><div id="robotlink"></div><script>
document.getElementById('robotlink').innerHTML = '/get_video' + ('?id=abc&token=tok').substring(0);
</script></body></html>`))
		case "/turboplayers/embed/xyz":
			_, _ = w.Write([]byte(`<html><body><script>var urlPlay = '\/video\/a.mp4';</script></body></html>`))
		case "/get_video", "/video/a.mp4":
			if rng := r.Header.Get("Range"); rng != "" {
				w.Header().Set("Content-Range", "bytes 0-0/100")
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write([]byte{0})
				return
			}
			_, _ = w.Write([]byte("mp4data"))
		case "/new-releases":
			_, _ = w.Write([]byte(`<html><body>
<div class="tray-item"><a href="/abc-123"><img data-src="/c1.jpg" alt="ABC-123 标题一"></a>
<span class="tray-item-code">ABC-123</span><span class="tray-item-runtime">90 min</span></div>
<div class="tray-item"><a href="/def-456"><img src="/c2.jpg" alt="DEF-456 标题二"></a>
<span class="tray-item-code">DEF-456</span><span class="tray-item-runtime">120 min</span></div>
</body></html>`))
		default:
			http.NotFound(w, r)
		}
	})
}

func newSextbSource(t *testing.T) (*SextbSource, *sextbFixture, *httptest.Server) {
	t.Helper()
	f := &sextbFixture{t: t}
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	hc, err := NewHTTPClient(Options{})
	if err != nil {
		t.Fatal(err)
	}
	return NewSextbSource(hc, srv.URL), f, srv
}

func TestSextbSearch(t *testing.T) {
	src, f, srv := newSextbSource(t)
	vids, err := src.Search(context.Background(), Query{Keyword: "FNS-278", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(vids) != 1 {
		t.Fatalf("同一番号应去重为 1 条，得到 %d: %+v", len(vids), vids)
	}
	v := vids[0]
	if v.Code != "FNS-278" || v.Source != "sextb" {
		t.Errorf("字段错误: %+v", v)
	}
	if v.DetailURL != srv.URL+"/fns-278" {
		t.Errorf("DetailURL=%q", v.DetailURL)
	}
	if v.CoverURL != srv.URL+"/img/n.jpg" {
		t.Errorf("CoverURL=%q", v.CoverURL)
	}
	if v.Duration.Minutes() != 121 {
		t.Errorf("Duration=%v", v.Duration)
	}
	if f.gotForm != "FNS-278|1" || f.gotXHR != "XMLHttpRequest" || f.gotRef != srv.URL+"/" {
		t.Errorf("搜索请求不对: form=%q xhr=%q ref=%q", f.gotForm, f.gotXHR, f.gotRef)
	}
}

// TestSextbLTX 验证 LTX 枚举只保留 -rm/标题标记的命中并去重。
func TestSextbLTX(t *testing.T) {
	src, f, srv := newSextbSource(t)
	vids, err := src.LTX(context.Background(), Query{Page: 1, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if f.gotForm != "ltx|1" {
		t.Errorf("搜索请求 form=%q, want ltx|1", f.gotForm)
	}
	if len(vids) != 1 {
		t.Fatalf("LTX 命中应为 1 条，得到 %d: %+v", len(vids), vids)
	}
	v := vids[0]
	if v.Code != "FNS-278" || v.Source != "sextb" {
		t.Errorf("字段错误: %+v", v)
	}
	if v.DetailURL != srv.URL+"/fns-278-rm" {
		t.Errorf("DetailURL=%q", v.DetailURL)
	}
	if v.CoverURL != srv.URL+"/img/rm.jpg" {
		t.Errorf("CoverURL=%q", v.CoverURL)
	}
	if !strings.Contains(v.Title, "特殊无码测试") {
		t.Errorf("Title=%q", v.Title)
	}
}

func TestSextbProbeVariants(t *testing.T) {
	src, _, _ := newSextbSource(t)
	p, err := src.Probe(context.Background(), "FNS-278")
	if err != nil {
		t.Fatal(err)
	}
	if p.Source != "sextb" || p.Code != "FNS-278" {
		t.Errorf("probe meta: %+v", p)
	}
	if len(p.Variants) != 2 {
		t.Fatalf("期望 ltx+normal，得到 %+v", p.Variants)
	}
	if p.Variants[0].Kind != "ltx" || p.Variants[0].Label != "LTX 无码" || !p.Variants[0].Available {
		t.Errorf("首个变体应为 ltx: %+v", p.Variants[0])
	}
	if p.Variants[1].Kind != "normal" || p.Variants[1].Label != "原片" {
		t.Errorf("第二个变体应为 normal: %+v", p.Variants[1])
	}
}

func TestSextbResolveVariantLTXViaStreamtape(t *testing.T) {
	src, _, srv := newSextbSource(t)
	streams, err := src.ResolveVariant(context.Background(), "FNS-278", "ltx")
	if err != nil {
		t.Fatal(err)
	}
	if len(streams) == 0 {
		t.Fatal("无流")
	}
	st := streams[0]
	if !st.LTX || st.Format != "mp4" || st.Source != "sextb" {
		t.Errorf("流标记错误: %+v", st)
	}
	if !strings.Contains(st.URL, "/get_video?") || !strings.Contains(st.URL, "id=abc") || !strings.Contains(st.URL, "stream=1") {
		t.Errorf("streamtape 直链重建错误: %s", st.URL)
	}
	if st.Referer != srv.URL+"/streamtape/e/abc" {
		t.Errorf("Referer=%q", st.Referer)
	}
}

func TestSextbResolveVariantNormalViaTurboplayers(t *testing.T) {
	src, _, srv := newSextbSource(t)
	streams, err := src.ResolveVariant(context.Background(), "FNS-278", "normal")
	if err != nil {
		t.Fatal(err)
	}
	if len(streams) == 0 {
		t.Fatal("无流")
	}
	st := streams[0]
	if st.LTX {
		t.Errorf("normal 变体不应标记 LTX: %+v", st)
	}
	if st.URL != srv.URL+"/video/a.mp4" {
		t.Errorf("turboplayers 直链=%q", st.URL)
	}
	if st.Referer != srv.URL+"/turboplayers/embed/xyz" {
		t.Errorf("Referer=%q", st.Referer)
	}
}

func TestSextbResolveMergesVariants(t *testing.T) {
	src, _, _ := newSextbSource(t)
	streams, err := src.Resolve(context.Background(), "FNS-278")
	if err != nil {
		t.Fatal(err)
	}
	if len(streams) != 2 {
		t.Fatalf("期望两条流（ltx+normal），得到 %d: %+v", len(streams), streams)
	}
	if !streams[0].LTX || streams[1].LTX {
		t.Errorf("顺序应为 ltx 优先: %+v", streams)
	}
}

func TestSextbChallengeMapsToErrChallenge(t *testing.T) {
	src, f, _ := newSextbSource(t)
	f.challenge = true
	if _, err := src.Probe(context.Background(), "FNS-278"); !errors.Is(err, ErrChallenge) {
		t.Fatalf("Probe 应返回 ErrChallenge，得到 %v", err)
	}
	if _, err := src.Search(context.Background(), Query{Keyword: "FNS-278"}); !errors.Is(err, ErrChallenge) {
		t.Fatalf("Search 应返回 ErrChallenge，得到 %v", err)
	}
}

func TestSextbUpdatingLinks(t *testing.T) {
	src, f, _ := newSextbSource(t)
	f.updating = true
	if _, err := src.ResolveVariant(context.Background(), "FNS-278", "ltx"); !errors.Is(err, ErrNoStream) {
		t.Fatalf("更新中页面应返回 ErrNoStream，得到 %v", err)
	}
}

func TestSextbLatest(t *testing.T) {
	src, _, srv := newSextbSource(t)
	vids, err := src.Latest(context.Background(), Query{})
	if err != nil {
		t.Fatal(err)
	}
	if len(vids) != 2 {
		t.Fatalf("期望 2 条，得到 %d", len(vids))
	}
	if vids[0].Code != "ABC-123" || vids[0].Title != "标题一" || vids[0].CoverURL != srv.URL+"/c1.jpg" {
		t.Errorf("首条解析错误: %+v", vids[0])
	}
	if vids[1].Code != "DEF-456" || vids[1].CoverURL != srv.URL+"/c2.jpg" {
		t.Errorf("次条解析错误: %+v", vids[1])
	}
}

func TestSextbDetail(t *testing.T) {
	src, _, srv := newSextbSource(t)
	v, err := src.Detail(context.Background(), "FNS-278")
	if err != nil {
		t.Fatal(err)
	}
	if v.Code != "FNS-278" {
		t.Errorf("code=%q", v.Code)
	}
	if v.CoverURL != "/img/cover.jpg" && v.CoverURL != srv.URL+"/img/cover.jpg" {
		t.Errorf("cover=%q", v.CoverURL)
	}
	if len(v.Tags) == 0 || len(v.Actresses) == 0 {
		t.Errorf("标签/演员未解析: tags=%v actresses=%v", v.Tags, v.Actresses)
	}
}

func TestSextbXORDecryptRoundTrip(t *testing.T) {
	plain := `<iframe src="https://example.com/x"></iframe>`
	enc := (&sextbFixture{}).xorEncrypt(plain)
	got, err := sextbXORDecrypt(enc, sextbTestPK)
	if err != nil {
		t.Fatal(err)
	}
	if got != plain {
		t.Fatalf("解密结果=%q", got)
	}
	if _, err := sextbXORDecrypt(enc, ""); err == nil {
		t.Error("空 key 应报错")
	}
}

func TestSextbConcatJS(t *testing.T) {
	got := sextbConcatJS(`'/get_video' + ('?id=abc').substring(0) + ('&x=1')`)
	if got != "/get_video?id=abc&x=1" {
		t.Fatalf("拼接结果=%q", got)
	}
	got = sextbConcatJS(`'abc' + ('defghi').substring(3)`)
	if got != "abcghi" {
		t.Fatalf("substring 结果=%q", got)
	}
}

func TestSextbOrderServersPrefersSupported(t *testing.T) {
	got := orderSextbServers([]sextbServer{
		{name: "DD", id: "1"},
		{name: "TB", id: "2"},
		{name: "ST", id: "3"},
		{name: "VIP", id: "4"},
	})
	if len(got) != 2 || got[0].name != "ST" || got[1].name != "TB" {
		t.Fatalf("排序/过滤错误: %+v", got)
	}
}

func TestSextbSameCodeHelpers(t *testing.T) {
	if !sameCode(hitCode(sextbHit{Name: "FNS-278 标题", Code: "fns-278-rm"}), "FNS-278") {
		t.Error("hitCode 应提取 FNS-278")
	}
	if !sextbIsLTX(sextbHit{Code: "fns-278-rm"}) {
		t.Error("-rm 应识别为 LTX")
	}
	if sextbIsLTX(sextbHit{Code: "fns-278", Name: "FNS-278 标题"}) {
		t.Error("普通命中不应识别为 LTX")
	}
	if got := sextbSlugBase("FNS-278-RM"); got != "fns-278" {
		t.Errorf("slugBase=%q", got)
	}
}
