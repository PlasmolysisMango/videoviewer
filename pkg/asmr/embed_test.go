package asmr

import "testing"

func TestEmbedURLFromContent(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{
			name:    "iframe abyssplayer",
			content: `<iframe loading="lazy" src="https://player.abyssplayer.com/CHEwX0Psb"></iframe>`,
			want:    "https://player.abyssplayer.com/CHEwX0Psb",
		},
		{
			name:    "iframe short link",
			content: `<iframe width="640" src="https://short.icu/A-Y9Lk-Ko" frameborder="0"></iframe>`,
			want:    "https://short.icu/A-Y9Lk-Ko",
		},
		{
			name:    "protocol relative",
			content: `<iframe src="//short.icu/ATivMKuGH"></iframe>`,
			want:    "https://short.icu/ATivMKuGH",
		},
		{
			name:    "fallback abyssplayer",
			content: `<p>http://player.abyssplayer.com/AbC123</p>`,
			want:    "http://player.abyssplayer.com/AbC123",
		},
		{
			name:    "abyssplayer wins over unrelated iframe",
			content: `<iframe src="https://ads.example.com/x"></iframe><p>http://player.abyssplayer.com/AbC123</p>`,
			want:    "http://player.abyssplayer.com/AbC123",
		},
		{
			name:    "audio post",
			content: `<p>无播放器</p>`,
			want:    "",
		},
	}
	for _, tc := range cases {
		if got := EmbedURLFromContent(tc.content); got != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestExtractPlayerURLFromPage(t *testing.T) {
	body := `<script>window.location.replace("https:\/\/player.abyssplayer.com\/XyZ9Q");</script>`
	if got := extractPlayerURL("https://short.icu/abc", body); got != "https://player.abyssplayer.com/XyZ9Q" {
		t.Fatalf("got %q", got)
	}

	if got := extractPlayerURL("https://player.abyssplayer.com/direct1", ""); got != "https://player.abyssplayer.com/direct1" {
		t.Fatalf("final url: got %q", got)
	}

	if got := extractPlayerURL("https://short.icu/abc", "<p>blocked</p>"); got != "" {
		t.Fatalf("expected empty, got %q", got)
	}
}

func TestExtractDirectStream(t *testing.T) {
	stream := extractDirectStream("https://cdn.example.com/v/abc.mp4", "", "https://www.asmr1.cc/post/")
	if stream == nil || stream.Format != "mp4" || stream.URL != "https://cdn.example.com/v/abc.mp4" {
		t.Fatalf("mp4: %+v", stream)
	}
	stream = extractDirectStream("https://short.icu/x", `<video src="https://cdn.example.com/hls/index.m3u8"></video>`, "")
	if stream == nil || stream.Format != "hls" {
		t.Fatalf("m3u8: %+v", stream)
	}
	if stream := extractDirectStream("https://short.icu/x", "<p>nope</p>", ""); stream != nil {
		t.Fatalf("expected nil, got %+v", stream)
	}
}

func TestPublicHost(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "10.0.0.8", "192.168.1.2", "localhost", ""} {
		if publicHost(host) {
			t.Fatalf("expected %q rejected", host)
		}
	}
	for _, host := range []string{"short.icu", "player.abyssplayer.com", "8.8.8.8"} {
		if !publicHost(host) {
			t.Fatalf("expected %q allowed", host)
		}
	}
}
