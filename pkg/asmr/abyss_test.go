package asmr

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"strings"
	"testing"
)

// 来自真实站点（slug CHEwX0Psb, res_id 4）的已解密媒体密文。
func mediaCipherFixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile("testdata/media_cipher.bin")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return data
}

// datas JSON 的 media 字段按 Latin-1 单字节转义，模拟站点 base64(JSON-latin1) 载荷。
func escapedLatin1(raw []byte) string {
	var b strings.Builder
	for _, c := range raw {
		switch {
		case c == '"' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c < 0x20 || c >= 0x7f:
			fmt.Fprintf(&b, `\u%04x`, c)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func playerPageFixture(t *testing.T) []byte {
	t.Helper()
	datas := fmt.Sprintf(`{"slug":"CHEwX0Psb","md5_id":32702706,"user_id":481602,"media":"%s"}`,
		escapedLatin1(mediaCipherFixture(t)))
	return []byte(`<html><head></head><body><script>const datas = "` +
		base64.StdEncoding.EncodeToString([]byte(datas)) + `";</script></body></html>`)
}

func TestStreamTokenMatchesSite(t *testing.T) {
	path := "/mp4/32702706/4/304869891?v=CHEwX0Psb"
	got := streamToken(304869891, path)
	want := "cVFRc2ZQUnY3VTZOYWhid2VZN0hsQ1d6cmphcGhxU0tqYjRhYzJnRVVJTHU5S0ZSZXc"
	if got != want {
		t.Fatalf("token = %q, want %q", got, want)
	}
}

func TestParsePlayerPageResolvesTopStream(t *testing.T) {
	streams, err := parsePlayerPage(playerPageFixture(t), "https://player.abyssplayer.com/CHEwX0Psb")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(streams) != 1 {
		t.Fatalf("streams = %d, want 1", len(streams))
	}
	stream := streams[0]
	wantURL := "https://yurawzq6o26.sssrr.org/sora/304869891/" +
		"cVFRc2ZQUnY3VTZOYWhid2VZN0hsQ1d6cmphcGhxU0tqYjRhYzJnRVVJTHU5S0ZSZXc"
	if stream.URL != wantURL {
		t.Fatalf("url = %q, want %q", stream.URL, wantURL)
	}
	if stream.Referer != "https://player.abyssplayer.com/CHEwX0Psb" {
		t.Fatalf("referer = %q", stream.Referer)
	}
	if stream.Label != "720p" || stream.Height != 720 {
		t.Fatalf("label = %q height = %d", stream.Label, stream.Height)
	}
	if stream.Size != 304869891 || stream.Format != "mp4" {
		t.Fatalf("size = %d format = %q", stream.Size, stream.Format)
	}
}

func TestPlayerURLFromContent(t *testing.T) {
	cases := []struct {
		content string
		want    string
	}{
		{`<p><iframe src="https://player.abyssplayer.com/CHEwX0Psb" /></p>`, "https://player.abyssplayer.com/CHEwX0Psb"},
		{`<iframe src="//player.abyssplayer.com/KZuGAm4ZY">`, "https://player.abyssplayer.com/KZuGAm4ZY"},
		{`<p>音频过于敏感</p>`, ""},
	}
	for _, tc := range cases {
		if got := PlayerURLFromContent(tc.content); got != tc.want {
			t.Fatalf("PlayerURLFromContent(%q) = %q, want %q", tc.content, got, tc.want)
		}
	}
}

func TestFetchMediaRejectsForeignHost(t *testing.T) {
	client, err := New(Options{BaseURL: "https://www.asmr1.cc"})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	_, err = client.FetchMedia(context.Background(), "http://127.0.0.1:1/video.mp4", "", "")
	if err == nil || !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("FetchMedia err = %v, want host rejection", err)
	}
}
