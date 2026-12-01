package subsync

import (
	"strings"
	"testing"
)

func TestToolBaseEnvDropsServerSecrets(t *testing.T) {
	t.Setenv("JAVDB_TOKEN", "secret-token")
	t.Setenv("JAVDB_COOKIE", "sid=secret")
	t.Setenv("HTTP_PROXY", "http://user:pass@proxy")
	for _, kv := range toolBaseEnv() {
		for _, banned := range []string{"JAVDB_TOKEN=", "JAVDB_COOKIE=", "HTTP_PROXY="} {
			if strings.HasPrefix(kv, banned) {
				t.Fatalf("tool environment leaked %q", kv)
			}
		}
	}
}

func TestToolEnvPointsAlassAtHelpers(t *testing.T) {
	e := &CommandEngine{Tools: ToolPaths{FFmpeg: "/tools/ffmpeg", FFprobe: "/tools/ffprobe"}}
	got := strings.Join(e.toolEnv(), "\n")
	for _, want := range []string{
		"ALASS_FFMPEG_PATH=/tools/ffmpeg",
		"ALASS_FFPROBE_PATH=/tools/ffprobe",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
}

func TestFilterASRDropsHallucinations(t *testing.T) {
	cues := []Cue{
		{StartMs: 1000, EndMs: 3000, Text: "本編は始まります"},
		{StartMs: 4000, EndMs: 5000, Text: "   "},
		{StartMs: 6000, EndMs: 15000, Text: "长句超过八秒的幻觉"},
		{StartMs: 16000, EndMs: 18000, Text: "[音楽]"},
		{StartMs: 19000, EndMs: 21000, Text: "(拍手)"},
		{StartMs: 22000, EndMs: 24000, Text: "Music"},
		{StartMs: 25000, EndMs: 27000, Text: "ああ ああ ああ ああ"},
		{StartMs: 28000, EndMs: 30000, Text: "次の台詞です"},
	}
	got := filterASR(cues)
	if len(got) != 2 {
		t.Fatalf("kept %d cues: %+v", len(got), got)
	}
	if got[0].Text != "本編は始まります" || got[1].Text != "次の台詞です" {
		t.Fatalf("unexpected survivors: %+v", got)
	}
}
