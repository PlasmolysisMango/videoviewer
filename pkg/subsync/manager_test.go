package subsync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeEngine struct {
	mu           sync.Mutex
	calls        int
	deadline     time.Duration
	window       int
	blockCh      chan struct{}
	alignErr     error
	outcome      AlignOutcome
	asrAvailable bool
	asrCues      []Cue
	asrOutcome   AlignOutcome
	asrErr       error
}

func (f *fakeEngine) ProbeTools(context.Context) ToolStatus {
	st := ToolStatus{Alass: true, FFmpeg: true, FFprobe: true, AlassVersion: "fake"}
	st.ASR = f.asrAvailable
	return st
}

func (f *fakeEngine) ExtractAudio(ctx context.Context, _ Media, window int, out string) error {
	f.mu.Lock()
	f.calls++
	f.window = window
	first := f.calls == 1
	if dl, ok := ctx.Deadline(); ok {
		f.deadline = time.Until(dl)
	}
	f.mu.Unlock()
	if first && f.blockCh != nil {
		select {
		case <-f.blockCh:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return os.WriteFile(out, []byte("flacdata"), 0o600)
}

func (f *fakeEngine) Align(context.Context, string, string, string) (AlignOutcome, error) {
	if f.alignErr != nil {
		return AlignOutcome{}, f.alignErr
	}
	return f.outcome, nil
}

func (f *fakeEngine) AlignText(context.Context, string, string, string) (AlignOutcome, error) {
	if f.asrErr != nil {
		return AlignOutcome{}, f.asrErr
	}
	return f.asrOutcome, nil
}

func (f *fakeEngine) Transcribe(context.Context, string, string) ([]Cue, error) {
	if !f.asrAvailable {
		return nil, ErrASRUnavailable
	}
	if f.asrCues == nil {
		return nil, ErrASRNoSpeech
	}
	return f.asrCues, nil
}

func (f *fakeEngine) jobDeadline() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.deadline
}

func (f *fakeEngine) extractedWindow() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.window
}

func testCues() []Cue {
	cues := make([]Cue, 20)
	for i := range cues {
		start := int64(i) * 10_000
		cues[i] = Cue{StartMs: start, EndMs: start + 2000, Text: "line"}
	}
	return cues
}

