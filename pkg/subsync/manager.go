package subsync

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type Priority int

const (
	PriorityPrewarm Priority = 0
	PriorityDemand  Priority = 1
)

type JobState string

const (
	JobQueued   JobState = "queued"
	JobRunning  JobState = "running"
	JobDone     JobState = "done"
	JobError    JobState = "error"
	JobCanceled JobState = "canceled"
)

var (
	ErrInvalidSpec    = errors.New("subsync: invalid job spec")
	ErrQueueFull      = errors.New("subsync: sync queue is full")
	ErrTooManyForCode = errors.New("subsync: too many queued syncs for this code")
	ErrRecentFailure  = errors.New("subsync: a recent sync attempt failed; retry later")
	ErrManagerClosed  = errors.New("subsync: manager closed")
)

// SyncResult is the public timing recommendation.
type SyncResult struct {
	OffsetMs        int        `json:"offset_ms"`
	Rate            float64    `json:"rate"`
	RawRate         float64    `json:"raw_rate,omitempty"`
	RateAccepted    bool       `json:"rate_accepted"`
	Confidence      Confidence `json:"confidence"`
	Method          string     `json:"method"`
	Engine          string     `json:"engine"`
	CueCount        int        `json:"cue_count"`
	AudioSeconds    int        `json:"audio_seconds"`
	WindowSeconds   int        `json:"window_seconds"`
	FitRMSMs        float64    `json:"fit_rms_ms"`
	SpanMs          int64      `json:"span_ms"`
	TimingKey       string     `json:"timing_key"`
	Version         int        `json:"version,omitempty"`
	VerifyScore     float64    `json:"verify_score,omitempty"`
	Warnings        []string   `json:"warnings,omitempty"`
	ASRUsed         bool       `json:"asr_used,omitempty"`
	ASRAgreement    float64    `json:"asr_agreement,omitempty"`
	ASRVerified     bool       `json:"asr_verified,omitempty"`
	ASRDidNotVerify bool       `json:"asr_did_not_verify,omitempty"`
}

// ResultVersion invalidates cached timings produced by an older alignment
// algorithm. Bump it whenever a cached result could now be different.
const ResultVersion = 3

func currentResult(res SyncResult) bool {
	return res.Version >= ResultVersion
}

// Job is the JSON-friendly view returned to the client.
type Job struct {
	ID        string      `json:"id"`
	Code      string      `json:"code"`
	State     JobState    `json:"state"`
	Stage     string      `json:"stage"`
	Progress  int         `json:"progress"`
	Priority  Priority    `json:"priority"`
	TimingKey string      `json:"timing_key"`
	Result    *SyncResult `json:"result,omitempty"`
	Error     string      `json:"error,omitempty"`
	CreatedAt time.Time   `json:"created_at"`
	UpdatedAt time.Time   `json:"updated_at"`
}

// JobSpec contains client input. Media is resolved by the server; no URL or
// header is ever accepted directly from the HTTP request.
type JobSpec struct {
	Code           string
	PlaybackSource string
	Subtitle       SubtitleMeta
	Cues           []Cue
	Media          Media
	// Resolve lazily resolves Media inside the job so HTTP submission returns
	// before any upstream network work. Prewarm resolves eagerly because it
	// needs the default stream's flags for its timing key.
	Resolve      func(context.Context) (Media, error)
	AudioSeconds int
	Priority     Priority
}

type queueJob struct {
	id        string
	spec      JobSpec
	key       string
	priority  Priority
	state     JobState
	stage     string
	progress  int
	result    *SyncResult
	err       string
	createdAt time.Time
	updatedAt time.Time
	cancel    context.CancelFunc
	done      chan struct{}
	preempt   bool
}

func (j *queueJob) public() *Job {
	jp := &Job{
		ID: j.id, Code: j.spec.Code, State: j.state, Stage: j.stage,
		Progress: j.progress, Priority: j.priority, TimingKey: j.key,
		Error: j.err, CreatedAt: j.createdAt, UpdatedAt: j.updatedAt,
	}
	if j.result != nil {
		r := *j.result
		if j.result.Warnings != nil {
			r.Warnings = append([]string(nil), j.result.Warnings...)
		}
		jp.Result = &r
	}
	return jp
}

