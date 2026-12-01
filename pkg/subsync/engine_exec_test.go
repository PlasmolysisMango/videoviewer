//go:build !windows

package subsync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// writeExec writes an executable shell script.
func writeExec(t *testing.T, path, body string) {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("fake executables require a Unix shell")
	}
	script := "#!/bin/sh\nset -e\n" + body
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// readArgGroups parses invocations recorded with printf '%s\0' "$@"; each
// invocation is terminated by a newline.
func readArgGroups(t *testing.T, path string) [][]string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var groups [][]string
	for _, chunk := range strings.Split(string(raw), "\n") {
		if chunk == "" {
			continue
		}
		parts := strings.Split(strings.TrimSuffix(chunk, "\x00"), "\x00")
		groups = append(groups, parts)
	}
	return groups
}

// readOneArgGroup parses exactly one invocation. It must not split on newlines
// because header arguments legitimately contain "\r\n".
func readOneArgGroup(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
	if len(parts) == 1 && parts[0] == "" {
		t.Fatalf("no args recorded in %s", path)
	}
	return parts
}

func indexOf(args []string, want string) int {
	for i, a := range args {
		if a == want {
			return i
		}
	}
	return -1
}

func assertPair(t *testing.T, args []string, flag, value string) {
	t.Helper()
	i := indexOf(args, flag)
	if i < 0 || i+1 >= len(args) || args[i+1] != value {
		t.Fatalf("expected %s %q in %q", flag, value, args)
	}
}

func TestExtractAudioArgv(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "ffmpeg.args")
	ffmpeg := filepath.Join(dir, "ffmpeg")
	writeExec(t, ffmpeg, `if [ "$2" = "-h" ]; then
  echo '  -extension_picky   <boolean>    .D......... Be picky with all extensions matching (default true)'
  exit 0
fi
last=""; for a in "$@"; do last="$a"; done
printf '%s\0' "$@" > '`+argsFile+`'
printf 'fake' > "$last"
`)

	eng := NewCommandEngine(ToolPaths{FFmpeg: ffmpeg})
	out := filepath.Join(dir, "audio", "out.flac")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	media := Media{
		URL:     "http://127.0.0.1:1234/api/hls/master.m3u8?u=x&ref=y",
		Referer: "http://ref.invalid/",
		HLS:     true,
		Headers: map[string]string{
			"X-VV-Sync": "tok-123",
			"Referer":   "ignored-by-engine",
		},
	}
	if err := eng.ExtractAudio(ctx, media, 10, out); err != nil {
		t.Fatalf("ExtractAudio: %v", err)
	}
	if info, err := os.Stat(out); err != nil || info.Size() == 0 {
		t.Fatalf("output missing: %v", err)
	}

	args := readOneArgGroup(t, argsFile)

	for _, pair := range [][2]string{
		{"-nostdin", ""}, {"-hide_banner", ""}, {"-loglevel", "error"},
		{"-protocol_whitelist", "file,http,tcp,crypto"},
		{"-extension_picky", "0"},
		{"-allowed_extensions", "ALL"},
		{"-t", "10"},
		{"-ac", "1"}, {"-ar", "16000"}, {"-c:a", "flac"},
	} {
		if pair[1] == "" {
			if indexOf(args, pair[0]) < 0 {
				t.Fatalf("missing %s in %q", pair[0], args)
			}
			continue
		}
		assertPair(t, args, pair[0], pair[1])
	}
	i := indexOf(args, "-i")
	if i < 0 || args[i+1] != media.URL {
		t.Fatalf("input URL missing: %q", args)
	}
	if ti := indexOf(args, "-t"); ti < 0 || ti > i {
		t.Fatalf("-t must sit on the input side: %q", args)
	}
	if vi := indexOf(args, "-vn"); vi < 0 || vi < i {
		t.Fatalf("-vn must sit on the output side: %q", args)
	}
	wantHeaders := "X-VV-Sync: tok-123\r\nReferer: http://ref.invalid/\r\n"
	assertPair(t, args, "-headers", wantHeaders)
	if got := args[len(args)-2]; got != "-y" {
		t.Fatalf("expected -y before output, got %q", got)
	}
	if args[len(args)-1] != out {
		t.Fatalf("output path missing: %q", args)
	}
}