func newTestManager(t *testing.T, eng Engine) (*Manager, *Cache) {
	t.Helper()
	cache, err := NewCache(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(eng, cache, t.TempDir(), Settings{AutoSyncEnabled: true, CacheLimitMB: 512})
	t.Cleanup(m.Close)
	return m, cache
}

func waitJob(t *testing.T, m *Manager, id string) *Job {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	j, err := m.Wait(ctx, id)
	if err != nil {
		t.Fatalf("wait %s: %v", id, err)
	}
	return j
}

func specFor(code string) JobSpec {
	return JobSpec{
		Code: code, PlaybackSource: "missav|",
		Subtitle: SubtitleMeta{Source: "cat", Name: code + ".srt"},
		Cues:     testCues(),
		Media:    Media{URL: "http://127.0.0.1/media.m3u8", HLS: true},
		Priority: PriorityDemand,
	}
}

func TestManagerResultAndCachedSubmit(t *testing.T) {
	eng := &fakeEngine{outcome: AlignOutcome{
		OffsetMs: 7300, Rate: 1, RawRate: 1, Confidence: ConfidenceHigh,
		FitRMSMs: 50, CueCount: 20, SpanMs: 190_000,
	}}
	m, _ := newTestManager(t, eng)
	job, cached, err := m.Submit(specFor("ABC-001"))
	if err != nil || cached != nil || job == nil {
		t.Fatalf("submit job=%v cached=%v err=%v", job, cached, err)
	}
	done := waitJob(t, m, job.ID)
	if done.State != JobDone || done.Result == nil || done.Result.OffsetMs != 7300 {
		t.Fatalf("job=%+v", done)
	}
	if dl := eng.jobDeadline(); dl <= 170*time.Second || dl > 180*time.Second {
		t.Fatalf("normal job deadline=%s", dl)
	}
	job2, cached, err := m.Submit(specFor("ABC-001"))
	if err != nil || job2 != nil || cached == nil || cached.OffsetMs != 7300 {
		t.Fatalf("second submit job=%v cached=%v err=%v", job2, cached, err)
	}
}

// TestManagerIgnoresStaleResultVersion pins the cache-busting mechanism for
// results produced by the pre-verification engine: they must be treated as
// misses and recomputed, then replaced by a current-version entry.
func TestManagerIgnoresStaleResultVersion(t *testing.T) {
	eng := &fakeEngine{outcome: AlignOutcome{
		OffsetMs: -7100, Rate: 1, RawRate: 1, Confidence: ConfidenceHigh,
		FitRMSMs: 50, CueCount: 20, SpanMs: 190_000, VerifyScore: 0.5,
	}}
	m, cache := newTestManager(t, eng)
	spec := specFor("ABC-014")
	key := TimingKey(spec.Code, spec.PlaybackSource, spec.Subtitle, spec.Cues)
	cache.PutResult(key, SyncResult{
		OffsetMs: -24280, Rate: 1, Confidence: ConfidenceHigh,
		TimingKey: key, Version: ResultVersion - 1,
	})
	if _, ok := m.ResultForKey(key); ok {
		t.Fatal("stale result served as current")
	}
	if _, ok := cache.GetResult(key); !ok {
		t.Fatal("fixture setup: stale entry missing from cache")
	}

	job, cached, err := m.Submit(spec)
	if err != nil || job == nil || cached != nil {
		t.Fatalf("stale cache must be a miss: job=%v cached=%v err=%v", job, cached, err)
	}
	done := waitJob(t, m, job.ID)
	if done.State != JobDone || done.Result == nil || done.Result.OffsetMs != -7100 {
		t.Fatalf("job=%+v", done)
	}
	if done.Result.Version != ResultVersion {
		t.Fatalf("result version=%d want %d", done.Result.Version, ResultVersion)
	}
	if res, ok := m.ResultForKey(key); !ok || res.OffsetMs != -7100 {
		t.Fatalf("refreshed result=%+v ok=%v", res, ok)
	}
}

func TestManagerDeduplicatesSameKey(t *testing.T) {
	eng := &fakeEngine{blockCh: make(chan struct{}), outcome: AlignOutcome{Confidence: ConfidenceHigh}}
	m, _ := newTestManager(t, eng)
	first, _, err := m.Submit(specFor("ABC-002"))
	if err != nil {
		t.Fatal(err)
	}
	second, _, err := m.Submit(specFor("ABC-002"))
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != second.ID {
		t.Fatalf("dedupe failed: %s != %s", first.ID, second.ID)
	}
	close(eng.blockCh)
	waitJob(t, m, first.ID)
}

type missingProbeEngine struct{ fakeEngine }

func (e *missingProbeEngine) ProbeTools(ctx context.Context) ToolStatus {
	st := e.fakeEngine.ProbeTools(ctx)
	st.FFprobe = false
	return st
}

func TestManagerRequiresAllThreeTools(t *testing.T) {
	eng := &missingProbeEngine{fakeEngine: fakeEngine{outcome: AlignOutcome{Confidence: ConfidenceHigh}}}
	m, _ := newTestManager(t, eng)
	job, _, err := m.Submit(specFor("ABC-011"))
	if err != nil {
		t.Fatal(err)
	}
	done := waitJob(t, m, job.ID)
	if done.State != JobError || done.Error != ErrToolsUnavailable.Error() {
		t.Fatalf("job=%+v", done)
	}
	eng.mu.Lock()
	calls := eng.calls
	eng.mu.Unlock()
	if calls != 0 {
		t.Fatalf("extracted audio without ffprobe (%d calls)", calls)
	}
	if m.IsNegative(job.TimingKey) {
		t.Fatal("missing tools must not poison the timing key")
	}
}

func TestManagerResolvesMediaInsideJob(t *testing.T) {
	eng := &fakeEngine{outcome: AlignOutcome{
		OffsetMs: 7300, Rate: 1, RawRate: 1, Confidence: ConfidenceHigh,
		FitRMSMs: 50, CueCount: 20, SpanMs: 190_000,
	}}
	m, _ := newTestManager(t, eng)
	spec := specFor("ABC-012")
	spec.Media = Media{}
	resolved := false
	spec.Resolve = func(ctx context.Context) (Media, error) {
		if _, ok := ctx.Deadline(); !ok {
			return Media{}, errors.New("resolve context has no deadline")
		}
		resolved = true
		return Media{URL: "http://127.0.0.1/resolved.m3u8", HLS: true}, nil
	}
	job, _, err := m.Submit(spec)
	if err != nil {
		t.Fatal(err)
	}
	done := waitJob(t, m, job.ID)
	if done.State != JobDone || done.Result == nil {
		t.Fatalf("job=%+v", done)
	}
	if !resolved {
		t.Fatal("resolve callback was not called")
	}
}

func TestManagerResolveFailureIsJobError(t *testing.T) {
	eng := &fakeEngine{outcome: AlignOutcome{Confidence: ConfidenceHigh}}
	m, _ := newTestManager(t, eng)
	spec := specFor("ABC-013")
	spec.Media = Media{}
	spec.Resolve = func(context.Context) (Media, error) {
		return Media{}, errors.New("upstream down")
	}
	job, _, err := m.Submit(spec)
	if err != nil {
		t.Fatal(err)
	}
	done := waitJob(t, m, job.ID)
	if done.State != JobError || !strings.Contains(done.Error, "解析播放源失败") {
		t.Fatalf("job=%+v", done)
	}
	eng.mu.Lock()
	calls := eng.calls
	eng.mu.Unlock()
	if calls != 0 {
		t.Fatalf("extracted audio without media (%d calls)", calls)
	}
	if _, _, err := m.Submit(spec); !errors.Is(err, ErrRecentFailure) {
		t.Fatalf("expected ErrRecentFailure, got %v", err)
	}
}

func TestManagerNegativeCache(t *testing.T) {
	eng := &fakeEngine{alignErr: errors.New("alass failed")}
	m, _ := newTestManager(t, eng)
	job, _, err := m.Submit(specFor("ABC-003"))
	if err != nil {
		t.Fatal(err)
	}
	done := waitJob(t, m, job.ID)
	if done.State != JobError || done.Error == "" {
		t.Fatalf("job=%+v", done)
	}
	if _, _, err := m.Submit(specFor("ABC-003")); !errors.Is(err, ErrRecentFailure) {
		t.Fatalf("expected ErrRecentFailure, got %v", err)
	}
}

func waitRunning(t *testing.T, m *Manager, id string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		j, ok := m.Get(id)
		if ok && j.State == JobRunning {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %s never started: %+v", id, j)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestManagerPerCodeLimit(t *testing.T) {
	eng := &fakeEngine{blockCh: make(chan struct{})}
	m, _ := newTestManager(t, eng)
	first, _, err := m.Submit(specFor("ABC-020"))
	if err != nil {
		t.Fatal(err)
	}
	waitRunning(t, m, first.ID)
	second := specFor("ABC-020")
	second.Cues = testCues()[:19]
	if _, _, err := m.Submit(second); err != nil {
		t.Fatalf("second job for code: %v", err)
	}
	third := specFor("ABC-020")
	third.Cues = testCues()[:18]
	if _, _, err := m.Submit(third); !errors.Is(err, ErrTooManyForCode) {
		t.Fatalf("expected ErrTooManyForCode, got %v", err)
	}
	close(eng.blockCh)
	waitJob(t, m, first.ID)
}

func TestManagerQueueLimit(t *testing.T) {
	eng := &fakeEngine{blockCh: make(chan struct{})}
	m, _ := newTestManager(t, eng)
	first, _, err := m.Submit(specFor("QUEUE-0"))
	if err != nil {
		t.Fatal(err)
	}
	waitRunning(t, m, first.ID)
	ids := []string{first.ID}
	for i := 1; i <= 32; i++ {
		job, _, err := m.Submit(specFor(fmt.Sprintf("QUEUE-%d", i)))
		if err != nil {
			t.Fatalf("queueing job %d: %v", i, err)
		}
		ids = append(ids, job.ID)
	}
	if _, _, err := m.Submit(specFor("QUEUE-33")); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("expected ErrQueueFull, got %v", err)
	}
	close(eng.blockCh)
	for _, id := range ids {
		waitJob(t, m, id)
	}
}

func TestManagerDemandPreemptsPrewarm(t *testing.T) {
	eng := &fakeEngine{blockCh: make(chan struct{}), outcome: AlignOutcome{
		OffsetMs: -7200, Rate: 1, RawRate: 1, Confidence: ConfidenceHigh,
	}}
	m, _ := newTestManager(t, eng)
	pre := specFor("ABC-004")
	pre.Priority = PriorityPrewarm
	pre.Cues = testCues()[:15]
	prejob, _, err := m.Submit(pre)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		j, _ := m.Get(prejob.ID)
		if j != nil && j.State == JobRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("prewarm job never started")
		}
		time.Sleep(5 * time.Millisecond)
	}
	demand, _, err := m.Submit(specFor("ABC-005"))
	if err != nil {
		t.Fatal(err)
	}
	close(eng.blockCh)
	if j := waitJob(t, m, demand.ID); j.State != JobDone {
		t.Fatalf("demand job=%+v", j)
	}
	if j := waitJob(t, m, prejob.ID); j.State != JobDone {
		t.Fatalf("prewarm job did not resume: %+v", j)
	}
}