// Manager owns a single-worker priority queue, the timing cache and the
// extracted-audio cache. Prewarm jobs are preempted by demand jobs.
type Manager struct {
	engine   Engine
	cache    *Cache
	tempRoot string

	rootCtx context.Context
	rootEnd context.CancelFunc

	mu       sync.Mutex
	jobs     map[string]*queueJob
	queue    []*queueJob
	running  *queueJob
	working  bool
	closed   bool
	settings Settings
	wg       sync.WaitGroup
}

func NewManager(engine Engine, cache *Cache, tempRoot string, settings Settings) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{
		engine: engine, cache: cache, tempRoot: tempRoot,
		rootCtx: ctx, rootEnd: cancel,
		jobs: map[string]*queueJob{}, settings: settings,
	}
	if m.cache != nil {
		m.cache.SetLimit(int64(settings.CacheLimitMB) << 20)
	}
	return m
}

func (m *Manager) Tools(ctx context.Context) ToolStatus {
	if m.engine == nil {
		return ToolStatus{ASRReason: "同步引擎未初始化"}
	}
	return m.engine.ProbeTools(ctx)
}

func (m *Manager) Settings() Settings {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.settings
}

func (m *Manager) SetSettings(s Settings) {
	s = s.normalized()
	m.mu.Lock()
	m.settings = s
	m.mu.Unlock()
	if m.cache != nil {
		m.cache.SetLimit(int64(s.CacheLimitMB) << 20)
	}
}

func (m *Manager) CacheStats() CacheStats {
	if m.cache == nil {
		return CacheStats{}
	}
	return m.cache.Stats()
}

// HasResult reports whether a current timing recommendation is already cached.
func (m *Manager) HasResult(key string) bool {
	_, ok := m.ResultForKey(key)
	return ok
}

// ResultForKey returns a cached result produced by the current algorithm.
func (m *Manager) ResultForKey(key string) (SyncResult, bool) {
	if m.cache == nil {
		return SyncResult{}, false
	}
	res, ok := m.cache.GetResult(key)
	if !ok || !currentResult(res) {
		return SyncResult{}, false
	}
	return res, true
}

// Cache exposes the underlying result/audio cache.
func (m *Manager) Cache() *Cache { return m.cache }

// IsNegative reports a recent failed attempt for this timing key.
func (m *Manager) IsNegative(key string) bool {
	return m.cache != nil && m.cache.IsNegative(key)
}

func normalizeSpec(spec JobSpec) (JobSpec, error) {
	spec.Code = strings.TrimSpace(spec.Code)
	spec.PlaybackSource = strings.TrimSpace(spec.PlaybackSource)
	if spec.Code == "" || len(spec.Code) > 64 {
		return spec, fmt.Errorf("%w: code", ErrInvalidSpec)
	}
	if spec.PlaybackSource == "" || len(spec.PlaybackSource) > 64 {
		return spec, fmt.Errorf("%w: playback source", ErrInvalidSpec)
	}
	if len(spec.Cues) == 0 || len(spec.Cues) > 5000 {
		return spec, fmt.Errorf("%w: cue count", ErrInvalidSpec)
	}
	cues := append([]Cue(nil), spec.Cues...)
	for i := range cues {
		if cues[i].StartMs < 0 || cues[i].EndMs <= cues[i].StartMs {
			return spec, fmt.Errorf("%w: cue timestamps", ErrInvalidSpec)
		}
		cues[i].Text = strings.TrimSpace(cues[i].Text)
	}
	sort.SliceStable(cues, func(i, j int) bool { return cues[i].StartMs < cues[j].StartMs })
	spec.Cues = cues
	if spec.AudioSeconds <= 0 {
		spec.AudioSeconds = 300
	}
	if spec.AudioSeconds > 600 {
		spec.AudioSeconds = 600
	}
	return spec, nil
}

