package subsync

import (
	"fmt"
	"math"
)

// Confidence levels. Only "high" is allowed to interrupt the user with a
// confirmation dialog; medium is shown in the subtitle panel and low is kept
// silent.
type Confidence string

const (
	ConfidenceHigh   Confidence = "high"
	ConfidenceMedium Confidence = "medium"
	ConfidenceLow    Confidence = "low"
)

// FitStats are the explainable inputs to a confidence decision.
type FitStats struct {
	CueCount        int
	SpanMs          int64
	OffsetMs        int
	Rate            float64
	RawRate         float64
	RMSMs           float64
	FirstHalfRMSMs  float64
	SecondHalfRMSMs float64
}

// knownFrameRates are real 24/23.976/25 family corrections. A 0.1% drift
// (24 vs 23.976) is deliberately absent: alass frequently reports it and it is
// almost always noise when the offset is the real fix.
var knownFrameRates = []float64{
	25.0 / 23.976, // 1.042709
	25.0 / 24.0,   // 1.041667
	23.976 / 25.0, // 0.959040
	24.0 / 25.0,   // 0.96
}

func knownRate(raw float64) (float64, bool) {
	best, bestDiff := 1.0, math.Inf(1)
	found := false
	for _, r := range knownFrameRates {
		// Snap to the nearest family: 25/24 and 25/23.976 differ by 0.001,
		// so a first-match scan would misfit one of them by ~1s over 15min.
		if d := math.Abs(raw - r); d <= 0.003 && d < bestDiff {
			best, bestDiff, found = r, d, true
		}
	}
	return best, found
}

// NormalizeRate clamps a fitted slope to a known frame-rate correction or 1.0.
func NormalizeRate(raw float64) (rate float64, accepted bool) {
	if math.Abs(raw-1) < 0.004 {
		return 1, false
	}
	if r, ok := knownRate(raw); ok {
		return r, true
	}
	return 1, false
}

// Evaluate applies the thresholds from the implementation plan.
func Evaluate(st FitStats) (Confidence, []string) {
	warnings := make([]string, 0, 2)
	if math.Abs(float64(st.OffsetMs)) > 300_000 {
		warnings = append(warnings, "偏移超过 5 分钟，已丢弃")
		return ConfidenceLow, warnings
	}
	rateAccepted := math.Abs(st.Rate-1) > 0.004
	if !rateAccepted && math.Abs(st.RawRate-1) >= 0.004 {
		warnings = append(warnings, "检测到无法识别的帧率变化，仅采用偏移")
	}
	// A rate correction only qualifies for high confidence with strong
	// evidence, but an unproven rate must not skip the medium/low gate either:
	// fall through to the regular thresholds so weak fits stay "low".
	rateEligible := true
	if rateAccepted && (st.RMSMs > 150 || st.SpanMs < 120_000 ||
		st.FirstHalfRMSMs > 250 || st.SecondHalfRMSMs > 250) {
		rateEligible = false
		warnings = append(warnings, "帧率校正证据不足，结果仅供参考")
	}
	if rateEligible && st.CueCount >= 12 && st.SpanMs >= 90_000 && st.RMSMs <= 200 &&
		math.Abs(float64(st.OffsetMs)) <= 120_000 {
		return ConfidenceHigh, warnings
	}
	if st.CueCount >= 6 && st.SpanMs >= 60_000 && st.RMSMs <= 500 &&
		math.Abs(float64(st.OffsetMs)) <= 300_000 {
		return ConfidenceMedium, warnings
	}
	if st.CueCount < 6 {
		warnings = append(warnings, "对白片段过少，结果仅供参考")
	} else if st.RMSMs > 500 {
		warnings = append(warnings, "拟合残差过大，结果不可靠")
	}
	return ConfidenceLow, warnings
}

func fmtRate(r float64) string {
	return fmt.Sprintf("%.6f", r)
}
