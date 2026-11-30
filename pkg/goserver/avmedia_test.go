package goserver

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"videoviewer/pkg/av"
)

func TestAVMediaHostAllowlist(t *testing.T) {
	allowed := []string{
		"https://tapecontent.net/get_video?id=1",
		"https://abc.streamtape.net/e/x",
		"https://turboplayers.xyz/embed/1",
		"https://x.dsvplay.com/v",
	}
	s := &Server{imgClient: http.DefaultClient}
	for _, raw := range allowed {
		w := httptest.NewRecorder()
		if _, ok := s.hlsFetcher(w, raw); !ok {
			t.Errorf("%s 应被放行，状态 %d %s", raw, w.Code, w.Body.String())
		}
	}
	denied := []string{
		"https://evil.example/x.mp4",
		"https://streamtape.net.evil.com/x",
		"file:///etc/passwd",
	}
	for _, raw := range denied {
		w := httptest.NewRecorder()
		if _, ok := s.hlsFetcher(w, raw); ok {
			t.Errorf("%s 不应被放行", raw)
		}
		if w.Code != http.StatusForbidden && w.Code != http.StatusBadRequest {
			t.Errorf("%s 期望 4xx，得到 %d", raw, w.Code)
		}
	}
}

func TestWriteAVErrorMapping(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{fmt.Errorf("x: %w", av.ErrChallenge), http.StatusBadGateway},
		{fmt.Errorf("x: %w", av.ErrNotFound), http.StatusNotFound},
		{fmt.Errorf("x: %w", av.ErrNoStream), http.StatusNotFound},
		{fmt.Errorf("boom"), http.StatusInternalServerError},
	}
	for _, c := range cases {
		w := httptest.NewRecorder()
		writeAVError(w, c.err)
		if w.Code != c.want {
			t.Errorf("%v → %d 期望 %d", c.err, w.Code, c.want)
		}
	}
}
