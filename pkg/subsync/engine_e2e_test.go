package subsync

import (
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestEngineEndToEndRealTools drives the real ffmpeg/alass binaries over the
// 150-second MissAV sample: a subtitle shifted +7.3s and one stretched by
// 1.0427x (25 vs 23.976 fps). It is skipped unless SUBSYNC_E2E_DIR points at a
// directory holding sample150.wav, trusted150.srt, shift150.srt and
// rate150.srt; tools come from ALASS_BIN/FFMPEG_BIN/FFPROBE_BIN or PATH.
func TestEngineEndToEndRealTools(t *testing.T) {
	dir := os.Getenv("SUBSYNC_E2E_DIR")
	if dir == "" {
		t.Skip("set SUBSYNC_E2E_DIR to run the real-tool e2e test")
	}
	tools := DiscoverTools("", ToolPaths{})
	if tools.Alass == "" || tools.FFmpeg == "" || tools.FFprobe == "" {
		t.Fatalf("SUBSYNC_E2E_DIR is set but tools are missing: %+v", tools)
	}
	wav := filepath.Join(dir, "sample150.wav")
	trusted := filepath.Join(dir, "trusted150.srt")
	shifted := filepath.Join(dir, "shift150.srt")
	stretched := filepath.Join(dir, "rate150.srt")
	for _, p := range []string{wav, trusted, shifted, stretched} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("missing e2e fixture: %v", err)
		}
	}
	eng := NewCommandEngine(tools)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	work := t.TempDir()

	flac := filepath.Join(work, "audio.flac")
	if err := eng.ExtractAudio(ctx, Media{URL: wav}, 300, flac); err != nil {
		t.Fatalf("ExtractAudio: %v", err)
	}
	if info, err := os.Stat(flac); err != nil || info.Size() == 0 {
		t.Fatalf("empty extraction output: %v", err)
	}
	if dur := probeDuration(t, tools.FFprobe, flac); dur < 145 || dur > 155 {
		t.Fatalf("extracted audio duration %.2fs, want ~150s", dur)
	}

	trustedCues := ParseSRT(readFile(t, trusted))

	assertDisplay := func(t *testing.T, input string, out AlignOutcome) {
		t.Helper()
		cues := ParseSRT(readFile(t, input))
		if len(cues) != len(trustedCues) {
			t.Fatalf("cue count changed: %d vs %d", len(cues), len(trustedCues))
		}
		checked := 0
		for i := len(cues) / 5; i < len(cues)*4/5; i++ {
			display := float64(cues[i].StartMs)*out.Rate + float64(out.OffsetMs)
			if d := math.Abs(display - float64(trustedCues[i].StartMs)); d > 400 {
				t.Fatalf("cue %d displays at %.0fms, want %.0fms (off by %.0fms)",
					i, display, float64(trustedCues[i].StartMs), d)
			}
			checked++
		}
		if checked < 10 {
			t.Fatalf("only %d cues checked", checked)
		}
	}

	t.Run("shift", func(t *testing.T) {
		out, err := eng.Align(ctx, shifted, wav, filepath.Join(work, "shift"))
		if err != nil {
			t.Fatalf("Align: %v", err)
		}
		t.Logf("shift outcome: %s", out)
		if out.OffsetMs < -7600 || out.OffsetMs > -7000 {
			t.Fatalf("offset %dms, want ~-7300ms", out.OffsetMs)
		}
		if out.RateAccepted || math.Abs(out.Rate-1) > 1e-9 {
			t.Fatalf("0.1%% fps guess must stay at rate 1, got %v", out.Rate)
		}
		if out.Confidence != ConfidenceHigh {
			t.Fatalf("confidence %s, want high (rms %.1fms)", out.Confidence, out.FitRMSMs)
		}
		assertDisplay(t, shifted, out)
	})

	t.Run("rate", func(t *testing.T) {
		out, err := eng.Align(ctx, stretched, wav, filepath.Join(work, "rate"))
		if err != nil {
			t.Fatalf("Align: %v", err)
		}
		t.Logf("rate outcome: %s", out)
		if !out.RateAccepted {
			t.Fatalf("fps correction not accepted (raw %v)", out.RawRate)
		}
		if out.Rate < 0.95 || out.Rate > 0.97 {
			t.Fatalf("rate %v, want ~0.959 (23.976/25)", out.Rate)
		}
		if out.Confidence != ConfidenceHigh {
			t.Fatalf("confidence %s, want high (rms %.1fms)", out.Confidence, out.FitRMSMs)
		}
		assertDisplay(t, stretched, out)
	})
}