func TestManagerCloseCancelsQueue(t *testing.T) {
	eng := &fakeEngine{blockCh: make(chan struct{}), outcome: AlignOutcome{Confidence: ConfidenceHigh}}
	m, _ := newTestManager(t, eng)
	job, _, err := m.Submit(specFor("ABC-006"))
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		j, _ := m.Get(job.ID)
		if j != nil && j.State == JobRunning {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("job never started")
		}
		time.Sleep(5 * time.Millisecond)
	}
	m.Close()
	j, _ := m.Get(job.ID)
	if j == nil || j.State != JobCanceled {
		t.Fatalf("job after close=%+v", j)
	}
}

func TestPrewarmFailureDoesNotPoisonDemand(t *testing.T) {
	eng := &fakeEngine{alignErr: errors.New("alass failed")}
	m, _ := newTestManager(t, eng)
	pre := specFor("ABC-007")
	pre.Priority = PriorityPrewarm
	job, _, err := m.Submit(pre)
	if err != nil {
		t.Fatal(err)
	}
	if done := waitJob(t, m, job.ID); done.State != JobError {
		t.Fatalf("prewarm job=%+v", done)
	}
	if _, _, err := m.Submit(specFor("ABC-007")); errors.Is(err, ErrRecentFailure) {
		t.Fatalf("prewarm failure poisoned demand: %v", err)
	}
}

