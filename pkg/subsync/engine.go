package subsync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrToolsUnavailable = errors.New("subsync: alass/ffmpeg/ffprobe tools unavailable")
	ErrASRUnavailable   = errors.New("subsync: external whisper.cpp is not configured")
	ErrASRNoSpeech      = errors.New("subsync: ASR produced no usable speech")
)

// Media describes an already-resolved stream. The caller is responsible for
// only handing over URLs that passed the server's host allowlist.
type Media struct {
	URL     string
	Referer string
	HLS     bool
	Headers map[string]string
}

// ToolPaths holds the absolute paths of the native helpers.
type ToolPaths struct {
	Alass        string
	FFmpeg       string
	FFprobe      string
	Whisper      string
	WhisperModel string
}

// ToolStatus is safe to expose to the frontend; paths are never included.
type ToolStatus struct {
	Alass        bool   `json:"alass"`
	FFmpeg       bool   `json:"ffmpeg"`
	FFprobe      bool   `json:"ffprobe"`
	ASR          bool   `json:"asr"`
	ASRReason    string `json:"asr_reason,omitempty"`
	AlassVersion string `json:"alass_version,omitempty"`
}

// Engine is the process boundary; tests provide a fake implementation.
type Engine interface {
	ProbeTools(ctx context.Context) ToolStatus
	ExtractAudio(ctx context.Context, media Media, seconds int, out string) error
	Align(ctx context.Context, referenceSRT, audioFile, workDir string) (AlignOutcome, error)
	AlignText(ctx context.Context, referenceSRT, inputSRT, workDir string) (AlignOutcome, error)
	Transcribe(ctx context.Context, audioFile, workDir string) ([]Cue, error)
}

// CommandEngine runs alass/ffmpeg/ffprobe as child processes.
type CommandEngine struct {
	Tools ToolPaths

	mu           sync.Mutex
	probedAt     time.Time
	status       ToolStatus
	pickyKnown   bool
	pickySupport bool
}

func NewCommandEngine(tools ToolPaths) *CommandEngine {
	return &CommandEngine{Tools: tools}
}

func executableCandidates(name string) []string {
	switch runtime.GOOS {
	case "windows":
		return []string{name + ".exe", name}
	case "android":
		return []string{"lib" + name + ".so", name}
	default:
		return []string{name}
	}
}

