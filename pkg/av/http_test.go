package av

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestPostFormEncodesAndInjectsCF(t *testing.T) {
	var got struct {
		method, ctype, referer, xhr, cookie, body string
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got.method = r.Method
		got.ctype = r.Header.Get("Content-Type")
		got.referer = r.Header.Get("Referer")
		got.xhr = r.Header.Get("X-Requested-With")
		got.cookie = r.Header.Get("Cookie")
		got.body = string(b)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	hc, err := NewHTTPClient(Options{
		CFCookies: map[string]CFCredential{
			hostOf(t, srv.URL): {Cookie: "cf_clearance=S", UA: "locked-ua"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	body, err := hc.PostForm(context.Background(), srv.URL+"/ajax/search", srv.URL+"/",
		url.Values{"q": {"FNS-278"}, "page": {"2"}},
		map[string]string{"X-Requested-With": "XMLHttpRequest"})
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != `{"ok":true}` {
		t.Errorf("body=%q", body)
	}
	if got.method != http.MethodPost {
		t.Errorf("method=%q", got.method)
	}
	if !strings.HasPrefix(got.ctype, "application/x-www-form-urlencoded") {
		t.Errorf("content-type=%q", got.ctype)
	}
	if got.referer != srv.URL+"/" || got.xhr != "XMLHttpRequest" {
		t.Errorf("headers referer=%q xhr=%q", got.referer, got.xhr)
	}
	if got.cookie != "cf_clearance=S" {
		t.Errorf("CF cookie 未注入: %q", got.cookie)
	}
	if got.body != "page=2&q=FNS-278" {
		t.Errorf("form 编码错误: %q", got.body)
	}
}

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
	resp, err := hc.OpenStream(context.Background(), srv.URL+"/get_video.mp4", "https://sextb.net/", "bytes=100-")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		t.Errorf("status=%d", resp.StatusCode)
	}
	if gotRange != "bytes=100-" || gotReferer != "https://sextb.net/" {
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