func newJobID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("j%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

// Submit returns either a cached result (job == nil) or a queued/running job.
// Concurrent requests for the same timing key share one job.
func (m *Manager) Submit(spec JobSpec) (*Job, *SyncResult, error) {
	spec, err := normalizeSpec(spec)
	if err != nil {
		return nil, nil, err
	}
	key := TimingKey(spec.Code, spec.PlaybackSource, spec.Subtitle, spec.Cues)
	if key == "" {
		return nil, nil, fmt.Errorf("%w: empty timing key", ErrInvalidSpec)
	}
	if m.cache != nil {
		if res, ok := m.cache.GetResult(key); ok && currentResult(res) {
			return nil, &res, nil
		}
		if m.cache.IsNegative(key) {
			return nil, nil, ErrRecentFailure
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, nil, ErrManagerClosed
	}
	for _, j := range m.jobs {
		if j.key != key {
			continue
		}
		if j.state == JobQueued || j.state == JobRunning {
			return j.public(), nil, nil
		}
	}
	perCode := 0
	for _, j := range m.jobs {
		if j.spec.Code == spec.Code && (j.state == JobQueued || j.state == JobRunning) {
			perCode++
		}
	}
	if perCode >= 2 {
		return nil, nil, ErrTooManyForCode
	}
	if len(m.queue) >= 32 {
		return nil, nil, ErrQueueFull
	}
	now := time.Now()
	j := &queueJob{
		id: newJobID(), spec: spec, key: key, priority: spec.Priority,
		state: JobQueued, stage: "", createdAt: now, updatedAt: now,
		done: make(chan struct{}),
	}
	m.jobs[j.id] = j
	m.queue = append(m.queue, j)
	if spec.Priority == PriorityDemand && m.running != nil && m.running.priority == PriorityPrewarm {
		m.running.preempt = true
		if m.running.cancel != nil {
			m.running.cancel()
		}
	}
	m.ensureWorkerLocked()
	return j.public(), nil, nil
}

// Cancel stops a queued or running job without caching a negative result.
func (m *Manager) Cancel(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return
	}
	switch j.state {
	case JobQueued:
		for i, q := range m.queue {
			if q == j {
				m.queue = append(m.queue[:i], m.queue[i+1:]...)
				break
			}
		}
		j.state = JobCanceled
		j.err = "已取消"
		j.updatedAt = time.Now()
		close(j.done)
	case JobRunning:
		j.preempt = false
		if j.cancel != nil {
			j.cancel()
		}
	}
}

func (m *Manager) Get(id string) (*Job, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return nil, false
	}
	return j.public(), true
}

