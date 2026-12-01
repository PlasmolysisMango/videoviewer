package goserver

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sync"
	"time"

	"videoviewer/pkg/av"
	"videoviewer/pkg/javdb"
	"videoviewer/pkg/subsync"
)

const (
	prewarmInterval    = 6 * time.Hour
	prewarmBatchLimit  = 100
	prewarmItemDelay   = 2500 * time.Millisecond
	prewarmJobTimeout  = 12 * time.Minute
	prewarmCacheCutoff = 90 // percent of the cache limit
)

var errPrewarmCacheFull = errors.New("同步缓存接近上限，预热暂停")

type prewarmStatus struct {
	State     string `json:"state"`
	Done      int    `json:"done"`
	Total     int    `json:"total"`
	LastError string `json:"last_error"`
	NextRunAt string `json:"next_run_at"`
}

type prewarmScheduler struct {
	srv  *Server
	once sync.Once
	base context.Context
	end  context.CancelFunc
	stop chan struct{}
	trig chan struct{}

	mu          sync.Mutex
	enabled     bool
	status      prewarmStatus
	roundCancel context.CancelFunc
}

func newPrewarmScheduler(srv *Server) *prewarmScheduler {
	ctx, cancel := context.WithCancel(context.Background())
	return &prewarmScheduler{
		srv: srv, base: ctx, end: cancel,
		stop: make(chan struct{}), trig: make(chan struct{}, 1),
		status: prewarmStatus{State: "idle"},
	}
}

func (p *prewarmScheduler) Start() {
	p.once.Do(func() { go p.loop() })
	if p.srv.sync != nil && p.srv.sync.Settings().PrewarmEnabled {
		p.setEnabled(true)
	}
}

// Stop cancels the current round and waits for the scheduler goroutine.
func (p *prewarmScheduler) Stop() {
	p.end()
	p.cancelRound()
	select {
	case <-p.stop:
	case <-time.After(10 * time.Second):
	}
}

func (p *prewarmScheduler) RunNow() {
	select {
	case p.trig <- struct{}{}:
	default:
	}
}

func (p *prewarmScheduler) setEnabled(v bool) {
	p.mu.Lock()
	p.enabled = v
	p.mu.Unlock()
	if v {
		p.RunNow()
		return
	}
	p.cancelRound()
	// A finished round keeps its last state (auth_required/error) for the
	// settings page; turning the switch off should clear it. A running round
	// resets itself to idle when its context is canceled.
	p.mu.Lock()
	if p.status.State != "running" {
		p.status.State = "idle"
		p.status.LastError = ""
		p.status.Done, p.status.Total = 0, 0
	}
	p.mu.Unlock()
}

func (p *prewarmScheduler) cancelRound() {
	p.mu.Lock()
	cancel := p.roundCancel
	p.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (p *prewarmScheduler) snapshot() prewarmStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.status
}

func (p *prewarmScheduler) update(fn func(*prewarmStatus)) {
	p.mu.Lock()
	fn(&p.status)
	p.mu.Unlock()
}

func (p *prewarmScheduler) enabledNow() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.enabled
}

func (p *prewarmScheduler) loop() {
	defer close(p.stop)
	ticker := time.NewTicker(prewarmInterval)
	defer ticker.Stop()
	for {
		select {
		case <-p.base.Done():
			return
		case <-p.trig:
			p.runRound()
		case <-ticker.C:
			if p.enabledNow() {
				p.runRound()
			}
		}
	}
}

