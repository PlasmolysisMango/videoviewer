package goserver

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"videoviewer/pkg/av"
	"videoviewer/pkg/subsync"
)

const (
	maxSyncBodyBytes   = 2 << 20
	maxSyncCueTextLen  = 512 << 10
	maxSyncCues        = 5000
	syncRateBurst      = 4
	syncRatePerMinute  = 6
	internalSyncHeader = "X-VV-Sync"
)

var (
	syncCodeRe     = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	syncSourceRe   = regexp.MustCompile(`^[A-Za-z0-9._+?-]{1,32}\|[a-z+]{0,16}$`)
	syncRelayFlags = map[string]string{"ltx": "ltx", "uc": "uncensored", "cn": "cnsub"}
)

type syncSubtitleInput struct {
	Source string        `json:"source"`
	Name   string        `json:"name"`
	Lang   string        `json:"lang"`
	Cues   []subsync.Cue `json:"cues"`
}

type syncRequest struct {
	Code           string            `json:"code"`
	PlaybackSource string            `json:"playback_source"`
	Subtitle       syncSubtitleInput `json:"subtitle"`
}

type syncConfigPatch struct {
	AutoSyncEnabled *bool `json:"auto_sync_enabled"`
	PrewarmEnabled  *bool `json:"prewarm_enabled"`
	CacheLimitMB    *int  `json:"cache_limit_mb"`
	ASREnabled      *bool `json:"asr_enabled"`
}

type syncConfigResponse struct {
	AutoSyncEnabled bool               `json:"auto_sync_enabled"`
	PrewarmEnabled  bool               `json:"prewarm_enabled"`
	CacheLimitMB    int                `json:"cache_limit_mb"`
	ASREnabled      bool               `json:"asr_enabled"`
	Tools           subsync.ToolStatus `json:"tools"`
	Cache           subsync.CacheStats `json:"cache"`
	Prewarm         prewarmStatus      `json:"prewarm"`
}

// newInternalSyncToken is compared with the header ffmpeg sends to the local
// relay. It is never returned to clients.
func newInternalSyncToken() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func (s *Server) syncTools(ctx context.Context) subsync.ToolStatus {
	if s.sync == nil {
		return subsync.ToolStatus{ASRReason: "同步引擎未初始化"}
	}
	return s.sync.Tools(ctx)
}

