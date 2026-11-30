package av

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func mp4Server(t *testing.T, data []byte, honorRange bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		if honorRange {
			http.ServeContent(w, r, "v.mp4", time.Unix(0, 0), bytes.NewReader(data))
			return
		}
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newDirectClient(t *testing.T) *HTTPClient {
	t.Helper()
	hc, err := NewHTTPClient(Options{})
	if err != nil {
		t.Fatal(err)
	}
	return hc
}

func TestDownloadDirectFresh(t *testing.T) {
	data := []byte("0123456789abcdefghij")
	srv := mp4Server(t, data, true)
	dst := filepath.Join(t.TempDir(), "X-1.mp4")

	var lastDone, lastTotal int
	size, ctype, err := downloadDirect(context.Background(), newDirectClient(t), Stream{URL: srv.URL + "/v.mp4"}, dst,
		DownloadOptions{Progress: func(done, total int) { lastDone, lastTotal = done, total }})
	if err != nil {
		t.Fatal(err)
	}
	if size != int64(len(data)) {
		t.Errorf("size=%d", size)
	}
	if isPlaylistContentType(ctype) || ctype != "video/mp4" {
		t.Errorf("ctype=%q", ctype)
	}
	got, _ := os.ReadFile(dst)
	if !bytes.Equal(got, data) {
		t.Errorf("落盘内容错误: %q", got)
	}
	if lastDone != 100 || lastTotal != 100 {
		t.Errorf("进度应为 100/100，得到 %d/%d", lastDone, lastTotal)
	}
	if _, err := os.Stat(dst + partSuffix); !os.IsNotExist(err) {
		t.Error("part 文件应已删除")
	}
}

func TestDownloadDirectResumeWithRange(t *testing.T) {
	data := []byte("0123456789abcdefghij")
	dir := t.TempDir()
	dst := filepath.Join(dir, "X-2.mp4")
	part := dst + partSuffix
	if err := os.WriteFile(part, data[:10], 0o644); err != nil {
		t.Fatal(err)
	}

	var gotRange string
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRange = r.Header.Get("Range")
		w.Header().Set("Content-Type", "video/mp4")
		http.ServeContent(w, r, "v.mp4", time.Unix(0, 0), bytes.NewReader(data))
	}))
	defer proxy.Close()

	size, _, err := downloadDirect(context.Background(), newDirectClient(t), Stream{URL: proxy.URL + "/v.mp4"}, dst, DownloadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if gotRange != "bytes=10-" {
		t.Errorf("Range=%q", gotRange)
	}
	if size != int64(len(data)) {
		t.Errorf("size=%d", size)
	}
	got, _ := os.ReadFile(dst)
	if !bytes.Equal(got, data) {
		t.Errorf("续传后内容错误: %q", got)
	}
}

func TestDownloadDirectServerIgnoresRange(t *testing.T) {
	data := []byte("0123456789abcdefghij")
	srv := mp4Server(t, data, false)
	dir := t.TempDir()
	dst := filepath.Join(dir, "X-3.mp4")
	if err := os.WriteFile(dst+partSuffix, []byte("stale-prefix"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, _, err := downloadDirect(context.Background(), newDirectClient(t), Stream{URL: srv.URL + "/v.mp4"}, dst, DownloadOptions{}); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(dst)
	if !bytes.Equal(got, data) {
		t.Errorf("上游忽略 Range 时应整文件重写: %q", got)
	}
}

func TestDownloadDirectPlaylistFallbackSignal(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		_, _ = w.Write([]byte("#EXTM3U\n#EXTINF:1,\nseg.ts\n"))
	}))
	defer srv.Close()

	dst := filepath.Join(t.TempDir(), "X-4.mp4")
	_, ctype, err := downloadDirect(context.Background(), newDirectClient(t), Stream{URL: srv.URL + "/v.mp4"}, dst, DownloadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !isPlaylistContentType(ctype) {
		t.Fatalf("应识别 mpegurl，ctype=%q", ctype)
	}
}

func TestIsHLSURL(t *testing.T) {
	cases := map[string]bool{
		"https://x/a.m3u8":          true,
		"https://x/a.m3u8?token=1":  true,
		"https://x/a.M3U8":          true,
		"https://x/video.mp4":       false,
		"https://x/playlist.m3u8/x": false,
	}
	for in, want := range cases {
		if got := isHLSURL(in); got != want {
			t.Errorf("isHLSURL(%q)=%v 期望 %v", in, got, want)
		}
	}
}
