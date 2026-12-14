package goserver

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"videoviewer/pkg/subsync"
)

// TestRelayFeedsFFmpegHLS drives a real ffmpeg through the production relay
// mux against a TLS upstream that mirrors the JavGG CDN (cdn.97bf1.com). The
// media playlist uses extensionless segment names, so this guards the
// /api/hls/segment/<name> rewrite that keeps ffmpeg's HLS demuxer (7.1+
// extension_picky) working. Skipped when the discovered ffmpeg cannot
// synthesize an AAC/MPEG-TS fixture.
func TestRelayFeedsFFmpegHLS(t *testing.T) {
	tools := subsync.DiscoverTools("", subsync.ToolPaths{})
	if tools.FFmpeg == "" {
		t.Skip("ffmpeg not available; skipping relay e2e")
	}
	// SUBSYNC_FIXTURE_FFMPEG lets a full build synthesize the TS while the
	// minimal build under test only extracts (it has no AAC encoder/lavfi).
	gen := os.Getenv("SUBSYNC_FIXTURE_FFMPEG")
	if gen == "" {
		gen = tools.FFmpeg
	}
	segBytes := synthTSSegment(t, gen)
	for _, tc := range []struct {
		name, seg1, seg2 string
	}{
		{"extensionless", "seg1", "seg2"},
		{"ts-suffix", "seg1.ts", "seg2.ts"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runRelayE2E(t, tools, segBytes, tc.seg1, tc.seg2)
		})
	}
}

func runRelayE2E(t *testing.T, tools subsync.ToolPaths, segBytes []byte, seg1, seg2 string) {
	t.Helper()
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v/master.m3u8":
			_, _ = io.WriteString(w, "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=800000\nmedia.m3u8\n")
		case "/v/media.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			_, _ = io.WriteString(w, "#EXTM3U\n#EXT-X-TARGETDURATION:4\n#EXT-X-VERSION:3\n"+
				"#EXTINF:4.0,\n"+seg1+"\n#EXTINF:4.0,\n"+seg2+"\n#EXT-X-ENDLIST\n")
		case "/v/" + seg1, "/v/" + seg2:
			w.Header().Set("Content-Type", "video/mp2t")
			_, _ = w.Write(segBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	upstream.StartTLS()
	t.Cleanup(upstream.Close)

	// Map the allowlisted CDN name to the local TLS fixture.
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // test fixture only
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, upstream.Listener.Addr().String())
		},
	}
	s := &Server{
		mediaClient: &http.Client{Transport: transport},
		syncToken:   "e2e-relay-token",
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/hls/playlist", s.handleHlsPlaylist)
	mux.HandleFunc("GET /api/hls/segment/{name}", s.handleHlsSegment)
	mux.HandleFunc("GET /api/hls/segment", s.handleHlsSegment)
	relay := httptest.NewServer(mux)
	t.Cleanup(relay.Close)
	s.cfg.Addr = strings.TrimPrefix(relay.URL, "http://")

	master := s.localRelayURL("https://cdn.97bf1.com/v/master.m3u8", "", true)
	body := relayGet(t, master, s.syncToken)
	if !strings.Contains(body, "/api/hls/playlist?u=") ||
		!strings.Contains(body, "cdn.97bf1.com%2Fv%2Fmedia.m3u8") {
		t.Fatalf("master playlist not rewritten:\n%s", body)
	}

	var innerURL string
	for _, line := range strings.Split(body, "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			innerURL = line
			break
		}
	}
	if innerURL == "" {
		t.Fatalf("no media playlist URI in:\n%s", body)
	}
	media := relayGet(t, innerURL, s.syncToken)
	for _, seg := range []string{seg1, seg2} {
		want := "/api/hls/segment/" + seg + "?"
		if !strings.Contains(media, want) {
			t.Fatalf("media playlist missing %q:\n%s", want, media)
		}
	}

	eng := subsync.NewCommandEngine(subsync.ToolPaths{FFmpeg: tools.FFmpeg, FFprobe: tools.FFprobe})
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	out := filepath.Join(t.TempDir(), "audio.flac")
	err := eng.ExtractAudio(ctx, subsync.Media{
		URL:     master,
		HLS:     true,
		Headers: map[string]string{internalSyncHeader: s.syncToken},
	}, 30, out)
	if err != nil {
		t.Fatalf("ExtractAudio through relay: %v", err)
	}
	if info, err := os.Stat(out); err != nil || info.Size() == 0 {
		t.Fatalf("empty extraction output: %v", err)
	}
	if tools.FFprobe != "" {
		if dur := probeSeconds(t, tools.FFprobe, out); dur < 6.5 || dur > 9.5 {
			t.Fatalf("extracted %.2fs, want ~8s (two 4s segments)", dur)
		}
	}
}

func relayGet(t *testing.T, raw, token string) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, raw, nil)
	if err != nil {
		t.Fatalf("relay request: %v", err)
	}
	req.Header.Set(internalSyncHeader, token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("relay fetch: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		t.Fatalf("relay read: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("relay status %d: %s", resp.StatusCode, body)
	}
	return string(body)
}

func synthTSSegment(t *testing.T, ffmpeg string) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "seg.ts")
	cmd := exec.Command(ffmpeg, "-v", "error", "-f", "lavfi",
		"-i", "sine=frequency=440:duration=4", "-c:a", "aac", "-f", "mpegts", "-y", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("ffmpeg cannot synthesize an HLS fixture: %v: %s", err, out)
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		t.Fatalf("fixture segment: %v", err)
	}
	return raw
}

func probeSeconds(t *testing.T, ffprobe, path string) float64 {
	t.Helper()
	out, err := exec.Command(ffprobe, "-v", "error", "-show_entries", "format=duration",
		"-of", "default=nw=1:nk=1", path).Output()
	if err != nil {
		t.Fatalf("ffprobe: %v", err)
	}
	dur, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil {
		t.Fatalf("ffprobe duration %q: %v", out, err)
	}
	return dur
}