func (s *Server) handleSyncConfigGet(w http.ResponseWriter, r *http.Request) {
	if s.sync == nil {
		writeError(w, http.StatusServiceUnavailable, "subtitle sync unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	st := s.sync.Settings()
	resp := syncConfigResponse{
		AutoSyncEnabled: st.AutoSyncEnabled,
		PrewarmEnabled:  st.PrewarmEnabled,
		CacheLimitMB:    st.CacheLimitMB,
		ASREnabled:      st.ASREnabled,
		Tools:           s.syncTools(ctx),
		Cache:           s.sync.CacheStats(),
		Prewarm:         s.prewarmStatusSnapshot(),
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleSyncConfigPost(w http.ResponseWriter, r *http.Request) {
	if s.sync == nil {
		writeError(w, http.StatusServiceUnavailable, "subtitle sync unavailable")
		return
	}
	var patch syncConfigPatch
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&patch); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	next := s.sync.Settings()
	if patch.AutoSyncEnabled != nil {
		next.AutoSyncEnabled = *patch.AutoSyncEnabled
	}
	if patch.PrewarmEnabled != nil {
		next.PrewarmEnabled = *patch.PrewarmEnabled
	}
	if patch.CacheLimitMB != nil {
		if *patch.CacheLimitMB < subsync.MinCacheLimitMB || *patch.CacheLimitMB > subsync.MaxCacheLimitMB {
			writeError(w, http.StatusBadRequest, "cache_limit_mb out of range")
			return
		}
		next.CacheLimitMB = *patch.CacheLimitMB
	}
	if patch.ASREnabled != nil {
		if *patch.ASREnabled {
			ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
			tools := s.syncTools(ctx)
			cancel()
			if !tools.ASR {
				reason := tools.ASRReason
				if reason == "" {
					reason = "ASR 不可用"
				}
				writeError(w, http.StatusConflict, reason)
				return
			}
		}
		next.ASREnabled = *patch.ASREnabled
	}
	prevPrewarm := s.sync.Settings().PrewarmEnabled
	s.sync.SetSettings(next)
	if s.syncSettingsPath != "" {
		_ = subsync.SaveSettings(s.syncSettingsPath, next)
	}
	if next.PrewarmEnabled != prevPrewarm {
		s.setPrewarmEnabled(next.PrewarmEnabled)
	}
	s.handleSyncConfigGet(w, r)
}

func validatePlaybackSource(ps string) (string, string, error) {
	if !syncSourceRe.MatchString(ps) {
		return "", "", errors.New("invalid playback_source")
	}
	parts := strings.SplitN(ps, "|", 2)
	source := parts[0]
	if source == "?" {
		source = ""
	}
	flags := parts[1]
	variant := ""
	if flags != "" {
		seen := map[string]bool{}
		for _, f := range strings.Split(flags, "+") {
			if f == "" {
				return "", "", errors.New("invalid playback_source flags")
			}
			v, ok := syncRelayFlags[f]
			if !ok {
				return "", "", errors.New("unsupported playback_source flag")
			}
			seen[f] = true
			if variant == "" {
				variant = v
			}
		}
		if len(seen) != len(strings.Split(flags, "+")) {
			return "", "", errors.New("duplicate playback_source flag")
		}
	}
	return source, variant, nil
}

// syncMappedVariants returns the resolver variants implied by playback_source
// flags, in client order. The plan allows up to three attempts (ltx, then
// uncensored, then cnsub) before falling back to the default stream.
func syncMappedVariants(ps string) []string {
	idx := strings.IndexByte(ps, '|')
	if idx < 0 {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, f := range strings.Split(ps[idx+1:], "+") {
		v, ok := syncRelayFlags[f]
		if !ok || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func validateSyncSubtitle(in *syncSubtitleInput) error {
	for _, field := range []struct{ name, value string }{
		{"source", in.Source}, {"name", in.Name}, {"lang", in.Lang},
	} {
		if len(field.value) > 256 || strings.ContainsAny(field.value, "|/\r\n") {
			return fmt.Errorf("invalid subtitle %s", field.name)
		}
	}
	if len(in.Cues) == 0 || len(in.Cues) > maxSyncCues {
		return errors.New("invalid cue count")
	}
	total := 0
	for _, c := range in.Cues {
		if c.StartMs < 0 || c.EndMs <= c.StartMs {
			return errors.New("invalid cue timestamps")
		}
		if !utf8.ValidString(c.Text) {
			return errors.New("invalid cue text encoding")
		}
		total += len(c.Text)
		if total > maxSyncCueTextLen {
			return errors.New("subtitle text too large")
		}
	}
	return nil
}

func (s *Server) handleSyncSubmit(w http.ResponseWriter, r *http.Request) {
	if s.sync == nil {
		writeError(w, http.StatusServiceUnavailable, "subtitle sync unavailable")
		return
	}
	if !s.allowSyncRequest() {
		writeError(w, http.StatusTooManyRequests, "too many subtitle sync requests")
		return
	}
	var req syncRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSyncBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeError(w, http.StatusBadRequest, "trailing JSON data")
		return
	}
	req.Code = strings.TrimSpace(req.Code)
	if !syncCodeRe.MatchString(req.Code) {
		writeError(w, http.StatusBadRequest, "invalid code")
		return
	}
	source, _, err := validatePlaybackSource(strings.TrimSpace(req.PlaybackSource))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateSyncSubtitle(&req.Subtitle); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	ps := strings.TrimSpace(req.PlaybackSource)
	meta := subsync.SubtitleMeta{Source: req.Subtitle.Source, Name: req.Subtitle.Name, Lang: req.Subtitle.Lang}
	cues := append([]subsync.Cue(nil), req.Subtitle.Cues...)
	sort.SliceStable(cues, func(i, j int) bool { return cues[i].StartMs < cues[j].StartMs })
	key := subsync.TimingKey(req.Code, ps, meta, cues)
	if result, ok := s.sync.ResultForKey(key); ok {
		writeJSON(w, http.StatusOK, map[string]any{"state": "cached", "result": result})
		return
	}
	if s.sync.IsNegative(key) {
		writeError(w, http.StatusTooManyRequests, subsync.ErrRecentFailure.Error())
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	tools := s.syncTools(ctx)
	cancel()
	if !tools.Alass || !tools.FFmpeg || !tools.FFprobe {
		writeError(w, http.StatusServiceUnavailable, "alass/ffmpeg/ffprobe 不可用")
		return
	}

	// Media is resolved inside the job so this request returns immediately;
	// upstream resolution may take tens of seconds and a synchronous wait
	// would run into the server's write deadline.
	spec := subsync.JobSpec{
		Code:           req.Code,
		PlaybackSource: ps,
		Subtitle:       meta,
		Cues:           cues,
		Resolve: func(ctx context.Context) (subsync.Media, error) {
			return s.resolveSyncMedia(ctx, req.Code, source, syncMappedVariants(ps))
		},
		Priority: subsync.PriorityDemand,
	}
	job, result, err := s.sync.Submit(spec)
	switch {
	case errors.Is(err, subsync.ErrRecentFailure):
		writeError(w, http.StatusTooManyRequests, err.Error())
		return
	case errors.Is(err, subsync.ErrQueueFull), errors.Is(err, subsync.ErrTooManyForCode):
		writeError(w, http.StatusTooManyRequests, err.Error())
		return
	case errors.Is(err, subsync.ErrInvalidSpec):
		writeError(w, http.StatusBadRequest, err.Error())
		return
	case err != nil:
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	case result != nil:
		writeJSON(w, http.StatusOK, map[string]any{"state": "cached", "result": result})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"state": "queued", "job_id": job.ID, "job": job})
}

func (s *Server) handleSyncJob(w http.ResponseWriter, r *http.Request) {
	if s.sync == nil {
		writeError(w, http.StatusServiceUnavailable, "subtitle sync unavailable")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "job id required")
		return
	}
	job, ok := s.sync.Get(id)
	if !ok {
		writeError(w, http.StatusNotFound, "job not found")
		return
	}
	writeJSON(w, http.StatusOK, job)
}

// resolveSyncMedia resolves a client-visible playback source on the server and
// returns a local relay URL. The client never supplies a URL or Referer.
func (s *Server) resolveSyncMedia(ctx context.Context, code, source string, variants []string) (subsync.Media, error) {
	media, _, err := s.resolveSyncStream(ctx, code, source, variants)
	return media, err
}

func (s *Server) resolveSyncStream(ctx context.Context, code, source string, variants []string) (subsync.Media, av.Stream, error) {
	var streams []av.Stream
	var err error
	for _, v := range variants {
		streams, err = s.av.ResolveVariant(ctx, code, v, source)
		if err == nil && len(streams) > 0 {
			break
		}
		streams = nil
	}
	if len(streams) == 0 {
		streams, err = s.av.Resolve(ctx, code, source)
		if err != nil {
			return subsync.Media{}, av.Stream{}, err
		}
	}
	if len(streams) == 0 {
		return subsync.Media{}, av.Stream{}, av.ErrNoStream
	}
	// Prefer the lowest positive bandwidth: audio extraction does not need
	// video quality, and low-bitrate variants are cheaper to read.
	sort.SliceStable(streams, func(i, j int) bool {
		a, b := streams[i].Bandwidth, streams[j].Bandwidth
		if a <= 0 {
			a = int(^uint(0) >> 1)
		}
		if b <= 0 {
			b = int(^uint(0) >> 1)
		}
		return a < b
	})
	st := streams[0]
	if st.URL == "" {
		return subsync.Media{}, av.Stream{}, errors.New("playback source returned an empty stream")
	}
	hls := st.Format == "hls" || strings.HasSuffix(strings.ToLower(parseURLPath(st.URL)), ".m3u8")
	relay := s.localRelayURL(st.URL, st.Referer, hls)
	return subsync.Media{
		URL:     relay,
		Referer: st.Referer,
		HLS:     hls,
		Headers: map[string]string{internalSyncHeader: s.syncToken},
	}, st, nil
}

// syncPlaybackSource mirrors _timingPlaybackKey in video_player_screen.dart.
func syncPlaybackSource(st av.Stream) string {
	source := st.Source
	if source == "" {
		source = "?"
	}
	flags := make([]string, 0, 3)
	if st.LTX {
		flags = append(flags, "ltx")
	}
	if st.Uncensored {
		flags = append(flags, "uc")
	}
	if st.CNSub {
		flags = append(flags, "cn")
	}
	return source + "|" + strings.Join(flags, "+")
}

func parseURLPath(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		return u.Path
	}
	return raw
}

// localRelayURL builds a relay URL that does not depend on the inbound request.
func (s *Server) localRelayURL(mediaURL, referer string, playlist bool) string {
	endpoint := "segment"
	if playlist {
		endpoint = "playlist"
	} else if name := path.Base(parseURLPath(mediaURL)); name != "" && name != "." && name != "/" {
		endpoint = "segment/" + url.PathEscape(name)
	}
	q := url.Values{}
	q.Set("u", mediaURL)
	if referer != "" {
		q.Set("ref", referer)
	}
	return "http://" + s.localRelayHost() + "/api/hls/" + endpoint + "?" + q.Encode()
}

func (s *Server) localRelayHost() string {
	host, port, err := net.SplitHostPort(s.cfg.Addr)
	if err != nil {
		if strings.HasPrefix(s.cfg.Addr, ":") {
			return "127.0.0.1" + s.cfg.Addr
		}
		return "127.0.0.1:18888"
	}
	switch host {
	case "", "0.0.0.0", "::", "[::]":
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// internalRelayRequest reports whether the request came from the local sync
// worker. Those responses stream media for minutes and must bypass the 60s
// server write deadline.
func (s *Server) internalRelayRequest(r *http.Request) bool {
	if s.syncToken == "" {
		return false
	}
	got := r.Header.Get(internalSyncHeader)
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.syncToken)) == 1
}

func (s *Server) clearRelayWriteDeadline(w http.ResponseWriter) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
}

type syncLimiter struct {
	mu     sync.Mutex
	tokens float64
	last   time.Time
}

func (l *syncLimiter) allow() bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.last.IsZero() {
		l.tokens = syncRateBurst
		l.last = now
	}
	l.tokens += now.Sub(l.last).Minutes() * syncRatePerMinute
	if l.tokens > syncRateBurst {
		l.tokens = syncRateBurst
	}
	l.last = now
	if l.tokens < 1 {
		return false
	}
	l.tokens--
	return true
}

func (s *Server) allowSyncRequest() bool {
	return s.syncLimiter.allow()
}
