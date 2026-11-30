package goserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"videoviewer/pkg/av"
)

type avLTXStub struct {
	name   string
	videos []av.Video
	err    error
	page   int
	limit  int
}

func (s *avLTXStub) Name() string { return s.name }

func (s *avLTXStub) Search(context.Context, av.Query) ([]av.Video, error) {
	return nil, av.ErrNotImplemented
}

func (s *avLTXStub) Latest(context.Context, av.Query) ([]av.Video, error) {
	return nil, av.ErrNotImplemented
}

func (s *avLTXStub) Detail(context.Context, string) (*av.Video, error) {
	return nil, av.ErrNotFound
}

func (s *avLTXStub) Resolve(context.Context, string) ([]av.Stream, error) {
	return nil, av.ErrNoStream
}

func (s *avLTXStub) LTX(_ context.Context, q av.Query) ([]av.Video, error) {
	s.page, s.limit = q.Page, q.Limit
	if s.err != nil {
		return nil, s.err
	}
	return s.videos, nil
}

func TestHandleAVLTX(t *testing.T) {
	stub := &avLTXStub{
		name:   "javgg",
		videos: []av.Video{{Code: "FNS-278", Title: "Reduce Mosaic LTX", Source: "javgg"}},
	}
	client, err := av.NewClient(av.ClientOptions{Sources: []av.Source{stub}})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{av: client}

	w := httptest.NewRecorder()
	s.handleAVLTX(w, httptest.NewRequest(http.MethodGet, "/api/av/ltx?page=2&limit=5", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var resp struct {
		Videos  []av.Video `json:"videos"`
		Page    int        `json:"page"`
		Sources []string   `json:"sources"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Page != 2 || len(resp.Videos) != 1 || resp.Videos[0].Code != "FNS-278" {
		t.Fatalf("bad response: %+v", resp)
	}
	if len(resp.Sources) != 1 || resp.Sources[0] != "javgg" {
		t.Fatalf("sources = %v", resp.Sources)
	}
	if stub.page != 2 || stub.limit != 5 {
		t.Fatalf("stub got page=%d limit=%d, want 2/5", stub.page, stub.limit)
	}

	stub.err = fmt.Errorf("%w: blocked", av.ErrChallenge)
	w = httptest.NewRecorder()
	s.handleAVLTX(w, httptest.NewRequest(http.MethodGet, "/api/av/ltx", nil))
	if w.Code != http.StatusBadGateway {
		t.Fatalf("challenge status = %d, want 502", w.Code)
	}
}
