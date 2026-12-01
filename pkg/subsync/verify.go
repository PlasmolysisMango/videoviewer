package subsync

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// alass -l emits one affine block, so its internal fit residual is zero by
// construction and says nothing about whether the block matched the right
// audio. Verification therefore decodes the extracted audio, computes a
// short-time loudness track and correlates it with the subtitle activity
// under a candidate transform. Trailing audio, a second dialogue copy or a
// spurious fps guess all show up as a low correlation and lose to the
// transform that really lands the cues on speech.

const (
	activitySampleRate = 16000
	activityFrameMS    = 20

	verifyScanRangeMs = 12000
	verifyScanStepMs  = 50

	verifyMinHighScore = 0.45
	verifyMinMedium    = 0.30
	verifyMinMargin    = 0.04
	// Only move away from alass when the correlation gain is real.
	verifySnapGain  = 0.010
	verifyPlateauMs = 1500
	// Skip cropping unless there is a meaningful tail of audio beyond the
	// subtitle's predicted position.
	verifyCropMinTrailMs = 5000
	verifyCropMarginMs   = 3000
)

var errActivityUninformative = errors.New("subsync: audio activity too uniform to verify")

type audioActivity struct {
	db       []float32
	floor    float32
	upper    float32
	frameSec float64

	inside []int32
	gen    int32
}

type alignCandidate struct {
	outcome AlignOutcome
	offset  float64
	score   float64
}

