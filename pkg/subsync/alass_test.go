package subsync

import (
	"math"
	"testing"
)

func makeCues(n int) []Cue {
	cues := make([]Cue, n)
	for i := range cues {
		start := int64(i+1) * 5000
		cues[i] = Cue{StartMs: start, EndMs: start + 2000, Text: "x"}
	}
	return cues
}

func TestAnalyzeAlignmentOffset(t *testing.T) {
	ref := makeCues(20)
	out := make([]Cue, len(ref))
	for i, c := range ref {
		out[i] = Cue{StartMs: c.StartMs + 7300, EndMs: c.EndMs + 7300, Text: c.Text}
	}
	o, err := AnalyzeAlignment(ref, out)
	if err != nil {
		t.Fatal(err)
	}
	if o.OffsetMs != 7300 || math.Abs(o.Rate-1) > 1e-9 {
		t.Fatalf("outcome=%+v", o)
	}
	if o.RateAccepted {
		t.Fatal("constant offset must not be treated as rate correction")
	}
}

func TestAnalyzeAlignmentRate(t *testing.T) {
	ref := makeCues(20)
	rate := 25.0 / 23.976
	out := make([]Cue, len(ref))
	for i, c := range ref {
		start := int64(float64(c.StartMs)*rate) + 1000
		end := int64(float64(c.EndMs)*rate) + 1000
		out[i] = Cue{StartMs: start, EndMs: end, Text: c.Text}
	}
	o, err := AnalyzeAlignment(ref, out)
	if err != nil {
		t.Fatal(err)
	}
	if !o.RateAccepted || math.Abs(o.Rate-rate) > 0.001 {
		t.Fatalf("rate=%f accepted=%v raw=%f", o.Rate, o.RateAccepted, o.RawRate)
	}
	if o.OffsetMs < 900 || o.OffsetMs > 1100 {
		t.Fatalf("offset=%d", o.OffsetMs)
	}
}

func TestTinyFrameRateDriftRejected(t *testing.T) {
	ref := makeCues(20)
	out := make([]Cue, len(ref))
	for i, c := range ref {
		start := int64(float64(c.StartMs)*1.001) + 500
		out[i] = Cue{StartMs: start, EndMs: start + 2000, Text: c.Text}
	}
	o, err := AnalyzeAlignment(ref, out)
	if err != nil {
		t.Fatal(err)
	}
	if o.RateAccepted || math.Abs(o.Rate-1) > 1e-9 {
		t.Fatalf("0.1%% drift must be rejected: %+v", o)
	}
	if math.Abs(o.RawRate-1.001) > 0.0005 {
		t.Fatalf("raw rate lost: %f", o.RawRate)
	}
}

func TestParseAlassLog(t *testing.T) {
	log := "Reading subtitles...\n" +
		"shifted block of 12 subtitles with length 0:05:41.322 by -0:00:07.214\n" +
		"shifted block of 3 subtitles with length 0:00:12.000 by 0:00:00.850\n" +
		"shifted block of 2 subtitles with length 0:00:01.000 by 1:02:03.004\n" +
		"shifted block of 1 subtitles with length 0:00:01.000 by 900\n"
	got := ParseAlassLog(log)
	if len(got) != 4 {
		t.Fatalf("got=%+v", got)
	}
	if got[0].Count != 12 || got[0].ShiftMs != -7214 {
		t.Fatalf("first block wrong: %+v", got[0])
	}
	if got[1].Count != 3 || got[1].ShiftMs != 850 {
		t.Fatalf("second block wrong: %+v", got[1])
	}
	if got[2].ShiftMs != 3723004 {
		t.Fatalf("hour-scaled block wrong: %+v", got[2])
	}
	if got[3].ShiftMs != 900 {
		t.Fatalf("legacy integer block wrong: %+v", got[3])
	}
	if shifts := ParseAlassLog("no block lines here\n"); len(shifts) != 0 {
		t.Fatalf("unexpected shifts: %+v", shifts)
	}
}