func TestPrewarmKeepsThreeHundredSecondWindow(t *testing.T) {
	eng := &fakeEngine{outcome: AlignOutcome{Confidence: ConfidenceHigh}}
	m, _ := newTestManager(t, eng)
	pre := specFor("ABC-008")
	pre.Priority = PriorityPrewarm
	pre.Cues = []Cue{
		{StartMs: 350_000, EndMs: 351_000, Text: "a"},
		{StartMs: 360_000, EndMs: 361_000, Text: "b"},
		{StartMs: 370_000, EndMs: 371_000, Text: "c"},
		{StartMs: 380_000, EndMs: 381_000, Text: "d"},
	}
	job, _, err := m.Submit(pre)
	if err != nil {
		t.Fatal(err)
	}
	done := waitJob(t, m, job.ID)
	if done.State != JobError {
		t.Fatalf("sparse prewarm job=%+v", done)
	}
}

func TestDemandGrowsWindowForSparseCues(t *testing.T) {
	eng := &fakeEngine{outcome: AlignOutcome{
		OffsetMs: -7100, Rate: 1, RawRate: 1, Confidence: ConfidenceHigh,
		FitRMSMs: 60, CueCount: 3, SpanMs: 390_000,
	}}
	m, _ := newTestManager(t, eng)
	spec := specFor("ABC-009")
	spec.Cues = []Cue{
		{StartMs: 10_000, EndMs: 12_000, Text: "a"},
		{StartMs: 200_000, EndMs: 202_000, Text: "b"},
		{StartMs: 400_000, EndMs: 402_000, Text: "c"},
	}
	job, _, err := m.Submit(spec)
	if err != nil {
		t.Fatal(err)
	}
	done := waitJob(t, m, job.ID)
	if done.State != JobDone || done.Result == nil {
		t.Fatalf("job=%+v", done)
	}
	if got := eng.extractedWindow(); got != 600 {
		t.Fatalf("demand window=%d, want 600", got)
	}
	if done.Result.AudioSeconds != 600 {
		t.Fatalf("result audio_seconds=%d, want 600", done.Result.AudioSeconds)
	}
}

