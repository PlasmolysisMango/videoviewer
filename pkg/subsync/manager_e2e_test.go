package subsync

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestManagerEndToEndRealTools drives the Manager with the real
// ffmpeg/alass engine over the 150-second MissAV sample. Engine e2e covers
// alignment in isolation and manager tests fake the engine; this pins the seam
// between them (windowed reference render, audio extraction via Media, result
// caching and the timing key) with real binaries.
//
// Skipped unless SUBSYNC_E2E_DIR points at a directory holding sample150.wav
// and shift150.srt (the same fixtures as TestEngineEndToEndRealTools): the
// audio follows trusted150.srt timing while shift150.srt is +7.3s late.
func TestManagerEndToEndRealTools(t *testing.T) {
	dir := os.Getenv("SUBSYNC_E2E_DIR")
	if dir == "" {
		t.Skip("set SUBSYNC_E2E_DIR to run the real-tool e2e test")
	}
	tools := DiscoverTools("", ToolPaths{})
	if tools.Alass == "" || tools.FFmpeg == "" || tools.FFprobe == "" {
		t.Fatalf("SUBSYNC_E2E_DIR is set but tools are missing: %+v", tools)
	}
	wav := filepath.Join(dir, "sample150.wav")
	shifted, err := os.ReadFile(filepath.Join(dir, "shift150.srt"))
	if err != nil {
		t.Fatalf("missing e2e fixture: %v", err)
	}
	cues := ParseSRT(string(shifted))
	if len(cues) < 12 {
		t.Fatalf("shift fixture has %d cues, want >= 12", len(cues))
	}

	cache, err := NewCache(t.TempDir(), 64<<20)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(NewCommandEngine(tools), cache, t.TempDir(), DefaultSettings())
	t.Cleanup(m.Close)

	spec := JobSpec{
		Code:           "MISSAV-150",
		PlaybackSource: "missav|",
		Subtitle:       SubtitleMeta{Source: "test", Name: "shift150.srt"},
		Cues:           cues,
		Media:          Media{URL: wav},
		Priority:       PriorityDemand,
	}
	key := TimingKey(spec.Code, spec.PlaybackSource, spec.Subtitle, cues)

	job, cached, err := m.Submit(spec)
	if err != nil || cached != nil || job == nil {
		t.Fatalf("submit job=%v cached=%v err=%v", job, cached, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	done, err := m.Wait(ctx, job.ID)
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if done.State != JobDone || done.Result == nil {
		t.Fatalf("job=%+v", done)
	}
	res := done.Result
	if res.OffsetMs < -7600 || res.OffsetMs > -7000 {
		t.Fatalf("offset=%dms, want about -7100", res.OffsetMs)
	}
	if math.Abs(res.Rate-1) > 1e-9 || res.RateAccepted {
		t.Fatalf("rate=%f accepted=%v, want offset-only", res.Rate, res.RateAccepted)
	}
	if res.Confidence != ConfidenceHigh {
		t.Fatalf("confidence=%s warnings=%v", res.Confidence, res.Warnings)
	}
	if res.AudioSeconds != 300 || res.WindowSeconds != 300 {
		t.Fatalf("window audio=%d window=%d, want 300", res.AudioSeconds, res.WindowSeconds)
	}
	if res.TimingKey != key {
		t.Fatalf("timing key=%q want %q", res.TimingKey, key)
	}
	if cached, ok := m.ResultForKey(key); !ok || cached.OffsetMs != res.OffsetMs {
		t.Fatalf("cached result=%+v ok=%v", cached, ok)
	}

	// A second submit must be served from the result cache without a job.
	job2, cachedRes, err := m.Submit(spec)
	if err != nil || job2 != nil || cachedRes == nil {
		t.Fatalf("second submit job=%v cached=%v err=%v", job2, cachedRes, err)
	}
	if cachedRes.OffsetMs != res.OffsetMs || cachedRes.Confidence != res.Confidence {
		t.Fatalf("cached=%+v want offset=%d confidence=%s", cachedRes, res.OffsetMs, res.Confidence)
	}
}
