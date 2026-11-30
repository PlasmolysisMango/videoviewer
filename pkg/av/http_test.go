package av

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOpenStreamRangeAndReferer(t *testing.T) {
	var gotRange, gotReferer string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRange = r.Header.Get("Range")
		gotReferer = r.Header.Get("Referer")
		w.Header().Set("Content-Range", "bytes 100-199/1000")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write([]byte("0123456789"))
	}))
	defer srv.Close()

	hc, _ := NewHTTPClient(Options{})
	resp, err := hc.OpenStream(context.Background(), srv.URL+"/get_video.mp4", "https://example.com/", "bytes=100-")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		t.Errorf("status=%d", resp.StatusCode)
	}
	if gotRange != "bytes=100-" || gotReferer != "https://example.com/" {
		t.Errorf("range=%q referer=%q", gotRange, gotReferer)
	}
	b, _ := io.ReadAll(resp.Body)
	if string(b) != "0123456789" {
		t.Errorf("body=%q", b)
	}
}

func TestOpenStreamErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "gone", http.StatusNotFound)
	}))
	defer srv.Close()

	hc, _ := NewHTTPClient(Options{})
	resp, err := hc.OpenStream(context.Background(), srv.URL+"/x.mp4", "", "")
	if resp != nil {
		resp.Body.Close()
		t.Error("非 2xx 不应返回 response")
	}
	var he *HTTPError
	if !errors.As(err, &he) || he.Status != http.StatusNotFound {
		t.Fatalf("期望 404 HTTPError，得到 %v", err)
	}
}