func (p *prewarmScheduler) runRound() {
	p.mu.Lock()
	if p.roundCancel != nil {
		p.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(p.base)
	p.roundCancel = cancel
	p.status = prewarmStatus{State: "running"}
	p.mu.Unlock()

	err := p.srv.prewarmRound(ctx, func(done, total int) {
		p.update(func(st *prewarmStatus) { st.Done, st.Total = done, total })
	})
	canceled := ctx.Err() != nil
	cancel()

	p.mu.Lock()
	p.roundCancel = nil
	switch {
	case canceled || err == nil:
		p.status.State = "idle"
		if err == nil {
			p.status.LastError = ""
		}
	case errors.Is(err, context.Canceled):
		p.status.State = "idle"
	case errors.Is(err, errPrewarmAuth):
		p.status.State = "auth_required"
		p.status.LastError = err.Error()
	default:
		p.status.State = "error"
		p.status.LastError = err.Error()
	}
	p.status.NextRunAt = time.Now().Add(prewarmInterval).Format(time.RFC3339)
	p.mu.Unlock()
}

var errPrewarmAuth = errors.New("需要登录 JavDB 才能读取 TOP250")

// prewarmRound scans TOP250 pages and submits low-priority sync jobs one at a
// time. It skips items whose timing key already has a result.
func (s *Server) prewarmRound(ctx context.Context, progress func(done, total int)) error {
	if s.sync == nil {
		return errors.New("subtitle sync unavailable")
	}
	cookie, token := s.javdb.Session()
	if cookie == "" && token == "" {
		return errPrewarmAuth
	}
	if !s.sync.Settings().PrewarmEnabled {
		return context.Canceled
	}

	done, total, added := 0, 0, 0
	var lastErr error
	for page := 1; page <= 5 && added < prewarmBatchLimit; page++ {
		r, err := s.javdb.Top250(ctx, javdb.Top250All, javdb.Page{Page: page, Limit: 50})
		if err != nil {
			if errors.Is(err, javdb.ErrAuthRequired) {
				return errPrewarmAuth
			}
			if lastErr == nil {
				lastErr = err
			}
			break
		}
		if len(r.Movies) == 0 {
			break
		}
		for _, m := range r.Movies {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if added >= prewarmBatchLimit {
				break
			}
			code := m.Code
			if code == "" {
				continue
			}
			total++
			progress(done, total)
			submitted, werr := s.prewarmOne(ctx, code)
			done++
			if submitted {
				added++
			}
			progress(done, total)
			switch {
			case werr == nil:
			case errors.Is(werr, context.Canceled):
				return werr
			case errors.Is(werr, errPrewarmAuth):
				return werr
			case errors.Is(werr, javdb.ErrRateLimited), errors.Is(werr, av.ErrChallenge),
				errors.Is(werr, errPrewarmCacheFull):
				return werr
			default:
				lastErr = werr
				log.Printf("goserver: prewarm %s: %v", code, werr)
			}
			if !sleepCtx(ctx, prewarmItemDelay) {
				return ctx.Err()
			}
		}
		if r.MaxPage > 0 && page >= r.MaxPage {
			break
		}
	}
	if added == 0 && lastErr != nil {
		return lastErr
	}
	return nil
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// prewarmOne fetches the auto subtitle, resolves the default stream, and waits
// for the low-priority job. submitted is false when the result was cached.
func (s *Server) prewarmOne(ctx context.Context, code string) (bool, error) {
	subCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	srt, meta, err := s.autoSubtitle(subCtx, code)
	cancel()
	if err != nil {
		if errors.Is(err, errNoAutoSubtitle) {
			return false, nil
		}
		return false, err
	}
	cues := subsync.ParseSRT(string(srt))
	if len(cues) < 3 {
		return false, nil
	}
	// Prewarm always uses the 300s sample; skip subtitles with too little
	// dialogue there instead of queueing a job that cannot fit.
	if len(subsync.CuesWithin(cues, 300_000)) < 3 {
		return false, nil
	}

	resolveCtx, resolveCancel := context.WithTimeout(ctx, 60*time.Second)
	media, stream, err := s.resolveSyncStream(resolveCtx, code, "", nil)
	resolveCancel()
	if err != nil {
		return false, err
	}
	ps := syncPlaybackSource(stream)
	key := subsync.TimingKey(code, ps, subsync.SubtitleMeta{Source: meta.Source, Name: meta.Name, Lang: meta.Lang}, cues)
	if key == "" || s.sync.HasResult(key) {
		return false, nil
	}
	if st := s.sync.CacheStats(); st.LimitBytes > 0 && st.UsedBytes*100 >= st.LimitBytes*prewarmCacheCutoff {
		return false, errPrewarmCacheFull
	}

	job, result, err := s.sync.Submit(subsync.JobSpec{
		Code: code, PlaybackSource: ps,
		Subtitle: subsync.SubtitleMeta{Source: meta.Source, Name: meta.Name, Lang: meta.Lang},
		Cues:     cues, Media: media, Priority: subsync.PriorityPrewarm,
	})
	if err != nil {
		return false, err
	}
	if result != nil {
		return false, nil
	}
	waitCtx, waitCancel := context.WithTimeout(ctx, prewarmJobTimeout)
	defer waitCancel()
	done, err := s.sync.Wait(waitCtx, job.ID)
	if err != nil {
		s.sync.Cancel(job.ID)
		if errors.Is(err, context.DeadlineExceeded) {
			return true, fmt.Errorf("同步超时: %s", code)
		}
		return true, err
	}
	if done.State == subsync.JobError {
		return true, errors.New(done.Error)
	}
	return true, nil
}

func (s *Server) setPrewarmEnabled(v bool) {
	if s.prewarm != nil {
		s.prewarm.setEnabled(v)
	}
}

func (s *Server) prewarmStatusSnapshot() prewarmStatus {
	if s.prewarm == nil {
		return prewarmStatus{State: "idle"}
	}
	return s.prewarm.snapshot()
}

func (s *Server) handlePrewarmRun(w http.ResponseWriter, r *http.Request) {
	if s.prewarm == nil {
		writeError(w, http.StatusServiceUnavailable, "prewarm unavailable")
		return
	}
	s.prewarm.RunNow()
	writeJSON(w, http.StatusAccepted, s.prewarm.snapshot())
}
