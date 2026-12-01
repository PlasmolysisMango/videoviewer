package subsync

import "testing"

const sampleSRT = "1\r\n00:00:01,000 --> 00:00:02,500\r\n<i>Hello</i>\r\n\r\n2\r\n00:00:03.5 --> 00:00:04.000\r\nWorld\r\n"

func TestParseSRT(t *testing.T) {
	cues := ParseSRT(sampleSRT)
	if len(cues) != 2 {
		t.Fatalf("cues=%d, want 2", len(cues))
	}
	if cues[0].StartMs != 1000 || cues[0].EndMs != 2500 || cues[0].Text != "Hello" {
		t.Fatalf("cue0=%+v", cues[0])
	}
	if cues[1].StartMs != 3500 || cues[1].EndMs != 4000 {
		t.Fatalf("cue1=%+v", cues[1])
	}
}

func TestParseSRTEdgeRules(t *testing.T) {
	raw := "2\r00:00:05,50 --> 00:00:06,000\rLine2\r\r" +
		"1\r00:00:03,000 --> 00:00:03,000\rZero\r\r" +
		"3\r00:00:09,000 --> 00:00:10,000\rLast\r"
	cues := ParseSRT(raw)
	if len(cues) != 2 {
		t.Fatalf("cues=%d want 2: %+v", len(cues), cues)
	}
	if cues[0].StartMs != 5500 || cues[0].EndMs != 6000 || cues[0].Text != "Line2" {
		t.Fatalf("cue0=%+v", cues[0])
	}
	if cues[1].StartMs != 9000 || cues[1].EndMs != 10000 || cues[1].Text != "Last" {
		t.Fatalf("cue1=%+v", cues[1])
	}
}

func TestTimingKeyMatchesDartFixture(t *testing.T) {
	cues := []Cue{{StartMs: 1000, EndMs: 2000, Text: "a"}}
	got := TimingKey("ABC-1", "missav|", SubtitleMeta{Source: "", Name: "sub.srt"}, cues)
	want := "ABC-1|missav||/sub.srt/1/1000/2000"
	if got != want {
		t.Fatalf("key=%q want %q", got, want)
	}
}

func TestRenderSRTSortsAndSkipsInvalid(t *testing.T) {
	got := RenderSRT([]Cue{
		{StartMs: 3000, EndMs: 4000, Text: "b"},
		{StartMs: 1000, EndMs: 1000, Text: "bad"},
		{StartMs: 0, EndMs: 500, Text: "a"},
	})
	want := "1\n00:00:00,000 --> 00:00:00,500\na\n\n2\n00:00:03,000 --> 00:00:04,000\nb\n\n"
	if got != want {
		t.Fatalf("render=%q want %q", got, want)
	}
}

func TestCuesWithinClampsWindow(t *testing.T) {
	cues := []Cue{
		{StartMs: 0, EndMs: 2000, Text: "a"},
		{StartMs: 299_000, EndMs: 301_000, Text: "b"},
		{StartMs: 300_000, EndMs: 302_000, Text: "c"},
		{StartMs: 599_000, EndMs: 601_000, Text: "d"},
	}
	got := CuesWithin(cues, 300_000)
	if len(got) != 2 {
		t.Fatalf("kept %d cues: %+v", len(got), got)
	}
	if got[1].StartMs != 299_000 || got[1].EndMs != 300_000 {
		t.Fatalf("window edge cue not clamped: %+v", got[1])
	}
	if cues[1].EndMs != 301_000 {
		t.Fatalf("CuesWithin mutated its input: %+v", cues[1])
	}
	if all := CuesWithin(cues, 0); len(all) != len(cues) {
		t.Fatalf("zero window dropped cues: %+v", all)
	}
}
