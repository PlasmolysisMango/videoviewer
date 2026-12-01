package goserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"videoviewer/pkg/av"
	"videoviewer/pkg/subsync"
)

type noopEngine struct{}

func (noopEngine) ProbeTools(context.Context) subsync.ToolStatus {
	return subsync.ToolStatus{Alass: true, FFmpeg: true, FFprobe: true, AlassVersion: "test"}
}
func (noopEngine) ExtractAudio(context.Context, subsync.Media, int, string) error { return nil }
func (noopEngine) Align(context.Context, string, string, string) (subsync.AlignOutcome, error) {
	return subsync.AlignOutcome{}, nil
}
func (noopEngine) AlignText(context.Context, string, string, string) (subsync.AlignOutcome, error) {
	return subsync.AlignOutcome{}, nil
}
func (noopEngine) Transcribe(context.Context, string, string) ([]subsync.Cue, error) {
	return nil, subsync.ErrASRUnavailable
}

type noToolsEngine struct{ noopEngine }

func (noToolsEngine) ProbeTools(context.Context) subsync.ToolStatus {
	return subsync.ToolStatus{ASRReason: "未配置"}
}

func testSyncManager(t *testing.T) *subsync.Manager {
	t.Helper()
	return testSyncManagerWith(t, noopEngine{})
}

func testSyncManagerWith(t *testing.T, eng subsync.Engine) *subsync.Manager {
	t.Helper()
	cache, err := subsync.NewCache(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	m := subsync.NewManager(eng, cache, t.TempDir(), subsync.DefaultSettings())
	t.Cleanup(m.Close)
	return m
}

func TestValidatePlaybackSource(t *testing.T) {
	cases := []struct {
		in, source, variant string
		ok                  bool
	}{
		{"missav|", "missav", "", true},
		{"?|", "", "", true},
		{"missav|ltx+uc+cn", "missav", "ltx", true},
		{"jable|uc", "jable", "uncensored", true},
		{"missav|xx", "", "", false},
		{"missav", "", "", false},
		{"missav|ltx+ltx", "", "", false},
		{"bad source|", "", "", false},
	}
	for _, c := range cases {
		src, variant, err := validatePlaybackSource(c.in)
		if (err == nil) != c.ok || (c.ok && (src != c.source || variant != c.variant)) {
			t.Fatalf("%q -> source=%q variant=%q err=%v", c.in, src, variant, err)
		}
	}
}

func TestSyncMappedVariants(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{"missav|", nil},
		{"missav|ltx+uc+cn", []string{"ltx", "uncensored", "cnsub"}},
		{"missav|cn", []string{"cnsub"}},
		{"?|uc+ltx", []string{"uncensored", "ltx"}},
		{"missav", nil},
	}
	for _, c := range cases {
		got := syncMappedVariants(c.in)
		if len(got) != len(c.want) {
			t.Fatalf("%q -> %v, want %v", c.in, got, c.want)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Fatalf("%q -> %v, want %v", c.in, got, c.want)
			}
		}
	}
}

