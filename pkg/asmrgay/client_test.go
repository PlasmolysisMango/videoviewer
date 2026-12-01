package asmrgay

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func newTestClient(t *testing.T, bases ...string) *Client {
	t.Helper()
	client, err := New(Options{BaseURLs: bases, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return client
}

func writeEnvelope(t *testing.T, w http.ResponseWriter, data any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "message": "success", "data": data})
}

func TestListBuildsPathsAndCaches(t *testing.T) {
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/fs/list" {
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		var body struct {
			Path    string `json:"path"`
			Page    int    `json:"page"`
			PerPage int    `json:"per_page"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Path != "/asmr4/日南_canan" || body.Page != 2 || body.PerPage != 10 {
			t.Errorf("unexpected body %+v", body)
		}
		writeEnvelope(t, w, map[string]any{
			"content": []map[string]any{
				{"name": "2024", "is_dir": true, "size": 0, "modified": "2026-01-01T00:00:00Z", "type": 1},
				{"name": "x.m3u8", "is_dir": false, "size": 4809, "modified": "2026-01-02T00:00:00Z", "type": 2},
			},
			"total": 21,
		})
	}))
	defer upstream.Close()

	client := newTestClient(t, upstream.URL)
	page, err := client.List(context.Background(), "asmr4/日南_canan", 2, 10)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(page.Items) != 2 {
		t.Fatalf("items = %d", len(page.Items))
	}
	if page.Items[0].Path != "/asmr4/日南_canan/2024" || !page.Items[0].IsDir {
		t.Fatalf("dir item: %+v", page.Items[0])
	}
	if page.Items[1].Path != "/asmr4/日南_canan/x.m3u8" || page.Items[1].IsDir {
		t.Fatalf("file item: %+v", page.Items[1])
	}
	if page.Total != 21 || !page.HasNext {
		t.Fatalf("paging: total=%d hasNext=%v", page.Total, page.HasNext)
	}

	if _, err := client.List(context.Background(), "/asmr4/日南_canan", 2, 10); err != nil {
		t.Fatalf("List cached: %v", err)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("upstream hits = %d, want 1", got)
	}
}

func TestSearchUsesIndexedResults(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/fs/search" {
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		writeEnvelope(t, w, map[string]any{
			"content": []map[string]any{
				{"parent": "/asmr4/日南_canan/2024", "name": "[日南][2024-01-01]x.m3u8", "is_dir": false, "size": 4809, "type": 2},
				{"parent": "/asmr4", "name": "日南_canan", "is_dir": true, "size": 0, "type": 1},
			},
			"total": 2,
		})
	}))
	defer upstream.Close()

	client := newTestClient(t, upstream.URL)
	page, err := client.Search(context.Background(), "日南", 1, 20)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(page.Items) != 2 {
		t.Fatalf("items = %d", len(page.Items))
	}
	if page.Items[0].Path != "/asmr4/日南_canan/2024/[日南][2024-01-01]x.m3u8" {
		t.Fatalf("search path: %s", page.Items[0].Path)
	}
	if page.Items[1].Path != "/asmr4/日南_canan" || !page.Items[1].IsDir {
		t.Fatalf("search dir: %+v", page.Items[1])
	}
}

func TestSearchFallsBackToMountNames(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/fs/search":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 500, "message": "search not enabled"})
		case "/api/fs/list":
			var body struct {
				Path string `json:"path"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			switch body.Path {
			case "/":
				writeEnvelope(t, w, map[string]any{
					"content": []map[string]any{
						{"name": "asmr2", "is_dir": true, "type": 1},
						{"name": "asmr4", "is_dir": true, "type": 1},
					},
					"total": 2,
				})
			default:
				content := []map[string]any{
					{"name": "MOMOKA。", "is_dir": true, "type": 1},
				}
				if body.Path == "/asmr2" {
					content = append(content, map[string]any{"name": "日南_canan", "is_dir": true, "type": 1})
				}
				writeEnvelope(t, w, map[string]any{"content": content, "total": len(content)})
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	client := newTestClient(t, upstream.URL)
	page, err := client.Search(context.Background(), "日南", 1, 20)
	if err != nil {
		t.Fatalf("Search fallback: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].Path != "/asmr2/日南_canan" {
		t.Fatalf("fallback items: %+v", page.Items)
	}
}

func TestGetReturnsRawURLAndCaches(t *testing.T) {
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/fs/get" {
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		writeEnvelope(t, w, map[string]any{
			"name": "x.m3u8", "is_dir": false, "size": 4809, "type": 2,
			"raw_url": "https://media.example.com/a/x.m3u8",
		})
	}))
	defer upstream.Close()

	client := newTestClient(t, upstream.URL)
	item, err := client.Get(context.Background(), "/asmr4/a/x.m3u8")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if item.Path != "/asmr4/a/x.m3u8" || item.RawURL != "https://media.example.com/a/x.m3u8" {
		t.Fatalf("item: %+v", item)
	}
	if _, err := client.Get(context.Background(), "/asmr4/a/x.m3u8"); err != nil {
		t.Fatalf("Get cached: %v", err)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("upstream hits = %d, want 1", got)
	}
}

func TestMirrorFailover(t *testing.T) {
	var badHits, goodHits atomic.Int32
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		badHits.Add(1)
		http.Error(w, "bad gateway", http.StatusBadGateway)
	}))
	defer bad.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		goodHits.Add(1)
		writeEnvelope(t, w, map[string]any{"content": []map[string]any{}, "total": 0})
	}))
	defer good.Close()

	client := newTestClient(t, bad.URL, good.URL)
	if _, err := client.List(context.Background(), "/", 1, 30); err != nil {
		t.Fatalf("List failover: %v", err)
	}
	if badHits.Load() != 1 || goodHits.Load() != 1 {
		t.Fatalf("hits bad=%d good=%d", badHits.Load(), goodHits.Load())
	}
	// 后续请求优先使用上次成功的镜像。
	if _, err := client.List(context.Background(), "/asmr2", 1, 30); err != nil {
		t.Fatalf("List second: %v", err)
	}
	if badHits.Load() != 1 || goodHits.Load() != 2 {
		t.Fatalf("hits after switch bad=%d good=%d", badHits.Load(), goodHits.Load())
	}
}

func TestCleanPath(t *testing.T) {
	cases := map[string]string{
		"":                "/",
		"/":               "/",
		"asmr4/x":         "/asmr4/x",
		"/asmr4/../asmr2": "/asmr2",
		"/asmr4/日南_canan": "/asmr4/日南_canan",
	}
	for raw, want := range cases {
		got, err := CleanPath(raw)
		if err != nil || got != want {
			t.Fatalf("CleanPath(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	if _, err := CleanPath("/a\nb"); err == nil {
		t.Fatalf("expected newline rejected")
	}
}

func TestMediaFormat(t *testing.T) {
	cases := map[string]string{
		"x.m3u8": "hls",
		"X.MP4":  "mp4",
		"a.mp3":  "audio",
		"b.flac": "audio",
		"c.lrc":  "",
		"folder": "",
	}
	for name, want := range cases {
		if got := MediaFormat(name); got != want {
			t.Fatalf("MediaFormat(%q) = %q, want %q", name, got, want)
		}
	}
	if got := DisplayTitle("[日南][2024-01-01]地味な委員長.m3u8"); strings.HasSuffix(got, ".m3u8") {
		t.Fatalf("DisplayTitle kept extension: %q", got)
	}
}
