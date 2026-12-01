package subsync

import (
	"math"
	"testing"
)

func TestNormalizeRateFamilies(t *testing.T) {
	for _, raw := range []float64{25.0 / 23.976, 25.0 / 24.0, 23.976 / 25.0, 24.0 / 25.0} {
		rate, ok := NormalizeRate(raw)
		if !ok || math.Abs(rate-raw) > 1e-6 {
			t.Fatalf("raw=%f rate=%f accepted=%v, want accepted", raw, rate, ok)
		}
	}
	for _, raw := range []float64{1.0, 1.001, 1.013, 0.995, 1.1} {
		rate, ok := NormalizeRate(raw)
		if ok || rate != 1 {
			t.Fatalf("raw=%f rate=%f accepted=%v, want offset-only", raw, rate, ok)
		}
	}
	// Near-miss fits must snap to the nearest family, not the first one.
	for raw, want := range map[float64]float64{
		1.0419: 25.0 / 24.0,
		1.0425: 25.0 / 23.976,
		0.9595: 23.976 / 25.0,
		0.9605: 24.0 / 25.0,
	} {
		if rate, ok := NormalizeRate(raw); !ok || math.Abs(rate-want) > 1e-9 {
			t.Fatalf("raw=%f rate=%f accepted=%v, want %f", raw, rate, ok, want)
		}
	}
}

func TestConfidenceHigh(t *testing.T) {
	c, _ := Evaluate(FitStats{
		CueCount: 20, SpanMs: 200_000, OffsetMs: 7_300, Rate: 1,
		RawRate: 1, RMSMs: 80, FirstHalfRMSMs: 70, SecondHalfRMSMs: 90,
	})
	if c != ConfidenceHigh {
		t.Fatalf("confidence=%s", c)
	}
}

func TestConfidenceRateNeedsEvidence(t *testing.T) {
	c, _ := Evaluate(FitStats{
		CueCount: 20, SpanMs: 100_000, OffsetMs: 1_000, Rate: 1.042709,
		RawRate: 1.042709, RMSMs: 180, FirstHalfRMSMs: 180, SecondHalfRMSMs: 180,
	})
	if c != ConfidenceMedium {
		t.Fatalf("confidence=%s", c)
	}
}

func TestConfidenceUnprovenRateCannotSkipGates(t *testing.T) {
	c, warnings := Evaluate(FitStats{
		CueCount: 3, SpanMs: 40_000, OffsetMs: 5_000, Rate: 1.042709,
		RawRate: 1.042709, RMSMs: 50, FirstHalfRMSMs: 50, SecondHalfRMSMs: 50,
	})
	if c != ConfidenceLow || len(warnings) == 0 {
		t.Fatalf("confidence=%s warnings=%v", c, warnings)
	}
}

func TestConfidenceRateWithEvidenceIsHigh(t *testing.T) {
	c, _ := Evaluate(FitStats{
		CueCount: 20, SpanMs: 200_000, OffsetMs: 1_000, Rate: 1.042709,
		RawRate: 1.042709, RMSMs: 100, FirstHalfRMSMs: 100, SecondHalfRMSMs: 100,
	})
	if c != ConfidenceHigh {
		t.Fatalf("confidence=%s", c)
	}
}

func TestConfidenceMediumAndLow(t *testing.T) {
	c, _ := Evaluate(FitStats{CueCount: 8, SpanMs: 70_000, OffsetMs: 20_000, Rate: 1, RawRate: 1, RMSMs: 300})
	if c != ConfidenceMedium {
		t.Fatalf("medium: %s", c)
	}
	c, _ = Evaluate(FitStats{CueCount: 4, SpanMs: 40_000, OffsetMs: 20_000, Rate: 1, RawRate: 1, RMSMs: 100})
	if c != ConfidenceLow {
		t.Fatalf("low: %s", c)
	}
}

func TestConfidenceDropsHugeOffset(t *testing.T) {
	c, warnings := Evaluate(FitStats{CueCount: 20, SpanMs: 200_000, OffsetMs: 400_000, Rate: 1, RawRate: 1})
	if c != ConfidenceLow || len(warnings) == 0 {
		t.Fatalf("confidence=%s warnings=%v", c, warnings)
	}
}
