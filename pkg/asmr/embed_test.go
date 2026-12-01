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
	stream = extractDirectStream("https://cdn.example.com/v/page/", `<video src="/v/clip.mp4"></video>`, "")
	if stream == nil || stream.URL != "https://cdn.example.com/v/clip.mp4" || stream.Format != "mp4" {
		t.Fatalf("relative mp4: %+v", stream)
	}
	if stream := extractDirectStream("https://short.icu/x", "<p>nope</p>", ""); stream != nil {
		t.Fatalf("expected nil, got %+v", stream)
	}
}

func TestShortLinkCandidate(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"short link slug", "https://short.icu/A-Y9Lk-Ko", "https://player.abyssplayer.com/A-Y9Lk-Ko"},
		{"nested path slug", "https://short.icu/v/A-Y9Lk-Ko", "https://player.abyssplayer.com/A-Y9Lk-Ko"},
		{"unknown host", "https://ads.example.com/A-Y9Lk-Ko", ""},
		{"too short slug", "https://short.icu/a", ""},
		{"no slug", "https://short.icu/", ""},
	}
	for _, tc := range cases {
		if got := shortLinkCandidate(tc.raw); got != tc.want {
			t.Fatalf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := slugCandidate("https://short.icu/A-Y9Lk-Ko"); got != "https://player.abyssplayer.com/A-Y9Lk-Ko" {
		t.Fatalf("slugCandidate: got %q", got)
	}
}

func TestRedirectTargets(t *testing.T) {
	page := unescapePage(`<script>window.location.replace("https:\/\/player.abyssplayer.com\/XyZ9Q");</script>` +
		`<meta http-equiv="refresh" content="0;url=/go/next">`)
	got := redirectTargets("https://short.icu/abc", page)
	want := []string{"https://player.abyssplayer.com/XyZ9Q", "https://short.icu/go/next"}
	if len(got) != len(want) {
		t.Fatalf("targets = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("targets = %v, want %v", got, want)
		}
	}
	if targets := redirectTargets("https://short.icu/abc", `<script>location="http://127.0.0.1/x"</script>`); len(targets) != 0 {
		t.Fatalf("expected loopback target rejected, got %v", targets)
	}
}

func TestIframeTargets(t *testing.T) {
	got := iframeTargets("https://page.example/x", `<iframe src="/frame/y"></iframe><iframe src="//cdn.example/z"></iframe>`)
	if len(got) != 2 || got[0] != "https://page.example/frame/y" || got[1] != "https://cdn.example/z" {
		t.Fatalf("iframe targets = %v", got)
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