func TestExtractAudioOldFFmpegSkipsPicky(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "ffmpeg.args")
	ffmpeg := filepath.Join(dir, "ffmpeg")
	// Builds before 7.1 do not know extension_picky and reject it as fatal.
	writeExec(t, ffmpeg, `if [ "$2" = "-h" ]; then exit 0; fi
last=""; for a in "$@"; do last="$a"; done
printf '%s\0' "$@" > '`+argsFile+`'
printf 'fake' > "$last"
`)
	eng := NewCommandEngine(ToolPaths{FFmpeg: ffmpeg})
	out := filepath.Join(dir, "out.flac")
	if err := eng.ExtractAudio(context.Background(), Media{
		URL: "http://127.0.0.1:1234/api/hls/playlist?u=x", HLS: true,
	}, 10, out); err != nil {
		t.Fatalf("ExtractAudio: %v", err)
	}
	args := readOneArgGroup(t, argsFile)
	assertPair(t, args, "-allowed_extensions", "ALL")
	if indexOf(args, "-extension_picky") >= 0 {
		t.Fatalf("old ffmpeg must not get -extension_picky: %q", args)
	}
}

func TestExtractAudioProbeRetriesAfterFailure(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "ffmpeg.args")
	marker := filepath.Join(dir, "probed-once")
	ffmpeg := filepath.Join(dir, "ffmpeg")
	// The first capability probe fails (as if canceled by a preempting job);
	// the failure must not be cached, so the next job probes again.
	writeExec(t, ffmpeg, `if [ "$2" = "-h" ]; then
  if [ -f '`+marker+`' ]; then
    echo '  -extension_picky   <boolean>    .D.........'
    exit 0
  fi
  : > '`+marker+`'
  exit 1
fi
last=""; for a in "$@"; do last="$a"; done
printf '%s\0' "$@" > '`+argsFile+`'
printf 'fake' > "$last"
`)
	eng := NewCommandEngine(ToolPaths{FFmpeg: ffmpeg})
	media := Media{URL: "http://127.0.0.1:1234/api/hls/playlist?u=x", HLS: true}
	out := filepath.Join(dir, "out.flac")

	if err := eng.ExtractAudio(context.Background(), media, 10, out); err != nil {
		t.Fatalf("first ExtractAudio: %v", err)
	}
	if args := readOneArgGroup(t, argsFile); indexOf(args, "-extension_picky") >= 0 {
		t.Fatalf("failed probe must not enable picky: %q", args)
	}

	if err := eng.ExtractAudio(context.Background(), media, 10, out); err != nil {
		t.Fatalf("second ExtractAudio: %v", err)
	}
	if args := readOneArgGroup(t, argsFile); indexOf(args, "-extension_picky") < 0 {
		t.Fatalf("retry must enable picky: %q", args)
	}
}

func TestExtractAudioDefaultsAndMP4(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "ffmpeg.args")
	ffmpeg := filepath.Join(dir, "ffmpeg")
	writeExec(t, ffmpeg, `last=""; for a in "$@"; do last="$a"; done
printf '%s\0' "$@" > '`+argsFile+`'
printf 'fake' > "$last"
`)
	eng := NewCommandEngine(ToolPaths{FFmpeg: ffmpeg})
	out := filepath.Join(dir, "out.flac")
	ctx := context.Background()

	if err := eng.ExtractAudio(ctx, Media{URL: "http://127.0.0.1:9/movie.mp4"}, 0, out); err != nil {
		t.Fatalf("ExtractAudio: %v", err)
	}
	args := readArgGroups(t, argsFile)[0]
	assertPair(t, args, "-t", "300")
	if indexOf(args, "-allowed_extensions") >= 0 || indexOf(args, "-extension_picky") >= 0 {
		t.Fatalf("non-HLS input must not get HLS extension options: %q", args)
	}
	if indexOf(args, "-headers") >= 0 {
		t.Fatalf("no headers expected without media headers: %q", args)
	}
}

func TestExtractAudioEmptyOutput(t *testing.T) {
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "ffmpeg.args")
	ffmpeg := filepath.Join(dir, "ffmpeg")
	writeExec(t, ffmpeg, `printf '%s\0' "$@" > '`+argsFile+`'
exit 0
`)
	eng := NewCommandEngine(ToolPaths{FFmpeg: ffmpeg})
	err := eng.ExtractAudio(context.Background(), Media{URL: "http://127.0.0.1:9/x"}, 5,
		filepath.Join(dir, "missing.flac"))
	if err == nil || !strings.Contains(err.Error(), "empty output") {
		t.Fatalf("expected empty output error, got %v", err)
	}
}