// TestEngineEndToEndTrailingAudio covers the failure mode where the extracted
// window contains speech after the subtitle's coverage: alass' global block
// then locks onto the wrong dialogue. It uses the 300-second sample whose
// first 150 seconds follow trusted150.srt and requires sample.wav in
// SUBSYNC_E2E_DIR.
func TestEngineEndToEndTrailingAudio(t *testing.T) {
	dir := os.Getenv("SUBSYNC_E2E_DIR")
	if dir == "" {
		t.Skip("set SUBSYNC_E2E_DIR to run the real-tool e2e test")
	}
	tools := DiscoverTools("", ToolPaths{})
	if tools.Alass == "" || tools.FFmpeg == "" || tools.FFprobe == "" {
		t.Fatalf("SUBSYNC_E2E_DIR is set but tools are missing: %+v", tools)
	}
	wav := filepath.Join(dir, "sample.wav")
	trustedPath := filepath.Join(dir, "trusted150.srt")
	trusted, err := os.ReadFile(trustedPath)
	if err != nil {
		t.Skipf("sample.wav fixture unavailable: %v", err)
	}
	work := t.TempDir()
	shifted := filepath.Join(work, "shift7214.srt")
	late := filepath.Join(work, "late30000.srt")
	if err := os.WriteFile(shifted, []byte(shiftSRT(string(trusted), 7214)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(late, []byte(shiftSRT(string(trusted), 30000)), 0o600); err != nil {
		t.Fatal(err)
	}

	eng := NewCommandEngine(tools)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	for _, tc := range []struct {
		name string
		srt  string
		want int
	}{
		{"shifted", shifted, -7214},
		{"late", late, -30000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := eng.Align(ctx, tc.srt, wav, filepath.Join(work, tc.name))
			if err != nil {
				t.Fatalf("Align: %v", err)
			}
			t.Logf("%s: %s score=%.3f margin=%.3f", tc.name, out, out.VerifyScore, out.VerifyMargin)
			if d := out.OffsetMs - tc.want; d < -400 || d > 400 {
				t.Fatalf("offset %dms, want %d±400ms", out.OffsetMs, tc.want)
			}
			if out.RateAccepted || math.Abs(out.Rate-1) > 1e-9 {
				t.Fatalf("trailing audio must not invent an fps change, got %v", out.Rate)
			}
			if out.Confidence != ConfidenceHigh {
				t.Fatalf("confidence %s, want high (score %.3f margin %.3f)", out.Confidence, out.VerifyScore, out.VerifyMargin)
			}
			if out.VerifyScore < verifyMinHighScore {
				t.Fatalf("verify score %.3f below high threshold", out.VerifyScore)
			}
		})
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(raw)
}

func probeDuration(t *testing.T, ffprobe, path string) float64 {
	t.Helper()
	cmd := exec.Command(ffprobe, "-v", "error", "-show_entries", "format=duration",
		"-of", "default=nw=1:nk=1", path)
	raw, err := cmd.Output()
	if err != nil {
		t.Fatalf("ffprobe: %v", err)
	}
	dur, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
	if err != nil {
		t.Fatalf("ffprobe duration %q: %v", raw, err)
	}
	return dur
}
