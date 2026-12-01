package goserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"videoviewer/pkg/javdb"
)

// movieStub serves the app-API endpoints the detail page touches and counts
// magnet requests, so tests can assert lazy loading never hits the magnet
// endpoint.
func movieStub(t *testing.T) (*httptest.Server, *int32) {
	t.Helper()
	var magnetHits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v4/movies/yxY7kW":
			_, _ = w.Write([]byte(`{"success":1,"action":null,"message":null,"data":{"movie":{"id":"yxY7kW","number":"SSIS-001","title":"標題一"}}}`))
		case "/v1/movies/yxY7kW/magnets":
			atomic.AddInt32(&magnetHits, 1)
			_, _ = w.Write([]byte(`{"success":1,"action":null,"message":null,"data":{"magnets":[{"name":"SSIS-001 中字","hash":"abc123","size":"1073741824","cnsub":true,"hd":true,"files_count":1}]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &magnetHits
}

func newMovieTestServer(t *testing.T, upstream string) *Server {
	t.Helper()
	client, err := javdb.New(
		javdb.WithAPIBase(upstream),
		javdb.WithSites(),
		javdb.WithRateLimit(0),
		javdb.WithRetry(0, time.Millisecond),
		javdb.WithTimeout(5*time.Second),
	)
	if err != nil {
		t.Fatalf("javdb client: %v", err)
	}
	return &Server{javdb: client}
}

// magnets=0 serves metadata only and must not touch the magnet endpoint.
func TestHandleMovieWithoutMagnets(t *testing.T) {
	upstream, magnetHits := movieStub(t)
	s := newMovieTestServer(t, upstream.URL)

	rec := httptest.NewRecorder()
	s.handleMovie(rec, httptest.NewRequest(http.MethodGet, "/api/movie/yxY7kW?magnets=0", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status: %d body: %s", rec.Code, rec.Body.String())
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if _, ok := body["movie"]; !ok {
		t.Fatalf("missing movie: %s", rec.Body.String())
	}
	if _, ok := body["magnets"]; ok {
		t.Fatalf("magnets leaked into lazy response: %s", rec.Body.String())
	}
	if n := atomic.LoadInt32(magnetHits); n != 0 {
		t.Fatalf("magnet requests: %d, want 0", n)
	}
}

// The magnet endpoint is the lazy path: full list on expand, cached afterwards.
func TestHandleMagnetsLazyAndCached(t *testing.T) {
	upstream, magnetHits := movieStub(t)
	s := newMovieTestServer(t, upstream.URL)

	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		s.handleMagnets(rec, httptest.NewRequest(http.MethodGet, "/api/magnets/yxY7kW", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status: %d body: %s", rec.Code, rec.Body.String())
		}
		var body struct {
			Magnets []javdb.Magnet `json:"magnets"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(body.Magnets) != 1 || body.Magnets[0].Hash != "abc123" {
			t.Fatalf("magnets: %+v", body.Magnets)
		}
	}
	if n := atomic.LoadInt32(magnetHits); n != 1 {
		t.Fatalf("magnet requests: %d, want 1 (cached)", n)
	}
}