// Wait blocks until the job reaches a terminal state or ctx expires.
func (m *Manager) Wait(ctx context.Context, id string) (*Job, error) {
	m.mu.Lock()
	j, ok := m.jobs[id]
	if !ok {
		m.mu.Unlock()
		return nil, errors.New("subsync: job not found")
	}
	done := j.done
	m.mu.Unlock()
	select {
	case <-done:
		m.mu.Lock()
		defer m.mu.Unlock()
		return j.public(), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (m *Manager) ensureWorkerLocked() {
	if m.working || m.closed {
		return
	}
	m.working = true
	m.wg.Add(1)
	go m.worker()
}

func (m *Manager) nextLocked() *queueJob {
	if len(m.queue) == 0 {
		return nil
	}
	best := 0
	for i := 1; i < len(m.queue); i++ {
		a, b := m.queue[i], m.queue[best]
		if a.priority > b.priority ||
			(a.priority == b.priority && a.createdAt.Before(b.createdAt)) {
			best = i
		}
	}
	j := m.queue[best]
	m.queue = append(m.queue[:best], m.queue[best+1:]...)
	return j
}

func (m *Manager) worker() {
	defer m.wg.Done()
	for {
		m.mu.Lock()
		if m.closed {
			m.working = false
			m.mu.Unlock()
			return
		}
		j := m.nextLocked()
		if j == nil {
			m.working = false
			m.mu.Unlock()
			return
		}
		j.state = JobRunning
		j.stage = "resolve"
		j.progress = 3
		j.updatedAt = time.Now()
		ctx, cancel := context.WithCancel(m.rootCtx)
		j.cancel = cancel
		m.running = j
		m.mu.Unlock()

		m.execute(ctx, j)
		cancel()

		m.mu.Lock()
		m.running = nil
		j.cancel = nil
		if j.preempt && !m.closed && j.state == JobRunning {
			j.preempt = false
			j.state = JobQueued
			j.stage = ""
			j.progress = 0
			j.result = nil
			j.err = ""
			j.updatedAt = time.Now()
			m.queue = append(m.queue, j)
		} else {
			if j.state == JobRunning {
				j.state = JobCanceled
				j.err = "已取消"
				j.updatedAt = time.Now()
			}
			close(j.done)
		}
		m.mu.Unlock()
	}
}

func (m *Manager) setStage(j *queueJob, stage string, progress int) {
	m.mu.Lock()
	if j.state == JobRunning {
		j.stage = stage
		j.progress = progress
		j.updatedAt = time.Now()
	}
	m.mu.Unlock()
}

func (m *Manager) execute(ctx context.Context, j *queueJob) {
	finishErr := func(err error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if j.preempt || m.closed || errors.Is(err, context.Canceled) {
			if j.preempt {
				return
			}
			j.state = JobCanceled
			j.err = "已取消"
			j.updatedAt = time.Now()
			return
		}
		j.state = JobError
		j.err = err.Error()
		j.updatedAt = time.Now()
		// A failed background prewarm must not block the user's on-demand
		// attempt for the same key.
		if m.cache != nil && !errors.Is(err, ErrToolsUnavailable) && j.priority != PriorityPrewarm {
			m.cache.PutNegative(j.key)
		}
	}

	if m.engine == nil {
		finishErr(ErrToolsUnavailable)
		return
	}
	st := m.engine.ProbeTools(ctx)
	if ctx.Err() != nil {
		finishErr(ctx.Err())
		return
	}
	if !st.Alass || !st.FFmpeg || !st.FFprobe {
		finishErr(ErrToolsUnavailable)
		return
	}

	// Cap the whole job: normal demand stays within the client's 3-minute
	// polling window, ASR runs get the longer experimental budget.
	m.mu.Lock()
	asrEnabled := m.settings.ASREnabled
	m.mu.Unlock()
	jobTimeout := 180 * time.Second
	if asrEnabled && st.ASR {
		jobTimeout = 600 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, jobTimeout)
	defer cancel()

	spec := j.spec
	window := spec.AudioSeconds
	windowCues := CuesWithin(spec.Cues, int64(window)*1000)
	// Only on-demand jobs may grow the window: prewarm stays at the cheap 300s
	// sample, and a sparse window there is simply not worth a job.
	if spec.Priority == PriorityDemand && len(windowCues) < 5 && window < 600 {
		lastCue := spec.Cues[len(spec.Cues)-1].StartMs
		if lastCue > int64(window)*1000 {
			window = 600
			windowCues = CuesWithin(spec.Cues, int64(window)*1000)
		}
	}
	if len(windowCues) < 3 {
		finishErr(errors.New("subsync: subtitle has too few cues in the audio window"))
		return
	}

	media := spec.Media
	if media.URL == "" {
		if spec.Resolve == nil {
			finishErr(errors.New("subsync: media resolve callback missing"))
			return
		}
		m.setStage(j, "resolve", 5)
		resolveCtx, resolveCancel := context.WithTimeout(ctx, 60*time.Second)
		resolved, rerr := spec.Resolve(resolveCtx)
		resolveCancel()
		if ctx.Err() != nil {
			finishErr(ctx.Err())
			return
		}
		if rerr != nil {
			finishErr(fmt.Errorf("解析播放源失败：%w", rerr))
			return
		}
		if resolved.URL == "" {
			finishErr(errors.New("解析播放源失败：媒体地址为空"))
			return
		}
		media = resolved
	}

	workDir := filepath.Join(m.tempRoot, j.id)
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		finishErr(err)
		return
	}
	defer os.RemoveAll(workDir)

	m.setStage(j, "extract", 15)
	audioKey := fmt.Sprintf("%s|%s|%d", spec.Code, spec.PlaybackSource, window)
	var audioPath string
	if m.cache != nil && m.cache.HasAudio(audioKey) {
		audioPath = m.cache.TouchAudio(audioKey)
	} else {
		tmpAudio := filepath.Join(workDir, "audio.flac")
		if err := m.engine.ExtractAudio(ctx, media, window, tmpAudio); err != nil {
			finishErr(err)
			return
		}
		if m.cache != nil {
			p, err := m.cache.SaveAudio(tmpAudio, audioKey)
			if err != nil {
				audioPath = tmpAudio
			} else {
				audioPath = p
			}
		} else {
			audioPath = tmpAudio
		}
	}
	if ctx.Err() != nil {
		finishErr(ctx.Err())
		return
	}

	m.setStage(j, "align", 50)
	refSRT := filepath.Join(workDir, "reference.srt")
	if err := os.WriteFile(refSRT, []byte(RenderSRT(windowCues)), 0o600); err != nil {
		finishErr(err)
		return
	}
	outcome, err := m.engine.Align(ctx, refSRT, audioPath, workDir)
	if err != nil {
		finishErr(err)
		return
	}

	result := &SyncResult{
		OffsetMs: outcome.OffsetMs, Rate: outcome.Rate, RawRate: outcome.RawRate,
		RateAccepted: outcome.RateAccepted, Confidence: outcome.Confidence,
		Method: "alass", Engine: strings.TrimSpace(st.AlassVersion),
		CueCount: outcome.CueCount, AudioSeconds: window, WindowSeconds: window,
		FitRMSMs: outcome.FitRMSMs, SpanMs: outcome.SpanMs, TimingKey: j.key,
		Version: ResultVersion, VerifyScore: outcome.VerifyScore,
		Warnings: append([]string(nil), outcome.Warnings...),
	}
	if result.Engine == "" {
		result.Engine = "alass"
	}

	if asrEnabled && st.ASR {
		m.setStage(j, "asr", 82)
		asrCues, aerr := m.engine.Transcribe(ctx, audioPath, workDir)
		if aerr == nil {
			asrSRT := filepath.Join(workDir, "asr.srt")
			if werr := os.WriteFile(asrSRT, []byte(RenderSRT(asrCues)), 0o600); werr != nil {
				result.Warnings = append(result.Warnings, "ASR 参考写入失败")
			} else {
				alt, altErr := m.engine.AlignText(ctx, asrSRT, refSRT, workDir)
				result.ASRUsed = true
				result.ASRAgreement = Agreement(adjustedCues(windowCues, outcome), asrCues)
				switch {
				case altErr != nil:
					result.ASRDidNotVerify = true
					result.Warnings = append(result.Warnings, "ASR 对齐失败，已忽略")
				case asrCorroborates(*result, alt):
					result.ASRVerified = true
					result.Warnings = append(result.Warnings, "ASR 已印证该对齐结果")
				default:
					result.ASRDidNotVerify = true
					result.Warnings = append(result.Warnings, "ASR 对齐与音频对齐偏差过大，已忽略")
				}
			}
		} else if !errors.Is(aerr, ErrASRNoSpeech) && !errors.Is(aerr, ErrASRUnavailable) {
			result.Warnings = append(result.Warnings, "ASR 参考失败："+aerr.Error())
		}
	}
	if ctx.Err() != nil {
		finishErr(ctx.Err())
		return
	}

	if m.cache != nil {
		m.cache.PutResult(j.key, *result)
	}
	m.mu.Lock()
	j.result = result
	j.state = JobDone
	j.stage = "done"
	j.progress = 100
	j.err = ""
	j.updatedAt = time.Now()
	m.mu.Unlock()
}

func adjustedCues(cues []Cue, o AlignOutcome) []Cue {
	out := make([]Cue, 0, len(cues))
	for _, c := range cues {
		start := int64(float64(c.StartMs)*o.Rate) + int64(o.OffsetMs)
		end := int64(float64(c.EndMs)*o.Rate) + int64(o.OffsetMs)
		if start < 0 {
			start = 0
		}
		if end <= start {
			continue
		}
		out = append(out, Cue{StartMs: start, EndMs: end, Text: c.Text})
	}
	return out
}

// asrCorroborates reports whether the ASR-based alignment agrees with the
// audio-based one within one second, and with the same rate when a rate
// correction was accepted.
func asrCorroborates(audio SyncResult, asr AlignOutcome) bool {
	if diff := audio.OffsetMs - asr.OffsetMs; diff < -1000 || diff > 1000 {
		return false
	}
	if audio.RateAccepted && math.Abs(asr.Rate-audio.Rate) > 0.005 {
		return false
	}
	return true
}

// Close cancels running work and marks queued jobs canceled. It is safe to
// call more than once.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		m.wg.Wait()
		return
	}
	m.closed = true
	m.rootEnd()
	for _, j := range m.queue {
		j.state = JobCanceled
		j.err = "服务已停止"
		j.updatedAt = time.Now()
		close(j.done)
	}
	m.queue = nil
	if m.running != nil && m.running.cancel != nil {
		m.running.cancel()
	}
	m.mu.Unlock()
	m.wg.Wait()
}

// Evict is used when settings reduce the cache limit.
func (m *Manager) Evict() {
	if m.cache != nil {
		m.cache.EnforceLimit()
	}
}
