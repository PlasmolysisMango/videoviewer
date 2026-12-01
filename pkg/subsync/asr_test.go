package subsync

import "testing"

func TestAsrCorroborates(t *testing.T) {
	cases := []struct {
		name  string
		audio SyncResult
		asr   AlignOutcome
		want  bool
	}{
		{"same offset", SyncResult{OffsetMs: -7300}, AlignOutcome{OffsetMs: -7300}, true},
		{"within one second", SyncResult{OffsetMs: -7300}, AlignOutcome{OffsetMs: -8300}, true},
		{"just over one second", SyncResult{OffsetMs: -7300}, AlignOutcome{OffsetMs: -8301}, false},
		{"large disagreement", SyncResult{OffsetMs: 2000}, AlignOutcome{OffsetMs: -3500}, false},
		{
			"rate agrees",
			SyncResult{OffsetMs: 0, Rate: 0.96, RateAccepted: true},
			AlignOutcome{OffsetMs: 100, Rate: 0.961},
			true,
		},
		{
			"rate disagrees",
			SyncResult{OffsetMs: 0, Rate: 0.96, RateAccepted: true},
			AlignOutcome{OffsetMs: 100, Rate: 1.0},
			false,
		},
		{
			"rate ignored when not accepted",
			SyncResult{OffsetMs: 500, Rate: 1},
			AlignOutcome{OffsetMs: 900, Rate: 0.96},
			true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := asrCorroborates(c.audio, c.asr); got != c.want {
				t.Fatalf("asrCorroborates(%+v, %+v) = %v, want %v", c.audio, c.asr, got, c.want)
			}
		})
	}
}

func TestAgreement(t *testing.T) {
	asr := []Cue{{StartMs: 1000, EndMs: 2000}, {StartMs: 5000, EndMs: 6000}}
	cases := []struct {
		name string
		subs []Cue
		want float64
	}{
		{"empty", nil, 0},
		{"all midpoints covered", []Cue{
			{StartMs: 1200, EndMs: 1800},
			{StartMs: 5200, EndMs: 5800},
		}, 1},
		{"none covered", []Cue{
			{StartMs: 3000, EndMs: 4000},
			{StartMs: 7000, EndMs: 8000},
		}, 0},
		{"half covered", []Cue{
			{StartMs: 1200, EndMs: 1800},
			{StartMs: 9000, EndMs: 9500},
		}, 0.5},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Agreement(c.subs, asr); got != c.want {
				t.Fatalf("Agreement = %v, want %v", got, c.want)
			}
		})
	}
}
