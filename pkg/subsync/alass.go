package subsync

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// AlignOutcome is the fitted transform between the original subtitle and
// alass' corrected output. The client semantics are:
//
//	displayTime = sourceTime * Rate + OffsetMs
type AlignOutcome struct {
	OffsetMs        int        `json:"offset_ms"`
	Rate            float64    `json:"rate"`
	RawRate         float64    `json:"raw_rate"`
	RateAccepted    bool       `json:"rate_accepted"`
	Confidence      Confidence `json:"confidence"`
	FitRMSMs        float64    `json:"fit_rms_ms"`
	FirstHalfRMSMs  float64    `json:"first_half_rms_ms"`
	SecondHalfRMSMs float64    `json:"second_half_rms_ms"`
	CueCount        int        `json:"cue_count"`
	SpanMs          int64      `json:"span_ms"`
	VerifyScore     float64    `json:"verify_score,omitempty"`
	VerifyMargin    float64    `json:"verify_margin,omitempty"`
	Warnings        []string   `json:"warnings,omitempty"`
}

func (o AlignOutcome) String() string {
	return fmt.Sprintf("offset=%dms rate=%s confidence=%s rms=%.1fms",
		o.OffsetMs, strconv.FormatFloat(o.Rate, 'f', 6, 64), o.Confidence, o.FitRMSMs)
}

type pair struct {
	in  float64
	out float64
}

// AnalyzeAlignment fits out = rate*in + offset over the middle 80% of paired
// cue starts, skipping cues alass clamped to zero at the start of the file.
func AnalyzeAlignment(ref, out []Cue) (AlignOutcome, error) {
	if len(ref) < 3 || len(out) < 3 {
		return AlignOutcome{}, errors.New("subsync: too few cues to fit")
	}
	if len(ref) != len(out) {
		return AlignOutcome{}, fmt.Errorf("subsync: alass changed cue count (%d -> %d)", len(ref), len(out))
	}
	rs := append([]Cue(nil), ref...)
	os := append([]Cue(nil), out...)
	sort.SliceStable(rs, func(i, j int) bool { return rs[i].StartMs < rs[j].StartMs })
	sort.SliceStable(os, func(i, j int) bool { return os[i].StartMs < os[j].StartMs })

	all := make([]pair, 0, len(rs))
	for i := range rs {
		if os[i].StartMs <= 0 {
			continue
		}
		all = append(all, pair{in: float64(rs[i].StartMs), out: float64(os[i].StartMs)})
	}
	if len(all) < 3 {
		return AlignOutcome{}, errors.New("subsync: no usable cue pairs")
	}
	lo := len(all) / 10
	hi := len(all) - lo
	if hi-lo < 3 {
		lo, hi = 0, len(all)
	}
	use := all[lo:hi]

	var sx, sy, sxx, sxy float64
	for _, p := range use {
		sx += p.in
		sy += p.out
		sxx += p.in * p.in
		sxy += p.in * p.out
	}
	n := float64(len(use))
	meanX := sx / n
	meanY := sy / n
	varX := sxx/n - meanX*meanX

	rawRate := 1.0
	offset := 0.0
	if varX > 1e-6 {
		cov := sxy/n - meanX*meanY
		rawRate = cov / varX
		if math.IsNaN(rawRate) || math.IsInf(rawRate, 0) {
			rawRate = 1
		}
	}
	rate, accepted := NormalizeRate(rawRate)
	if accepted {
		offset = meanY - rate*meanX
	} else {
		rate = 1
		offset = meanY - meanX
	}

	rms := 0.0
	half := len(use) / 2
	fh := 0.0
	sh := 0.0
	for i, p := range use {
		d := p.out - (rate*p.in + offset)
		rms += d * d
		if i < half {
			fh += d * d
		} else {
			sh += d * d
		}
	}
	rms = math.Sqrt(rms / n)
	if half > 0 {
		fh = math.Sqrt(fh / float64(half))
	}
	if len(use)-half > 0 {
		sh = math.Sqrt(sh / float64(len(use)-half))
	}

	span := rs[len(rs)-1].StartMs - rs[0].StartMs
	stats := FitStats{
		CueCount:        len(use),
		SpanMs:          span,
		OffsetMs:        int(math.Round(offset)),
		Rate:            rate,
		RawRate:         rawRate,
		RMSMs:           rms,
		FirstHalfRMSMs:  fh,
		SecondHalfRMSMs: sh,
	}
	confidence, warnings := Evaluate(stats)
	if confidence == ConfidenceLow && math.Abs(float64(stats.OffsetMs)) > 300_000 {
		return AlignOutcome{}, errors.New("subsync: fitted offset exceeds 5 minutes")
	}
	return AlignOutcome{
		OffsetMs:        stats.OffsetMs,
		Rate:            rate,
		RawRate:         rawRate,
		RateAccepted:    accepted,
		Confidence:      confidence,
		FitRMSMs:        rms,
		FirstHalfRMSMs:  fh,
		SecondHalfRMSMs: sh,
		CueCount:        stats.CueCount,
		SpanMs:          span,
		Warnings:        warnings,
	}, nil
}

// alass 2.0 renders the block delta with subparse's time format,
// "[-]H:MM:SS.mmm", e.g.
// "shifted block of 12 subtitles with length 0:00:33.000 by -0:00:07.214".
// Older builds printed raw milliseconds, so both forms are accepted.
var alassShiftRe = regexp.MustCompile(`shifted block of (\d+) subtitles.*?by (-?\d+:\d{2}:\d{2}\.\d{3}|[+-]?\d+)`)

func parseAlassShift(token string) (int, bool) {
	if !strings.Contains(token, ":") {
		ms, err := strconv.Atoi(token)
		return ms, err == nil
	}
	neg := strings.HasPrefix(token, "-")
	token = strings.TrimPrefix(token, "-")
	h, rest, ok1 := strings.Cut(token, ":")
	m, sms, ok2 := strings.Cut(rest, ":")
	s, frac, ok3 := strings.Cut(sms, ".")
	if !ok1 || !ok2 || !ok3 {
		return 0, false
	}
	hi, err1 := strconv.Atoi(h)
	mi, err2 := strconv.Atoi(m)
	si, err3 := strconv.Atoi(s)
	fi, err4 := strconv.Atoi(frac)
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
		return 0, false
	}
	ms := ((hi*60+mi)*60+si)*1000 + fi
	if neg {
		ms = -ms
	}
	return ms, true
}

// BlockShift is a "shifted block" line from alass' log.
type BlockShift struct {
	Count   int
	ShiftMs int
}

// ParseAlassLog extracts block shifts for diagnostics and tests. It is not the
// source of truth for the final transform; the fitted output SRT is.
func ParseAlassLog(logText string) []BlockShift {
	matches := alassShiftRe.FindAllStringSubmatch(logText, -1)
	out := make([]BlockShift, 0, len(matches))
	for _, m := range matches {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		shift, ok := parseAlassShift(m[2])
		if !ok {
			continue
		}
		out = append(out, BlockShift{Count: n, ShiftMs: shift})
	}
	return out
}

func (o AlignOutcome) MarshalJSON() ([]byte, error) {
	type alias AlignOutcome
	return json.Marshal(alias(o))
}