func (e *CommandEngine) buildActivity(ctx context.Context, audioFile, workDir string) (*audioActivity, error) {
	if e.Tools.FFmpeg == "" {
		return nil, ErrToolsUnavailable
	}
	pcmPath := filepath.Join(workDir, "verify.pcm")
	defer os.Remove(pcmPath)
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y",
		"-i", audioFile, "-vn", "-ac", "1", "-ar", "16000", "-f", "s16le", pcmPath}
	if _, err := e.run(ctx, e.Tools.FFmpeg, args, nil, 60*time.Second); err != nil {
		return nil, err
	}
	f, err := os.Open(pcmPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	frameSamples := activitySampleRate * activityFrameMS / 1000
	buf := make([]byte, frameSamples*2)
	raw := make([]float32, 0, 4096)
	for {
		n, rerr := io.ReadFull(f, buf)
		if n >= 2 {
			var sum float64
			for i := 0; i+1 < n; i += 2 {
				s := float64(int16(binary.LittleEndian.Uint16(buf[i:])))
				sum += s * s
			}
			rms := math.Sqrt(sum/float64(n/2)) / 32768
			raw = append(raw, float32(20*math.Log10(rms+1e-6)))
		}
		if rerr != nil {
			break
		}
	}
	if len(raw) < 50 {
		return nil, errors.New("subsync: audio too short to verify")
	}
	smoothed := make([]float32, len(raw))
	for i := range raw {
		lo, hi := i-1, i+1
		if lo < 0 {
			lo = 0
		}
		if hi >= len(raw) {
			hi = len(raw) - 1
		}
		var sum float32
		for j := lo; j <= hi; j++ {
			sum += raw[j]
		}
		smoothed[i] = sum / float32(hi-lo+1)
	}
	sorted := append([]float32(nil), smoothed...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	floor := sorted[len(sorted)/10]
	upper := sorted[len(sorted)*95/100]
	if upper-floor < 6 {
		return nil, errActivityUninformative
	}
	return &audioActivity{
		db: smoothed, floor: floor, upper: upper,
		frameSec: float64(activityFrameMS) / 1000,
		inside:   make([]int32, len(smoothed)),
	}, nil
}

// score returns the Pearson correlation between subtitle activity (1 inside a
// cue) and loudness under display = rate*source + offset, over the candidate's
// own span plus two seconds of context.
func (a *audioActivity) score(cues []Cue, rate, offsetMs float64) (float64, bool) {
	if len(cues) < 3 || len(a.db) == 0 {
		return 0, false
	}
	first := float64(cues[0].StartMs)*rate + offsetMs
	last := float64(cues[len(cues)-1].EndMs)*rate + offsetMs
	lo := int(math.Floor((first - 2000) / 1000 / a.frameSec))
	hi := int(math.Ceil((last + 2000) / 1000 / a.frameSec))
	if lo < 0 {
		lo = 0
	}
	if hi >= len(a.db) {
		hi = len(a.db) - 1
	}
	if hi-lo < 50 {
		return 0, false
	}

	a.gen++
	if a.gen <= 0 {
		for i := range a.inside {
			a.inside[i] = 0
		}
		a.gen = 1
	}
	gen := a.gen
	for _, c := range cues {
		start := (float64(c.StartMs)*rate + offsetMs) / 1000
		end := (float64(c.EndMs)*rate + offsetMs) / 1000
		i0 := int(math.Floor(start / a.frameSec))
		i1 := int(math.Ceil(end / a.frameSec))
		if i0 < lo {
			i0 = lo
		}
		if i1 > hi {
			i1 = hi
		}
		for i := i0; i <= i1 && i < len(a.inside); i++ {
			a.inside[i] = gen
		}
	}

	var n, sumS, sumA, sumSS, sumAA, sumSA float64
	span := float64(a.upper - a.floor)
	for i := lo; i <= hi; i++ {
		s := 0.0
		if a.inside[i] == gen {
			s = 1
		}
		av := (float64(a.db[i]) - float64(a.floor)) / span
		if av < 0 {
			av = 0
		} else if av > 1 {
			av = 1
		}
		n++
		sumS += s
		sumA += av
		sumSS += s * s
		sumAA += av * av
		sumSA += s * av
	}
	varS := sumSS - sumS*sumS/n
	varA := sumAA - sumA*sumA/n
	if varS <= 1e-9 || varA <= 1e-9 {
		return 0, false
	}
	return (sumSA - sumS*sumA/n) / math.Sqrt(varS*varA), true
}

// search refines one alass outcome by scanning the offset around it at the
// outcome's rate. The alass offset is kept unless another offset correlates
// clearly better.
func (a *audioActivity) search(cues []Cue, anchor AlignOutcome) (alignCandidate, bool) {
	base := float64(anchor.OffsetMs)
	baseScore, ok := a.score(cues, anchor.Rate, base)
	if !ok {
		return alignCandidate{}, false
	}
	bestOffset, bestScore := base, baseScore
	for delta := -verifyScanRangeMs; delta <= verifyScanRangeMs; delta += verifyScanStepMs {
		if delta == 0 {
			continue
		}
		offset := base + float64(delta)
		if s, ok := a.score(cues, anchor.Rate, offset); ok && s > bestScore {
			bestOffset, bestScore = offset, s
		}
	}
	if bestScore-baseScore < verifySnapGain {
		bestOffset, bestScore = base, baseScore
	}
	return alignCandidate{outcome: anchor, offset: bestOffset, score: bestScore}, true
}

// selectCandidate dedupes equivalent transforms and returns the best one plus
// its margin over the runner-up. With a single surviving transform the margin
// is measured against the score 1.5s away, so a broad uninformative peak does
// not earn high confidence.
func (a *audioActivity) selectCandidate(cues []Cue, cands []alignCandidate) (alignCandidate, float64, bool) {
	if len(cands) == 0 {
		return alignCandidate{}, 0, false
	}
	uniq := make([]alignCandidate, 0, len(cands))
	for _, c := range cands {
		merged := false
		for i := range uniq {
			if math.Abs(uniq[i].outcome.Rate-c.outcome.Rate) < 1e-9 &&
				math.Abs(uniq[i].offset-c.offset) < 500 {
				if c.score > uniq[i].score {
					uniq[i] = c
				}
				merged = true
				break
			}
		}
		if !merged {
			uniq = append(uniq, c)
		}
	}
	sort.SliceStable(uniq, func(i, j int) bool { return uniq[i].score > uniq[j].score })
	best := uniq[0]
	runner := math.Inf(-1)
	if len(uniq) > 1 {
		runner = uniq[1].score
	} else {
		for _, delta := range []float64{-verifyPlateauMs, verifyPlateauMs} {
			if s, ok := a.score(cues, best.outcome.Rate, best.offset+delta); ok && s > runner {
				runner = s
			}
		}
		if math.IsInf(runner, -1) {
			runner = 0
		}
	}
	return best, best.score - runner, true
}

func verifyConfidence(score, margin float64) Confidence {
	switch {
	case score >= verifyMinHighScore && margin >= verifyMinMargin:
		return ConfidenceHigh
	case score >= verifyMinMedium:
		return ConfidenceMedium
	default:
		return ConfidenceLow
	}
}

func confidenceRank(c Confidence) int {
	switch c {
	case ConfidenceHigh:
		return 2
	case ConfidenceMedium:
		return 1
	default:
		return 0
	}
}

func minConfidence(a, b Confidence) Confidence {
	if confidenceRank(a) <= confidenceRank(b) {
		return a
	}
	return b
}

func roundScore(v float64) float64 {
	return math.Round(v*1000) / 1000
}

// verifyAlignment scores every candidate against the audio and returns the
// best transform with an evidence-based confidence. The second return value
// is false when no candidate could be scored.
func (e *CommandEngine) verifyAlignment(ctx context.Context, referenceSRT string, ref []Cue, audioFile, workDir string, anchors []AlignOutcome) (AlignOutcome, bool) {
	if len(anchors) == 0 {
		return AlignOutcome{}, false
	}
	anchors = append(anchors, e.cropAnchors(ctx, referenceSRT, ref, audioFile, workDir, anchors)...)

	activity, err := e.buildActivity(ctx, audioFile, workDir)
	if err != nil {
		if errors.Is(err, errActivityUninformative) {
			out := anchors[0]
			for _, anchor := range anchors {
				if anchor.RateAccepted {
					out = anchor
					break
				}
			}
			out.Confidence = minConfidence(out.Confidence, ConfidenceMedium)
			out.Warnings = append(out.Warnings, "音频背景过于均匀，无法校验对齐")
			return out, true
		}
		return AlignOutcome{}, false
	}

	cands := make([]alignCandidate, 0, len(anchors))
	for _, anchor := range anchors {
		if c, ok := activity.search(ref, anchor); ok {
			cands = append(cands, c)
		}
	}
	best, margin, ok := activity.selectCandidate(ref, cands)
	if !ok {
		return AlignOutcome{}, false
	}

	out := best.outcome
	out.OffsetMs = int(math.Round(best.offset))
	out.RateAccepted = math.Abs(out.Rate-1) > 1e-9
	out.VerifyScore = roundScore(best.score)
	out.VerifyMargin = roundScore(margin)
	stats := FitStats{
		CueCount:        out.CueCount,
		SpanMs:          out.SpanMs,
		OffsetMs:        out.OffsetMs,
		Rate:            out.Rate,
		RawRate:         out.RawRate,
		RMSMs:           out.FitRMSMs,
		FirstHalfRMSMs:  out.FirstHalfRMSMs,
		SecondHalfRMSMs: out.SecondHalfRMSMs,
	}
	geometry, warnings := Evaluate(stats)
	out.Confidence = minConfidence(geometry, verifyConfidence(best.score, margin))
	out.Warnings = warnings
	if math.Abs(best.offset-float64(best.outcome.OffsetMs)) >= 300 {
		out.Warnings = append(out.Warnings, "已按音频相关性校正偏移")
	}
	if out.Confidence == ConfidenceLow && geometry != ConfidenceLow {
		out.Warnings = append(out.Warnings, "音频相关性校验不足，结果仅供参考")
	}
	if math.Abs(out.Rate-1) <= 1e-9 {
		for _, anchor := range anchors {
			if anchor.RateAccepted {
				out.Warnings = append(out.Warnings, "已忽略未获音频印证的帧率校正")
				break
			}
		}
	}
	return out, true
}

// cropAnchors re-runs alass on the audio trimmed near the subtitle's predicted
// end. Trailing dialogue/music beyond the subtitle can drag the global block to
// a wrong offset; the trimmed pass usually locks onto the right dialogue and is
// kept only if the correlation score prefers it.
func (e *CommandEngine) cropAnchors(ctx context.Context, referenceSRT string, ref []Cue, audioFile, workDir string, anchors []AlignOutcome) []AlignOutcome {
	if e.Tools.FFmpeg == "" || e.Tools.FFprobe == "" || e.Tools.Alass == "" {
		return nil
	}
	dur, err := e.probeSeconds(ctx, audioFile)
	if err != nil || dur <= 0 {
		return nil
	}
	predictedEnd := float64(ref[len(ref)-1].EndMs) + float64(anchors[0].OffsetMs)
	if dur*1000-predictedEnd <= verifyCropMinTrailMs {
		return nil
	}
	cropMs := predictedEnd - verifyCropMarginMs
	if cropMs <= float64(ref[0].EndMs) {
		return nil
	}
	cropPath := filepath.Join(workDir, "align-crop.flac")
	if err := e.cropAudio(ctx, audioFile, cropMs/1000, cropPath); err != nil {
		return nil
	}
	defer os.Remove(cropPath)

	offsetOut := filepath.Join(workDir, "crop-offset.srt")
	rateOut := filepath.Join(workDir, "crop-rate.srt")
	_, _ = e.run(ctx, e.Tools.Alass, []string{cropPath, referenceSRT, offsetOut, "-l", "-g"}, e.toolEnv(), 60*time.Second)
	_, _ = e.run(ctx, e.Tools.Alass, []string{cropPath, referenceSRT, rateOut, "-l"}, e.toolEnv(), 60*time.Second)

	var out []AlignOutcome
	if cues, err := readCues(offsetOut); err == nil {
		if ao, aerr := AnalyzeAlignment(ref, cues); aerr == nil {
			out = append(out, ao)
		}
	}
	if cues, err := readCues(rateOut); err == nil {
		if ao, aerr := AnalyzeAlignment(ref, cues); aerr == nil {
			out = append(out, ao)
		}
	}
	return out
}

func (e *CommandEngine) probeSeconds(ctx context.Context, path string) (float64, error) {
	out, err := e.run(ctx, e.Tools.FFprobe,
		[]string{"-v", "error", "-show_entries", "format=duration", "-of", "csv=p=0", path},
		nil, 15*time.Second)
	if err != nil {
		return 0, err
	}
	return strconv.ParseFloat(strings.TrimSpace(out), 64)
}

func (e *CommandEngine) cropAudio(ctx context.Context, in string, seconds float64, out string) error {
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y",
		"-i", in, "-t", strconv.FormatFloat(seconds, 'f', 3, 64),
		"-vn", "-ac", "1", "-ar", "16000", "-c:a", "flac", out}
	_, err := e.run(ctx, e.Tools.FFmpeg, args, nil, 60*time.Second)
	return err
}