func firstExisting(paths ...string) string {
	for _, p := range paths {
		if p == "" {
			continue
		}
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}

func absPath(p string) string {
	if p == "" {
		return ""
	}
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return p
}

// DiscoverTools implements: explicit config → environment → toolsDir (and its
// tools/ subdirectory) → PATH.
func DiscoverTools(toolsDir string, explicit ToolPaths) ToolPaths {
	pick := func(explicitPath, envName, base string) string {
		if explicitPath != "" {
			return absPath(explicitPath)
		}
		if env := os.Getenv(envName); env != "" {
			return absPath(env)
		}
		if toolsDir != "" {
			for _, dir := range []string{toolsDir, filepath.Join(toolsDir, "tools")} {
				for _, name := range executableCandidates(base) {
					if p := firstExisting(filepath.Join(dir, name)); p != "" {
						return absPath(p)
					}
				}
			}
		}
		for _, name := range executableCandidates(base) {
			if p, err := exec.LookPath(name); err == nil {
				return absPath(p)
			}
		}
		return ""
	}
	out := ToolPaths{
		Alass:        pick(explicit.Alass, "ALASS_BIN", "alass"),
		FFmpeg:       pick(explicit.FFmpeg, "FFMPEG_BIN", "ffmpeg"),
		FFprobe:      pick(explicit.FFprobe, "FFPROBE_BIN", "ffprobe"),
		Whisper:      pick(explicit.Whisper, "WHISPER_BIN", "whisper"),
		WhisperModel: explicit.WhisperModel,
	}
	if out.WhisperModel == "" {
		out.WhisperModel = os.Getenv("WHISPER_MODEL")
	}
	return out
}

func (e *CommandEngine) ProbeTools(ctx context.Context) ToolStatus {
	e.mu.Lock()
	if time.Since(e.probedAt) < 10*time.Minute {
		st := e.status
		e.mu.Unlock()
		return st
	}
	e.mu.Unlock()

	st := ToolStatus{}
	if e.Tools.Alass != "" {
		if out, err := e.run(ctx, e.Tools.Alass, []string{"--version"}, nil, 8*time.Second); err == nil {
			st.Alass = true
			st.AlassVersion = strings.TrimSpace(firstLine(out))
		}
	}
	if e.Tools.FFmpeg != "" {
		if _, err := e.run(ctx, e.Tools.FFmpeg, []string{"-version"}, nil, 8*time.Second); err == nil {
			st.FFmpeg = true
		}
	}
	if e.Tools.FFprobe != "" {
		if _, err := e.run(ctx, e.Tools.FFprobe, []string{"-version"}, nil, 8*time.Second); err == nil {
			st.FFprobe = true
		}
	}
	switch {
	case runtime.GOOS == "android":
		st.ASRReason = "Android 端不支持外置 whisper.cpp"
	case e.Tools.Whisper == "":
		st.ASRReason = "未配置外置 whisper.cpp"
	case e.Tools.WhisperModel == "":
		st.ASRReason = "未配置 whisper 模型文件"
	default:
		if info, err := os.Stat(e.Tools.WhisperModel); err != nil || info.IsDir() {
			st.ASRReason = "whisper 模型文件不存在"
		} else {
			st.ASR = true
		}
	}

	e.mu.Lock()
	e.status = st
	e.probedAt = time.Now()
	e.mu.Unlock()
	return st
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func tail(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return "..." + s[len(s)-max:]
}

func (e *CommandEngine) toolEnv() []string {
	env := make([]string, 0, 2)
	if e.Tools.FFmpeg != "" {
		env = append(env, "ALASS_FFMPEG_PATH="+e.Tools.FFmpeg)
	}
	if e.Tools.FFprobe != "" {
		env = append(env, "ALASS_FFPROBE_PATH="+e.Tools.FFprobe)
	}
	return env
}

// toolBaseEnv keeps helper processes on a small allowlist so server secrets
// (JAVDB_TOKEN, cookies, proxy credentials) never leak into third-party tools.
// PATH/HOME/TEMP are needed by Windows and by alass looking up its helpers;
// the ANDROID_* variables are part of the platform runtime environment.
func toolBaseEnv() []string {
	keep := []string{
		"PATH", "HOME", "USERPROFILE", "TMPDIR", "TMP", "TEMP",
		"LANG", "LC_ALL", "SystemRoot", "WINDIR",
		"ANDROID_ROOT", "ANDROID_DATA", "ANDROID_STORAGE",
		"LD_LIBRARY_PATH", "DYLD_LIBRARY_PATH",
	}
	env := make([]string, 0, len(keep))
	for _, k := range keep {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func (e *CommandEngine) run(ctx context.Context, bin string, args []string, extraEnv []string, timeout time.Duration) (string, error) {
	if bin == "" {
		return "", ErrToolsUnavailable
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, args...)
	configureProcess(cmd)
	cmd.Env = append(toolBaseEnv(), extraEnv...)
	var buf cappedBuffer
	buf.max = 1 << 20
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	cmd.Cancel = func() error {
		killProcessGroup(cmd)
		return nil
	}
	cmd.WaitDelay = 3 * time.Second
	err := cmd.Run()
	out := buf.String()
	if cctx.Err() != nil {
		return out, cctx.Err()
	}
	if err != nil {
		return out, fmt.Errorf("%s: %w (%s)", filepath.Base(bin), err, tail(out, 800))
	}
	return out, nil
}

type cappedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	room := b.max - b.buf.Len()
	if room > 0 {
		if len(p) > room {
			_, _ = b.buf.Write(p[:room])
			b.truncated = true
		} else {
			_, _ = b.buf.Write(p)
		}
	} else {
		b.truncated = true
	}
	return len(p), nil
}

func (b *cappedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.truncated {
		return b.buf.String() + "\n[log truncated]"
	}
	return b.buf.String()
}

// hlsSupportsExtensionPicky reports whether this ffmpeg advertises the HLS
// demuxer's extension_picky option (added in 7.1). Probed once per engine.
func (e *CommandEngine) hlsSupportsExtensionPicky(ctx context.Context) bool {
	e.mu.Lock()
	if e.pickyKnown {
		ok := e.pickySupport
		e.mu.Unlock()
		return ok
	}
	e.mu.Unlock()

	out, err := e.run(ctx, e.Tools.FFmpeg, []string{"-hide_banner", "-h", "demuxer=hls"}, nil, 5*time.Second)
	if err != nil {
		// Do not cache transient failures (canceled prewarm, spawn hiccup):
		// the next job must be able to probe again.
		return false
	}
	ok := strings.Contains(out, "extension_picky")

	e.mu.Lock()
	e.pickyKnown, e.pickySupport = true, ok
	e.mu.Unlock()
	return ok
}

func (e *CommandEngine) ExtractAudio(ctx context.Context, media Media, seconds int, out string) error {
	if e.Tools.FFmpeg == "" {
		return ErrToolsUnavailable
	}
	if seconds <= 0 {
		seconds = 300
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
		return err
	}
	headers := make([]string, 0, len(media.Headers)+1)
	keys := make([]string, 0, len(media.Headers))
	for k := range media.Headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if strings.EqualFold(k, "Referer") && media.Referer != "" {
			continue
		}
		headers = append(headers, k+": "+media.Headers[k])
	}
	if media.Referer != "" {
		headers = append(headers, "Referer: "+media.Referer)
	}

	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error",
		"-protocol_whitelist", "file,http,tcp,crypto"}
	if media.HLS {
		args = append(args, "-allowed_extensions", "ALL")
		// ffmpeg 7.1+ defaults the HLS demuxer to extension_picky=true, which
		// rejects extensionless segment URLs even with allowed_extensions ALL.
		// Older builds treat the option as fatal, so only pass it when present.
		if e.hlsSupportsExtensionPicky(ctx) {
			args = append(args, "-extension_picky", "0")
		}
	}
	if len(headers) > 0 {
		args = append(args, "-headers", strings.Join(headers, "\r\n")+"\r\n")
	}
	args = append(args, "-t", fmt.Sprintf("%d", seconds), "-i", media.URL,
		"-vn", "-ac", "1", "-ar", "16000", "-c:a", "flac", "-y", out)
	if _, err := e.run(ctx, e.Tools.FFmpeg, args, nil, 90*time.Second); err != nil {
		return fmt.Errorf("extract audio: %w", err)
	}
	info, err := os.Stat(out)
	if err != nil || info.Size() == 0 {
		return errors.New("extract audio: empty output")
	}
	return nil
}

// Align runs two alass passes. The real CLI argument order is:
//
//	alass <reference audio/video> <incorrect subtitle> <output subtitle> [flags]
//
// The offset pass disables FPS guessing; the rate pass leaves it enabled so a
// genuine 25/23.976 mismatch can be detected.
func (e *CommandEngine) Align(ctx context.Context, referenceSRT, audioFile, workDir string) (AlignOutcome, error) {
	if e.Tools.Alass == "" {
		return AlignOutcome{}, ErrToolsUnavailable
	}
	raw, err := os.ReadFile(referenceSRT)
	if err != nil {
		return AlignOutcome{}, err
	}
	ref := ParseSRT(string(raw))
	if len(ref) < 3 {
		return AlignOutcome{}, errors.New("subsync: reference window has too few cues")
	}
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return AlignOutcome{}, err
	}
	offsetOut := filepath.Join(workDir, "alass-offset.srt")
	rateOut := filepath.Join(workDir, "alass-rate.srt")
	offsetLog, offsetErr := e.run(ctx, e.Tools.Alass,
		[]string{audioFile, referenceSRT, offsetOut, "-l", "-g"}, e.toolEnv(), 60*time.Second)
	rateLog, rateErr := e.run(ctx, e.Tools.Alass,
		[]string{audioFile, referenceSRT, rateOut, "-l"}, e.toolEnv(), 60*time.Second)

	var offsetOutcome, rateOutcome *AlignOutcome
	if offsetErr == nil {
		if cues, rerr := readCues(offsetOut); rerr == nil {
			if ao, aerr := AnalyzeAlignment(ref, cues); aerr == nil {
				offsetOutcome = &ao
			}
		}
	}
	if rateErr == nil {
		if cues, rerr := readCues(rateOut); rerr == nil {
			if ao, aerr := AnalyzeAlignment(ref, cues); aerr == nil {
				rateOutcome = &ao
			}
		}
	}

	anchors := make([]AlignOutcome, 0, 2)
	if offsetOutcome != nil {
		anchors = append(anchors, *offsetOutcome)
	}
	if rateOutcome != nil && (offsetOutcome == nil ||
		rateOutcome.Rate != offsetOutcome.Rate || rateOutcome.OffsetMs != offsetOutcome.OffsetMs) {
		anchors = append(anchors, *rateOutcome)
	}
	if len(anchors) > 0 {
		if verified, ok := e.verifyAlignment(ctx, referenceSRT, ref, audioFile, workDir, anchors); ok {
			if len(ParseAlassLog(offsetLog)) == 0 && len(ParseAlassLog(rateLog)) == 0 {
				verified.Warnings = append(verified.Warnings, "alass 未报告分块偏移")
			}
			return verified, nil
		}
	}

	// Audio verification is unavailable (no ffmpeg or undecodable audio):
	// fall back to the historical alass-only choice.
	if rateOutcome != nil && rateOutcome.RateAccepted {
		return *rateOutcome, nil
	}
	if offsetOutcome != nil {
		if len(ParseAlassLog(offsetLog)) == 0 && len(ParseAlassLog(rateLog)) == 0 {
			offsetOutcome.Warnings = append(offsetOutcome.Warnings, "alass 未报告分块偏移")
		}
		return *offsetOutcome, nil
	}
	if rateOutcome != nil {
		return *rateOutcome, nil
	}
	if offsetErr != nil {
		return AlignOutcome{}, fmt.Errorf("alass: %w", offsetErr)
	}
	if rateErr != nil {
		return AlignOutcome{}, fmt.Errorf("alass: %w", rateErr)
	}
	return AlignOutcome{}, errors.New("subsync: alass produced no parseable output")
}