const execRefSRT = `1
00:00:01,000 --> 00:00:01,500
a

2
00:00:04,000 --> 00:00:04,500
b

3
00:00:07,000 --> 00:00:07,500
c

4
00:00:10,000 --> 00:00:10,500
d

5
00:00:13,000 --> 00:00:13,500
e

6
00:00:16,000 --> 00:00:16,500
f

7
00:00:19,000 --> 00:00:19,500
g

8
00:00:22,000 --> 00:00:22,500
h

9
00:00:25,000 --> 00:00:25,500
i

10
00:00:28,000 --> 00:00:28,500
j

11
00:00:31,000 --> 00:00:31,500
k

12
00:00:34,000 --> 00:00:34,500
l
`

func shiftSRT(srt string, delta int) string {
	lines := strings.Split(srt, "\n")
	for i, line := range lines {
		if !strings.Contains(line, " --> ") {
			continue
		}
		parts := strings.SplitN(line, " --> ", 2)
		start, end := parts[0], parts[1]
		lines[i] = shiftTS(start, delta) + " --> " + shiftTS(end, delta)
	}
	return strings.Join(lines, "\n")
}

func shiftTS(ts string, delta int) string {
	var h, m, s, ms int
	if _, err := fmt.Sscanf(ts, "%d:%d:%d,%d", &h, &m, &s, &ms); err != nil {
		return ts
	}
	total := ((h*60+m)*60+s)*1000 + ms + delta
	if total < 0 {
		total = 0
	}
	return fmt.Sprintf("%02d:%02d:%02d,%03d", total/3600000, total/60000%60, total/1000%60, total%1000)
}

func TestAlignTwoPassArgvAndEnv(t *testing.T) {
	dir := t.TempDir()
	ref := filepath.Join(dir, "ref.srt")
	if err := os.WriteFile(ref, []byte(execRefSRT), 0o600); err != nil {
		t.Fatal(err)
	}
	shifted := filepath.Join(dir, "shifted.srt")
	if err := os.WriteFile(shifted, []byte(shiftSRT(execRefSRT, 7300)), 0o600); err != nil {
		t.Fatal(err)
	}

	argsFile := filepath.Join(dir, "alass.args")
	envFile := filepath.Join(dir, "alass.env")
	alass := filepath.Join(dir, "alass")
	writeExec(t, alass, fmt.Sprintf(`printf '%%s\0' "$@" >> '%s'
printf '\n' >> '%s'
env > '%s'
if [ "$4" = "-l" ] && [ "$5" = "-g" ]; then cp '%s' "$3"; else cp '%s' "$3"; fi
echo "shifted block of 12 subtitles with length 0:00:33.000 by 0:00:07.300"
`, argsFile, argsFile, envFile, shifted, shifted))

	ffmpeg := filepath.Join(dir, "ffmpeg")
	ffprobe := filepath.Join(dir, "ffprobe")
	writeExec(t, ffmpeg, "exit 0\n")
	writeExec(t, ffprobe, "exit 0\n")

	t.Setenv("JAVDB_TOKEN", "super-secret")
	eng := NewCommandEngine(ToolPaths{Alass: alass, FFmpeg: ffmpeg, FFprobe: ffprobe})
	audio := filepath.Join(dir, "audio.flac")
	if err := os.WriteFile(audio, []byte("fake"), 0o600); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(dir, "work")
	out, err := eng.Align(context.Background(), ref, audio, work)
	if err != nil {
		t.Fatalf("Align: %v", err)
	}
	if out.OffsetMs != 7300 || out.Rate != 1 {
		t.Fatalf("unexpected fit: %+v", out)
	}
	if len(out.Warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", out.Warnings)
	}

	groups := readArgGroups(t, argsFile)
	if len(groups) != 2 {
		t.Fatalf("expected 2 alass passes, got %d", len(groups))
	}
	offsetPass := groups[0]
	if len(offsetPass) != 5 || offsetPass[0] != audio || offsetPass[1] != ref ||
		offsetPass[2] != filepath.Join(work, "alass-offset.srt") ||
		offsetPass[3] != "-l" || offsetPass[4] != "-g" {
		t.Fatalf("offset pass argv wrong: %q", offsetPass)
	}
	ratePass := groups[1]
	if len(ratePass) != 4 || ratePass[0] != audio || ratePass[1] != ref ||
		ratePass[2] != filepath.Join(work, "alass-rate.srt") || ratePass[3] != "-l" {
		t.Fatalf("rate pass argv wrong: %q", ratePass)
	}

	env, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatal(err)
	}
	envText := string(env)
	if !strings.Contains(envText, "ALASS_FFMPEG_PATH="+ffmpeg) {
		t.Fatalf("alass env missing ALASS_FFMPEG_PATH:\n%s", envText)
	}
	if !strings.Contains(envText, "ALASS_FFPROBE_PATH="+ffprobe) {
		t.Fatalf("alass env missing ALASS_FFPROBE_PATH:\n%s", envText)
	}
	if strings.Contains(envText, "JAVDB_TOKEN=") {
		t.Fatalf("server secret leaked into alass env:\n%s", envText)
	}
}