func TestSyncConfigGet(t *testing.T) {
	m := testSyncManager(t)
	s := &Server{sync: m, syncToken: "s3cret-token"}
	rec := httptest.NewRecorder()
	s.handleSyncConfigGet(rec, httptest.NewRequest(http.MethodGet, "/api/subtitles/sync/config", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("config status=%d body=%s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "s3cret-token") {
		t.Fatalf("config leaked internal sync token: %s", rec.Body)
	}
	var got struct {
		AutoSyncEnabled bool `json:"auto_sync_enabled"`
		PrewarmEnabled  bool `json:"prewarm_enabled"`
		CacheLimitMB    int  `json:"cache_limit_mb"`
		ASREnabled      bool `json:"asr_enabled"`
		Tools           struct {
			Alass   bool `json:"alass"`
			FFmpeg  bool `json:"ffmpeg"`
			FFprobe bool `json:"ffprobe"`
		} `json:"tools"`
		Cache struct {
			LimitBytes int64 `json:"limit_bytes"`
		} `json:"cache"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	if !got.AutoSyncEnabled || got.PrewarmEnabled || got.CacheLimitMB != 512 || got.ASREnabled {
		t.Fatalf("unexpected defaults: %+v", got)
	}
	if !got.Tools.Alass || !got.Tools.FFmpeg || !got.Tools.FFprobe {
		t.Fatalf("tools not reported ready: %+v", got.Tools)
	}
	if got.Cache.LimitBytes != 512<<20 {
		t.Fatalf("cache limit bytes=%d want %d", got.Cache.LimitBytes, 512<<20)
	}
}

func TestSyncJobEndpoint(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/subtitles/sync/jobs/nope", nil)
	req.SetPathValue("id", "nope")

	rec := httptest.NewRecorder()
	(&Server{}).handleSyncJob(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil manager status=%d body=%s", rec.Code, rec.Body)
	}

	rec = httptest.NewRecorder()
	(&Server{sync: testSyncManager(t)}).handleSyncJob(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown job status=%d body=%s", rec.Code, rec.Body)
	}
}

func TestInternalRelayToken(t *testing.T) {
	cases := []struct {
		name   string
		server string
		header string
		want   bool
	}{
		{"matching token", "s3cret-token", "s3cret-token", true},
		{"wrong token", "s3cret-token", "guess", false},
		{"missing header", "s3cret-token", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := &Server{syncToken: c.server}
			req := httptest.NewRequest(http.MethodGet, "/api/hls/segment/x.ts", nil)
			if c.header != "" {
				req.Header.Set(internalSyncHeader, c.header)
			}
			if got := s.internalRelayRequest(req); got != c.want {
				t.Fatalf("got=%v want=%v", got, c.want)
			}
		})
	}
	s := &Server{}
	req := httptest.NewRequest(http.MethodGet, "/api/hls/segment/x.ts", nil)
	req.Header.Set(internalSyncHeader, "")
	if s.internalRelayRequest(req) {
		t.Fatal("unset server token must reject empty header")
	}
}

func TestSyncSubmitRejectsBadCues(t *testing.T) {
	manyCues := make([]subsync.Cue, maxSyncCues+1)
	for i := range manyCues {
		manyCues[i] = subsync.Cue{StartMs: int64(i) * 1000, EndMs: int64(i)*1000 + 500, Text: "x"}
	}
	cases := map[string]struct {
		sub syncSubtitleInput
	}{
		"zero cues":      {sub: syncSubtitleInput{Name: "a.srt"}},
		"too many cues":  {sub: syncSubtitleInput{Name: "a.srt", Cues: manyCues}},
		"bad timestamps": {sub: syncSubtitleInput{Name: "a.srt", Cues: []subsync.Cue{{StartMs: 10, EndMs: 10, Text: "x"}}}},
		"negative start": {sub: syncSubtitleInput{Name: "a.srt", Cues: []subsync.Cue{{StartMs: -1, EndMs: 10, Text: "x"}}}},
		"text too large": {sub: syncSubtitleInput{Name: "a.srt", Cues: []subsync.Cue{{StartMs: 0, EndMs: 1000, Text: strings.Repeat("a", maxSyncCueTextLen+1)}}}},
		"cumulative text too large": {sub: syncSubtitleInput{Name: "a.srt", Cues: []subsync.Cue{
			{StartMs: 0, EndMs: 1000, Text: strings.Repeat("a", 200<<10)},
			{StartMs: 2000, EndMs: 3000, Text: strings.Repeat("b", 200<<10)},
			{StartMs: 4000, EndMs: 5000, Text: strings.Repeat("c", 200<<10)},
		}}},
		"path in name":     {sub: syncSubtitleInput{Name: "evil/a.srt", Cues: []subsync.Cue{{StartMs: 0, EndMs: 1000, Text: "x"}}}},
		"newline in name":  {sub: syncSubtitleInput{Name: "a\n.srt", Cues: []subsync.Cue{{StartMs: 0, EndMs: 1000, Text: "x"}}}},
		"oversized source": {sub: syncSubtitleInput{Source: strings.Repeat("s", 257), Name: "a.srt", Cues: []subsync.Cue{{StartMs: 0, EndMs: 1000, Text: "x"}}}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			body, err := json.Marshal(syncRequest{
				Code: "ABC-1", PlaybackSource: "missav|", Subtitle: c.sub,
			})
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			s := &Server{sync: testSyncManager(t)}
			rec := httptest.NewRecorder()
			s.handleSyncSubmit(rec, httptest.NewRequest(http.MethodPost, "/api/subtitles/sync", bytes.NewReader(body)))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
			}
		})
	}
}

func TestValidateSyncSubtitleRejectsInvalidUTF8(t *testing.T) {
	sub := syncSubtitleInput{Name: "a.srt", Cues: []subsync.Cue{
		{StartMs: 0, EndMs: 1000, Text: "ok \xff\xfe"},
	}}
	err := validateSyncSubtitle(&sub)
	if err == nil || !strings.Contains(err.Error(), "invalid cue text encoding") {
		t.Fatalf("invalid UTF-8 accepted: %v", err)
	}
	sub.Cues[0].Text = "中文字幕"
	if err := validateSyncSubtitle(&sub); err != nil {
		t.Fatalf("valid UTF-8 rejected: %v", err)
	}
}

func TestSyncJobEndpointCompleted(t *testing.T) {
	m := testSyncManager(t)
	job, _, err := m.Submit(subsync.JobSpec{
		Code: "ABC-1", PlaybackSource: "missav|",
		Subtitle: subsync.SubtitleMeta{Source: "cat", Name: "a.srt"},
		Cues: []subsync.Cue{
			{StartMs: 10_000, EndMs: 12_000, Text: "a"},
			{StartMs: 20_000, EndMs: 22_000, Text: "b"},
			{StartMs: 30_000, EndMs: 32_000, Text: "c"},
			{StartMs: 330_000, EndMs: 332_000, Text: "d"},
			{StartMs: 360_000, EndMs: 362_000, Text: "e"},
			{StartMs: 390_000, EndMs: 392_000, Text: "f"},
		},
		Media:    subsync.Media{URL: "http://127.0.0.1/a.flac"},
		Priority: subsync.PriorityDemand,
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := m.Wait(ctx, job.ID); err != nil {
		t.Fatalf("wait: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/subtitles/sync/jobs/"+job.ID, nil)
	req.SetPathValue("id", job.ID)
	rec := httptest.NewRecorder()
	(&Server{sync: m}).handleSyncJob(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got["id"] != job.ID || got["state"] != "done" {
		t.Fatalf("job json=%v", got)
	}
	if _, ok := got["result"].(map[string]any); !ok {
		t.Fatalf("missing result object: %v", got)
	}
}

func TestSyncSubmitRateLimited(t *testing.T) {
	s := &Server{sync: testSyncManager(t)}
	body := `{"code":"ABC-1","playback_source":"bad|../x","subtitle":{"name":"a.srt","cues":[{"start_ms":0,"end_ms":1,"text":"x"}]}}`
	do := func() int {
		rec := httptest.NewRecorder()
		s.handleSyncSubmit(rec, httptest.NewRequest(http.MethodPost, "/api/subtitles/sync", strings.NewReader(body)))
		return rec.Code
	}
	for i := 0; i < syncRateBurst; i++ {
		if code := do(); code != http.StatusBadRequest {
			t.Fatalf("request %d status=%d want 400", i, code)
		}
	}
	if code := do(); code != http.StatusTooManyRequests {
		t.Fatalf("post-burst status=%d want 429", code)
	}
}

func TestSyncSubmitRejectsUnknownURLField(t *testing.T) {
	m := testSyncManager(t)
	s := &Server{sync: m}
	body := `{"code":"ABC-1","playback_source":"missav|","url":"http://evil.example/x","subtitle":{"source":"cat","name":"a.srt","cues":[{"start_ms":1,"end_ms":2,"text":"x"}]}}`
	req := httptest.NewRequest(http.MethodPost, "/api/subtitles/sync", strings.NewReader(body))
	rec := httptest.NewRecorder()
	s.handleSyncSubmit(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
}

func TestSyncSubmitRejectsBadSourceBeforeResolve(t *testing.T) {
	m := testSyncManager(t)
	s := &Server{sync: m}
	body := `{"code":"ABC-1","playback_source":"evil|../x","subtitle":{"source":"cat","name":"a.srt","cues":[{"start_ms":1,"end_ms":2,"text":"x"}]}}`
	req := httptest.NewRequest(http.MethodPost, "/api/subtitles/sync", strings.NewReader(body))
	rec := httptest.NewRecorder()
	s.handleSyncSubmit(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
}

func TestSyncSubmitRejectsOversizedBody(t *testing.T) {
	m := testSyncManager(t)
	s := &Server{sync: m}
	body, _ := json.Marshal(syncRequest{
		Code: "ABC-1", PlaybackSource: "missav|",
		Subtitle: syncSubtitleInput{
			Source: "cat", Name: "a.srt", Lang: "zh",
			Cues: []subsync.Cue{{StartMs: 1, EndMs: 2, Text: strings.Repeat("a", 3<<20)}},
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/subtitles/sync", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	s.handleSyncSubmit(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
}

func TestSyncSubmitToolsUnavailable(t *testing.T) {
	m := testSyncManagerWith(t, noToolsEngine{})
	s := &Server{sync: m}
	body := `{"code":"ABC-1","playback_source":"missav|","subtitle":{"source":"cat","name":"a.srt","cues":[{"start_ms":1,"end_ms":2,"text":"x"}]}}`
	req := httptest.NewRequest(http.MethodPost, "/api/subtitles/sync", strings.NewReader(body))
	rec := httptest.NewRecorder()
	s.handleSyncSubmit(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
}

func TestSyncSubmitQueuesWithoutResolving(t *testing.T) {
	m := testSyncManager(t)
	s := &Server{sync: m, av: &av.Client{}}
	body := `{"code":"ABC-1","playback_source":"missav|","subtitle":{"source":"cat","name":"a.srt","cues":[{"start_ms":1000,"end_ms":2000,"text":"x"},{"start_ms":3000,"end_ms":4000,"text":"y"},{"start_ms":5000,"end_ms":6000,"text":"z"}]}}`
	rec := httptest.NewRecorder()
	s.handleSyncSubmit(rec, httptest.NewRequest(http.MethodPost, "/api/subtitles/sync", strings.NewReader(body)))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"state":"queued"`) {
		t.Fatalf("body=%s", rec.Body)
	}
}

func TestSyncSubmitCachedResult(t *testing.T) {
	m := testSyncManager(t)
	cache := m.Cache()
	if cache == nil {
		t.Skip("manager cache not exposed")
	}
	cues := []subsync.Cue{{StartMs: 1000, EndMs: 2000, Text: "x"}}
	meta := subsync.SubtitleMeta{Source: "cat", Name: "a.srt", Lang: "zh"}
	key := subsync.TimingKey("ABC-1", "missav|", meta, cues)
	cache.PutResult(key, subsync.SyncResult{OffsetMs: -7100, Rate: 1, Confidence: subsync.ConfidenceHigh, TimingKey: key, Version: subsync.ResultVersion})

	s := &Server{sync: m}
	body, _ := json.Marshal(syncRequest{
		Code: "ABC-1", PlaybackSource: "missav|",
		Subtitle: syncSubtitleInput{Source: "cat", Name: "a.srt", Lang: "zh", Cues: cues},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/subtitles/sync", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	s.handleSyncSubmit(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"state":"cached"`) {
		t.Fatalf("body=%s", rec.Body)
	}
}

func TestProxyHlsURLKeepsSegmentSuffix(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18888/api/hls/playlist", nil)
	got := proxyHlsURL(req, "https://cdn.example/a/b/seg-1.ts", "https://ref.example/")
	if !strings.HasPrefix(got, "http://127.0.0.1:18888/api/hls/segment/seg-1.ts?") {
		t.Fatalf("segment url=%s", got)
	}
	got = proxyHlsURL(req, "https://cdn.example/a/index.m3u8?token=1", "")
	if !strings.HasPrefix(got, "http://127.0.0.1:18888/api/hls/playlist?") {
		t.Fatalf("playlist url=%s", got)
	}
}

func TestLocalRelayHostNormalizesWildcard(t *testing.T) {
	for addr, want := range map[string]string{
		":18888":          "127.0.0.1:18888",
		"0.0.0.0:18888":   "127.0.0.1:18888",
		"127.0.0.1:18888": "127.0.0.1:18888",
		"127.0.0.1:9000":  "127.0.0.1:9000",
	} {
		s := &Server{}
		s.cfg.Addr = addr
		if got := s.localRelayHost(); got != want {
			t.Fatalf("addr=%q got=%q want=%q", addr, got, want)
		}
	}
}

func TestSyncLimiterBurst(t *testing.T) {
	var l syncLimiter
	for i := 0; i < syncRateBurst; i++ {
		if !l.allow() {
			t.Fatalf("burst request %d denied", i)
		}
	}
	if l.allow() {
		t.Fatal("burst should be exhausted")
	}
}

type asrEngine struct{ noopEngine }

func (asrEngine) ProbeTools(context.Context) subsync.ToolStatus {
	return subsync.ToolStatus{Alass: true, FFmpeg: true, FFprobe: true, ASR: true}
}

func postSyncConfig(t *testing.T, s *Server, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/subtitles/sync/config", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	s.handleSyncConfigPost(rec, req)
	return rec
}

func TestSyncConfigPostCacheLimitBounds(t *testing.T) {
	m := testSyncManager(t)
	s := &Server{sync: m}
	for _, bad := range []int{64, 127, 4097, 8192} {
		rec := postSyncConfig(t, s, fmt.Sprintf(`{"cache_limit_mb":%d}`, bad))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("cache_limit_mb=%d status=%d body=%s", bad, rec.Code, rec.Body)
		}
	}
	if got := m.Settings().CacheLimitMB; got != 512 {
		t.Fatalf("rejected patch must not change settings, got %d", got)
	}

	for _, edge := range []int{subsync.MinCacheLimitMB, subsync.MaxCacheLimitMB} {
		rec := postSyncConfig(t, s, fmt.Sprintf(`{"cache_limit_mb":%d}`, edge))
		if rec.Code != http.StatusOK {
			t.Fatalf("boundary cache_limit_mb=%d status=%d body=%s", edge, rec.Code, rec.Body)
		}
		var edgeCfg syncConfigResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &edgeCfg); err != nil {
			t.Fatal(err)
		}
		if edgeCfg.CacheLimitMB != edge || edgeCfg.Cache.LimitBytes != int64(edge)<<20 {
			t.Fatalf("boundary %d not applied: mb=%d limit=%d", edge, edgeCfg.CacheLimitMB, edgeCfg.Cache.LimitBytes)
		}
	}

	rec := postSyncConfig(t, s, `{"cache_limit_mb":256}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	var cfg syncConfigResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.CacheLimitMB != 256 || cfg.Cache.LimitBytes != 256<<20 {
		t.Fatalf("cache limit not applied: mb=%d limit=%d", cfg.CacheLimitMB, cfg.Cache.LimitBytes)
	}
}

func TestSyncConfigPostRejectsUnknownField(t *testing.T) {
	m := testSyncManager(t)
	s := &Server{sync: m}
	if rec := postSyncConfig(t, s, `{"bogus":true}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
}

func TestSyncConfigPostASRUnavailable(t *testing.T) {
	m := testSyncManagerWith(t, noToolsEngine{})
	s := &Server{sync: m}
	rec := postSyncConfig(t, s, `{"asr_enabled":true}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "未配置") {
		t.Fatalf("missing reason: %s", rec.Body)
	}
	if m.Settings().ASREnabled {
		t.Fatal("ASR must stay disabled")
	}
}

func TestSyncConfigPostASREnabled(t *testing.T) {
	m := testSyncManagerWith(t, asrEngine{})
	s := &Server{sync: m}
	rec := postSyncConfig(t, s, `{"asr_enabled":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
	}
	if !m.Settings().ASREnabled {
		t.Fatal("ASR setting not applied")
	}
}

// TestSyncPlaybackSourceMirrorsClient pins the server-side playback key to the
// Dart _timingPlaybackKey rules: empty source becomes "?" and flags appear in
// ltx, uc, cn order.
func TestSyncPlaybackSourceMirrorsClient(t *testing.T) {
	cases := []struct {
		st   av.Stream
		want string
	}{
		{av.Stream{Source: "missav"}, "missav|"},
		{av.Stream{}, "?|"},
		{av.Stream{Source: "vt"}, "vt|"},
		{av.Stream{Source: "jable", Uncensored: true}, "jable|uc"},
		{av.Stream{Source: "jable", CNSub: true, LTX: true, Uncensored: true}, "jable|ltx+uc+cn"},
	}
	for _, c := range cases {
		if got := syncPlaybackSource(c.st); got != c.want {
			t.Errorf("syncPlaybackSource(%+v) = %q, want %q", c.st, got, c.want)
		}
	}
}