func readCues(path string) ([]Cue, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	cues := ParseSRT(string(raw))
	if len(cues) == 0 {
		return nil, errors.New("empty subtitle")
	}
	return cues, nil
}

// AlignText aligns the original subtitle against a reference subtitle (ASR
// text) without audio. The result only corroborates the audio-based fit; it
// never replaces it.
func (e *CommandEngine) AlignText(ctx context.Context, referenceSRT, inputSRT, workDir string) (AlignOutcome, error) {
	if e.Tools.Alass == "" {
		return AlignOutcome{}, ErrToolsUnavailable
	}
	inRaw, err := os.ReadFile(inputSRT)
	if err != nil {
		return AlignOutcome{}, err
	}
	in := ParseSRT(string(inRaw))
	if len(in) < 3 {
		return AlignOutcome{}, errors.New("subsync: reference window has too few cues")
	}
	refRaw, err := os.ReadFile(referenceSRT)
	if err != nil {
		return AlignOutcome{}, err
	}
	if len(ParseSRT(string(refRaw))) < 3 {
		return AlignOutcome{}, errors.New("subsync: ASR reference has too few cues")
	}
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return AlignOutcome{}, err
	}
	out := filepath.Join(workDir, "alass-asr.srt")
	if _, err := e.run(ctx, e.Tools.Alass,
		[]string{referenceSRT, inputSRT, out, "-l"}, e.toolEnv(), 60*time.Second); err != nil {
		return AlignOutcome{}, fmt.Errorf("alass asr: %w", err)
	}
	cues, err := readCues(out)
	if err != nil {
		return AlignOutcome{}, err
	}
	return AnalyzeAlignment(in, cues)
}

