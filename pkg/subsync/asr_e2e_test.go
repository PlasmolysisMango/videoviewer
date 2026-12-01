package subsync

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// ASR orchestration tests. whisper.cpp itself is external and not bundled, so
// these use a stub shell script that mimics its CLI (-m/-f/-osrt/-of/-l) while
// ffmpeg and alass are the real binaries. That pins the parts we own: the
// 16 kHz mono conversion, the SRT ingestion/filter gates, and how ASR
// agreement feeds the manager's confidence.

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// writeStubWhisper creates an executable that copies the given SRT to the path
// requested via "-of <prefix>" (whisper writes <prefix>.srt).
func writeStubWhisper(t *testing.T, srtPath string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("stub whisper uses a POSIX shell script")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	script := filepath.Join(t.TempDir(), "whisper-stub.sh")
	body := "#!/bin/sh\n" +
		"of=\"\"\nprev=\"\"\n" +
		"for a in \"$@\"; do\n" +
		"  if [ \"$prev\" = \"-of\" ]; then of=\"$a\"; fi\n" +
		"  prev=\"$a\"\n" +
		"done\n" +
		"cp " + shellQuote(srtPath) + " \"$of.srt\"\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

func writeSRTFile(t *testing.T, cues []Cue) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "stub-whisper.srt")
	if err := os.WriteFile(p, []byte(RenderSRT(cues)), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func stubEngine(t *testing.T, whisperSRT string) *CommandEngine {
	t.Helper()
	base := DiscoverTools("", ToolPaths{})
	if base.FFmpeg == "" {
		t.Skip("ffmpeg not available")
	}
	model := filepath.Join(t.TempDir(), "ggml-test.bin")
	if err := os.WriteFile(model, []byte("model"), 0o600); err != nil {
		t.Fatal(err)
	}
	return NewCommandEngine(ToolPaths{
		Alass: base.Alass, FFmpeg: base.FFmpeg, FFprobe: base.FFprobe,
		Whisper: writeStubWhisper(t, whisperSRT), WhisperModel: model,
	})
}

func probeAudioParam(t *testing.T, ffprobe, file, entry string) string {
	t.Helper()
	out, err := exec.Command(ffprobe, "-v", "error", "-select_streams", "a:0",
		"-show_entries", "stream="+entry, "-of", "default=nw=1:nk=1", file).Output()
	if err != nil {
		t.Fatalf("ffprobe %s: %v", entry, err)
	}
	return strings.TrimSpace(string(out))
}

func TestTranscribeWithStubWhisper(t *testing.T) {
	valid := make([]Cue, 8)
	for i := range valid {
		start := int64(i) * 12_000
		valid[i] = Cue{StartMs: start, EndMs: start + 2500, Text: "テスト行 " + string(rune('A'+i))}
	}
	eng := stubEngine(t, writeSRTFile(t, valid))

	wav := filepath.Join(t.TempDir(), "speech.wav")
	gen := exec.Command(eng.Tools.FFmpeg, "-v", "error", "-f", "lavfi",
		"-i", "anullsrc=r=44100:cl=stereo", "-t", "130", "-y", wav)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate wav: %v (%s)", err, tail(string(out), 400))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	work := t.TempDir()
	cues, err := eng.Transcribe(ctx, wav, work)
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if len(cues) != len(valid) {
		t.Fatalf("cues=%d want %d", len(cues), len(valid))
	}
	if span := cues[len(cues)-1].StartMs - cues[0].StartMs; span < 60_000 {
		t.Fatalf("span=%d, want >= 60000", span)
	}
	// The whisper input must be 16 kHz mono PCM as the plan specifies.
	asrWav := filepath.Join(work, "asr.wav")
	if got := probeAudioParam(t, eng.Tools.FFprobe, asrWav, "sample_rate"); got != "16000" {
		t.Fatalf("asr wav sample_rate=%q, want 16000", got)
	}
	if got := probeAudioParam(t, eng.Tools.FFprobe, asrWav, "channels"); got != "1" {
		t.Fatalf("asr wav channels=%q, want 1", got)
	}

	reject := map[string][]Cue{
		"too few cues": {
			{StartMs: 0, EndMs: 2000, Text: "a"},
			{StartMs: 20_000, EndMs: 22_000, Text: "b"},
			{StartMs: 40_000, EndMs: 42_000, Text: "c"},
			{StartMs: 70_000, EndMs: 72_000, Text: "d"},
		},
		"span under one minute": func() []Cue {
			out := make([]Cue, 10)
			for i := range out {
				start := int64(i) * 3000
				out[i] = Cue{StartMs: start, EndMs: start + 2000, Text: "line"}
			}
			return out
		}(),
		"hallucinations only": {
			{StartMs: 0, EndMs: 2000, Text: "[音楽]"},
			{StartMs: 5000, EndMs: 7000, Text: "(拍手)"},
			{StartMs: 10_000, EndMs: 12_000, Text: "Music"},
			{StartMs: 15_000, EndMs: 17_000, Text: "【効果音】"},
			{StartMs: 20_000, EndMs: 22_000, Text: "la la la la"},
			{StartMs: 25_000, EndMs: 27_000, Text: "a a a a a a"},
		},
	}
	for name, cues := range reject {
		t.Run(name, func(t *testing.T) {
			eng := stubEngine(t, writeSRTFile(t, cues))
			_, err := eng.Transcribe(ctx, wav, t.TempDir())
			if !errors.Is(err, ErrASRNoSpeech) {
				t.Fatalf("err=%v, want ErrASRNoSpeech", err)
			}
		})
	}
}

// TestManagerASRCorroboratesRealTools runs the experimental ASR chain end to
// end: real extraction and audio alignment, stub whisper returning speech
// timings, then a real alass text alignment against those timings. A stub that
// returns the true speech timing must verify the audio result; one that echoes
// the (late) subtitle timing must be reported as non-corroborating without
// disturbing the audio-based recommendation.
func TestManagerASRCorroboratesRealTools(t *testing.T) {
	dir := os.Getenv("SUBSYNC_E2E_DIR")
	if dir == "" {
		t.Skip("set SUBSYNC_E2E_DIR to run the real-tool e2e test")
	}
	if runtime.GOOS == "windows" {
		t.Skip("stub whisper uses a POSIX shell script")
	}
	tools := DiscoverTools("", ToolPaths{})
	if tools.Alass == "" || tools.FFmpeg == "" || tools.FFprobe == "" {
		t.Fatalf("SUBSYNC_E2E_DIR is set but tools are missing: %+v", tools)
	}
	wav := filepath.Join(dir, "sample150.wav")
	shiftedRaw, err := os.ReadFile(filepath.Join(dir, "shift150.srt"))
	if err != nil {
		t.Fatalf("missing e2e fixture: %v", err)
	}
	shiftedCues := ParseSRT(string(shiftedRaw))
	if len(shiftedCues) < 12 {
		t.Fatalf("shift fixture has %d cues, want >= 12", len(shiftedCues))
	}

	run := func(t *testing.T, whisperSRT string) SyncResult {
		cache, err := NewCache(t.TempDir(), 64<<20)
		if err != nil {
			t.Fatal(err)
		}
		settings := DefaultSettings()
		settings.ASREnabled = true
		m := NewManager(stubEngine(t, whisperSRT), cache, t.TempDir(), settings)
		t.Cleanup(m.Close)

		spec := JobSpec{
			Code:           "MISSAV-ASR",
			PlaybackSource: "missav|",
			Subtitle:       SubtitleMeta{Source: "test", Name: "shift150.srt"},
			Cues:           shiftedCues,
			Media:          Media{URL: wav},
			Priority:       PriorityDemand,
		}
		job, cached, err := m.Submit(spec)
		if err != nil || cached != nil || job == nil {
			t.Fatalf("submit job=%v cached=%v err=%v", job, cached, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		done, err := m.Wait(ctx, job.ID)
		if err != nil {
			t.Fatalf("wait: %v", err)
		}
		if done.State != JobDone || done.Result == nil {
			t.Fatalf("job=%+v", done)
		}
		if done.Result.OffsetMs < -7600 || done.Result.OffsetMs > -7000 {
			t.Fatalf("audio offset=%dms, want about -7100", done.Result.OffsetMs)
		}
		return *done.Result
	}

	t.Run("corroborates", func(t *testing.T) {
		res := run(t, filepath.Join(dir, "trusted150.srt"))
		if !res.ASRUsed || !res.ASRVerified || res.ASRDidNotVerify {
			t.Fatalf("result=%+v, want ASR verified", res)
		}
	})
	t.Run("diverges", func(t *testing.T) {
		// Whisper returning the subtitle's own (late) timing disagrees with the
		// audio, so the chain must mark it non-corroborating.
		res := run(t, filepath.Join(dir, "shift150.srt"))
		if !res.ASRUsed || res.ASRVerified || !res.ASRDidNotVerify {
			t.Fatalf("result=%+v, want ASR not verified", res)
		}
	})
}
