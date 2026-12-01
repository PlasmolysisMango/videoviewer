package goserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"videoviewer/pkg/javdb"
)

func TestPrewarmRunEndpoint(t *testing.T) {
	rec := httptest.NewRecorder()
	(&Server{}).handlePrewarmRun(rec, httptest.NewRequest(http.MethodPost, "/api/subtitles/prewarm/run", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil scheduler status=%d body=%s", rec.Code, rec.Body)
	}

	s := &Server{}
	s.prewarm = newPrewarmScheduler(s)
	rec = httptest.NewRecorder()
	s.handlePrewarmRun(rec, httptest.NewRequest(http.MethodPost, "/api/subtitles/prewarm/run", nil))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	// A second trigger while one is pending must stay idempotent.
	rec = httptest.NewRecorder()
	s.handlePrewarmRun(rec, httptest.NewRequest(http.MethodPost, "/api/subtitles/prewarm/run", nil))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("repeat status=%d body=%s", rec.Code, rec.Body)
	}
}

func newPrewarmTestServer(t *testing.T) *Server {
	t.Helper()
	client, err := javdb.New(javdb.WithSites("https://javdb.com"))
	if err != nil {
		t.Fatal(err)
	}
	return &Server{sync: testSyncManager(t), javdb: client}
}

func TestPrewarmRoundRequiresLogin(t *testing.T) {
	s := newPrewarmTestServer(t)
	if err := s.prewarmRound(context.Background(), func(int, int) {}); !errors.Is(err, errPrewarmAuth) {
		t.Fatalf("prewarm round err=%v, want errPrewarmAuth", err)
	}
}

func TestPrewarmRoundReportsAuthRequiredWithoutRetrying(t *testing.T) {
	s := newPrewarmTestServer(t)
	p := newPrewarmScheduler(s)
	t.Cleanup(p.end)
	p.runRound()
	st := p.snapshot()
	if st.State != "auth_required" || st.LastError == "" || st.NextRunAt == "" {
		t.Fatalf("status=%+v", st)
	}
}

func TestPrewarmStartReportsAuthRequired(t *testing.T) {
	s := newPrewarmTestServer(t)
	settings := s.sync.Settings()
	settings.PrewarmEnabled = true
	s.sync.SetSettings(settings)
	p := newPrewarmScheduler(s)
	p.Start()
	t.Cleanup(p.Stop)
	deadline := time.Now().Add(3 * time.Second)
	for p.snapshot().State != "auth_required" {
		if time.Now().After(deadline) {
			t.Fatalf("status never reached auth_required: %+v", p.snapshot())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestPrewarmDisableClearsFinishedState(t *testing.T) {
	s := newPrewarmTestServer(t)
	p := newPrewarmScheduler(s)
	t.Cleanup(p.end)
	p.runRound()
	if st := p.snapshot(); st.State != "auth_required" {
		t.Fatalf("status=%+v, want auth_required", st)
	}
	p.setEnabled(false)
	if st := p.snapshot(); st.State != "idle" || st.LastError != "" || st.Done != 0 || st.Total != 0 {
		t.Fatalf("status after disable=%+v, want cleared idle", st)
	}
}

func TestPrewarmRoundStopsWhenDisabled(t *testing.T) {
	client, err := javdb.New(javdb.WithSites("https://javdb.com"), javdb.WithCookie("session=test"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{sync: testSyncManager(t), javdb: client}
	// Default settings keep prewarm disabled, so a logged-in round must stop
	// before scanning any TOP250 page.
	err = s.prewarmRound(context.Background(), func(int, int) {})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("prewarm round err=%v, want context.Canceled", err)
	}
}

func TestSyncConfigExposesPrewarmProgress(t *testing.T) {
	s := newPrewarmTestServer(t)
	p := newPrewarmScheduler(s)
	s.prewarm = p
	t.Cleanup(p.end)
	p.update(func(st *prewarmStatus) {
		st.State = "running"
		st.Done, st.Total = 3, 10
		st.NextRunAt = "2026-12-01T12:00:00+08:00"
	})

	rec := httptest.NewRecorder()
	s.handleSyncConfigGet(rec, httptest.NewRequest(http.MethodGet, "/api/subtitles/sync/config", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("config status=%d body=%s", rec.Code, rec.Body)
	}
	var got struct {
		Prewarm prewarmStatus `json:"prewarm"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	if got.Prewarm.State != "running" || got.Prewarm.Done != 3 || got.Prewarm.Total != 10 ||
		got.Prewarm.LastError != "" || got.Prewarm.NextRunAt != "2026-12-01T12:00:00+08:00" {
		t.Fatalf("prewarm progress not exposed via /config: %+v", got.Prewarm)
	}
}