func TestDemandKeepsWindowWhenCuesFit(t *testing.T) {
	eng := &fakeEngine{outcome: AlignOutcome{
		OffsetMs: 500, Rate: 1, RawRate: 1, Confidence: ConfidenceHigh,
		FitRMSMs: 60, CueCount: 3, SpanMs: 240_000,
	}}
	m, _ := newTestManager(t, eng)
	spec := specFor("ABC-010")
	spec.Cues = []Cue{
		{StartMs: 10_000, EndMs: 12_000, Text: "a"},
		{StartMs: 200_000, EndMs: 202_000, Text: "b"},
		{StartMs: 250_000, EndMs: 252_000, Text: "c"},
	}
	job, _, err := m.Submit(spec)
	if err != nil {
		t.Fatal(err)
	}
	if done := waitJob(t, m, job.ID); done.State != JobDone {
		t.Fatalf("job=%+v", done)
	}
	if got := eng.extractedWindow(); got != 300 {
		t.Fatalf("demand window=%d, want 300", got)
	}
}

func TestManagerASRCorroboratesAudioAlignment(t *testing.T) {
	eng := &fakeEngine{
		asrAvailable: true,
		asrCues:      testCues(),
		outcome: AlignOutcome{
			OffsetMs: 7300, Rate: 1, RawRate: 1, Confidence: ConfidenceHigh,
			FitRMSMs: 40, CueCount: 20, SpanMs: 190_000,
		},
		asrOutcome: AlignOutcome{OffsetMs: 7800, Rate: 1, Confidence: ConfidenceMedium},
	}
	cache, err := NewCache(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(eng, cache, t.TempDir(), Settings{AutoSyncEnabled: true, ASREnabled: true, CacheLimitMB: 512})
	t.Cleanup(m.Close)
	job, _, err := m.Submit(specFor("ABC-009"))
	if err != nil {
		t.Fatal(err)
	}
	done := waitJob(t, m, job.ID)
	if done.State != JobDone || done.Result == nil {
		t.Fatalf("job=%+v", done)
	}
	if !done.Result.ASRUsed || !done.Result.ASRVerified || done.Result.ASRDidNotVerify {
		t.Fatalf("result=%+v", done.Result)
	}
	if dl := eng.jobDeadline(); dl <= 590*time.Second || dl > 600*time.Second {
		t.Fatalf("asr job deadline=%s", dl)
	}
}

func TestManagerASRRejectsDivergentAlignment(t *testing.T) {
	eng := &fakeEngine{
		asrAvailable: true,
		asrCues:      testCues(),
		outcome: AlignOutcome{
			OffsetMs: 7300, Rate: 1, RawRate: 1, Confidence: ConfidenceHigh,
			FitRMSMs: 40, CueCount: 20, SpanMs: 190_000,
		},
		asrOutcome: AlignOutcome{OffsetMs: 20_000, Rate: 1, Confidence: ConfidenceMedium},
	}
	cache, err := NewCache(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(eng, cache, t.TempDir(), Settings{AutoSyncEnabled: true, ASREnabled: true, CacheLimitMB: 512})
	t.Cleanup(m.Close)
	job, _, err := m.Submit(specFor("ABC-010"))
	if err != nil {
		t.Fatal(err)
	}
	done := waitJob(t, m, job.ID)
	if done.State != JobDone || done.Result == nil {
		t.Fatalf("job=%+v", done)
	}
	if done.Result.ASRVerified || !done.Result.ASRDidNotVerify {
		t.Fatalf("result=%+v", done.Result)
	}
}