func (e *CommandEngine) Transcribe(ctx context.Context, audioFile, workDir string) ([]Cue, error) {
	if e.Tools.Whisper == "" || e.Tools.WhisperModel == "" || e.Tools.FFmpeg == "" {
		return nil, ErrASRUnavailable
	}
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		return nil, err
	}
	wav := filepath.Join(workDir, "asr.wav")
	if _, err := e.run(ctx, e.Tools.FFmpeg,
		[]string{"-nostdin", "-hide_banner", "-loglevel", "error", "-i", audioFile,
			"-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", "-y", wav},
		nil, 60*time.Second); err != nil {
		return nil, fmt.Errorf("asr wav: %w", err)
	}
	prefix := filepath.Join(workDir, "asr")
	if _, err := e.run(ctx, e.Tools.Whisper,
		[]string{"-m", e.Tools.WhisperModel, "-f", wav, "-osrt", "-of", prefix, "-l", "ja"},
		nil, 300*time.Second); err != nil {
		return nil, fmt.Errorf("whisper: %w", err)
	}
	cues, err := readCues(prefix + ".srt")
	if err != nil {
		return nil, ErrASRNoSpeech
	}
	filtered := filterASR(cues)
	if len(filtered) < 5 || filtered[len(filtered)-1].StartMs-filtered[0].StartMs < 60_000 {
		return nil, ErrASRNoSpeech
	}
	return filtered, nil
}

var nonSpeechMarkers = []string{"[", "(", "（", "【", "音乐", "applause", "music"}

func filterASR(cues []Cue) []Cue {
	out := make([]Cue, 0, len(cues))
	for _, c := range cues {
		text := strings.TrimSpace(c.Text)
		lower := strings.ToLower(text)
		if text == "" || c.EndMs-c.StartMs > 8000 {
			continue
		}
		skip := false
		for _, m := range nonSpeechMarkers {
			if strings.HasPrefix(lower, m) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		fields := strings.Fields(lower)
		if len(fields) >= 4 {
			uniq := map[string]struct{}{}
			for _, f := range fields {
				uniq[f] = struct{}{}
			}
			if len(uniq) <= 2 {
				continue
			}
		}
		out = append(out, c)
	}
	return out
}

// Agreement computes the fraction of subtitle cues whose midpoint overlaps an
// ASR cue. It is used only as a secondary confidence signal.
func Agreement(subtitle, asr []Cue) float64 {
	if len(subtitle) == 0 || len(asr) == 0 {
		return 0
	}
	hit := 0
	j := 0
	for _, s := range subtitle {
		mid := (s.StartMs + s.EndMs) / 2
		for j < len(asr) && asr[j].EndMs < mid {
			j++
		}
		if j < len(asr) && asr[j].StartMs <= mid && mid <= asr[j].EndMs {
			hit++
		}
	}
	return float64(hit) / float64(len(subtitle))
}