func TestAlignWarnsWithoutBlockLog(t *testing.T) {
	dir := t.TempDir()
	ref := filepath.Join(dir, "ref.srt")
	if err := os.WriteFile(ref, []byte(execRefSRT), 0o600); err != nil {
		t.Fatal(err)
	}
	shifted := filepath.Join(dir, "shifted.srt")
	if err := os.WriteFile(shifted, []byte(shiftSRT(execRefSRT, 7300)), 0o600); err != nil {
		t.Fatal(err)
	}
	alass := filepath.Join(dir, "alass")
	writeExec(t, alass, fmt.Sprintf(`cp '%s' "$3"
`, shifted))
	audio := filepath.Join(dir, "audio.flac")
	if err := os.WriteFile(audio, []byte("fake"), 0o600); err != nil {
		t.Fatal(err)
	}
	eng := NewCommandEngine(ToolPaths{Alass: alass})
	out, err := eng.Align(context.Background(), ref, audio, filepath.Join(dir, "work"))
	if err != nil {
		t.Fatalf("Align: %v", err)
	}
	found := false
	for _, w := range out.Warnings {
		if strings.Contains(w, "alass 未报告分块偏移") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected missing-block warning, got %v", out.Warnings)
	}
}

func TestDiscoverToolsPrecedence(t *testing.T) {
	dir := t.TempDir()
	mk := func(name string) string {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	explicitPath := mk("explicit/alass")
	envPath := mk("env/alass")
	toolsDir := filepath.Join(dir, "tools")
	if err := os.MkdirAll(toolsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dirPath := filepath.Join(toolsDir, "alass")
	if err := os.WriteFile(dirPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	pathDir := filepath.Join(dir, "pathbin")
	if err := os.MkdirAll(pathDir, 0o700); err != nil {
		t.Fatal(err)
	}
	pathAlass := filepath.Join(pathDir, "alass")
	if err := os.WriteFile(pathAlass, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", pathDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ALASS_BIN", "")

	got := DiscoverTools(toolsDir, ToolPaths{Alass: explicitPath})
	if got.Alass != explicitPath {
		t.Fatalf("explicit should win, got %q", got.Alass)
	}
	t.Setenv("ALASS_BIN", envPath)
	got = DiscoverTools(toolsDir, ToolPaths{})
	if got.Alass != envPath {
		t.Fatalf("env should win over toolsDir, got %q", got.Alass)
	}
	t.Setenv("ALASS_BIN", "")
	got = DiscoverTools(toolsDir, ToolPaths{})
	if got.Alass != dirPath {
		t.Fatalf("toolsDir should win over PATH, got %q", got.Alass)
	}
	got = DiscoverTools("", ToolPaths{})
	if got.Alass != pathAlass {
		t.Fatalf("PATH fallback should find %q, got %q", pathAlass, got.Alass)
	}

	nestedRoot := filepath.Join(dir, "nested")
	nestedAlass := filepath.Join(nestedRoot, "tools", "alass")
	if err := os.MkdirAll(filepath.Dir(nestedAlass), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(nestedAlass, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	got = DiscoverTools(nestedRoot, ToolPaths{})
	if got.Alass != nestedAlass {
		t.Fatalf("tools/ subdirectory should be searched, got %q", got.Alass)
	}
}

func TestRunKillsProcessTreeOnTimeout(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	script := filepath.Join(dir, "spawner")
	writeExec(t, script, fmt.Sprintf(`sleep 30 &
echo $! > '%s'
wait
`, pidFile))

	eng := NewCommandEngine(ToolPaths{})
	start := time.Now()
	_, err := eng.run(context.Background(), script, nil, nil, 200*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("timeout took too long to reap: %s", elapsed)
	}

	var raw []byte
	var rerr error
	for i := 0; i < 20; i++ {
		raw, rerr = os.ReadFile(pidFile)
		if rerr == nil && len(raw) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if rerr != nil {
		t.Fatalf("child pid file: %v", rerr)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		t.Fatalf("bad child pid %q", raw)
	}

	dead := false
	for i := 0; i < 50; i++ {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			dead = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !dead {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("grandchild %d survived the process-group kill", pid)
	}
}
