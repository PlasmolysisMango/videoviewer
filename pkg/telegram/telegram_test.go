package telegram

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gotd/td/tg"
)

func TestTokenStoreExpiryAndClear(t *testing.T) {
	s := newTokenStore()
	entry := &tokenEntry{name: "a.mp4", mime: "video/mp4", size: 10}
	token := s.put(entry)
	if token == "" {
		t.Fatal("put returned empty token")
	}
	if _, ok := s.get(token); !ok {
		t.Fatal("fresh token should be retrievable")
	}
	entry.at = time.Now().Add(-tokenTTL - time.Minute)
	if _, ok := s.get(token); ok {
		t.Fatal("expired token should be dropped")
	}
	token = s.put(&tokenEntry{name: "b.mp4"})
	s.clear()
	if _, ok := s.get(token); ok {
		t.Fatal("clear should drop all tokens")
	}
}

func TestTokenStoreCapacity(t *testing.T) {
	s := newTokenStore()
	for i := 0; i < maxTokens+20; i++ {
		s.put(&tokenEntry{name: "x"})
	}
	s.mu.Lock()
	n := len(s.m)
	s.mu.Unlock()
	if n != maxTokens {
		t.Fatalf("token store size = %d, want %d", n, maxTokens)
	}
}

func TestChunkCacheFIFOEviction(t *testing.T) {
	c := newChunkCache(8)
	k1 := chunkKey{id: "d", idx: 0}
	k2 := chunkKey{id: "d", idx: 1}
	k3 := chunkKey{id: "d", idx: 2}
	c.put(k1, []byte("1234"))
	c.put(k2, []byte("5678"))
	if _, ok := c.get(k1); !ok {
		t.Fatal("k1 should be cached")
	}
	c.put(k3, []byte("abcd"))
	if _, ok := c.get(k1); ok {
		t.Fatal("k1 should be evicted after capacity exceeded")
	}
	if _, ok := c.get(k3); !ok {
		t.Fatal("k3 should be cached")
	}
	c.clear()
	if _, ok := c.get(k2); ok {
		t.Fatal("clear should drop chunks")
	}
}

func TestSanitizeFileName(t *testing.T) {
	cases := []struct{ in, want string }{
		{"../evil.mp4", "evil.mp4"},
		{`C:\videos\a.mkv`, "a.mkv"},
		{"  ", "fallback.mp4"},
		{"", "fallback.mp4"},
		{"bad\x00name.mp4", "badname.mp4"},
	}
	for _, tc := range cases {
		if got := sanitizeFileName(tc.in, "fallback.mp4"); got != tc.want {
			t.Errorf("sanitizeFileName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestInferMime(t *testing.T) {
	cases := []struct{ name, mime, want string }{
		{"a.mp4", "", "video/mp4"},
		{"a.MKV", "application/octet-stream", "video/x-matroska"},
		{"a.mp3", "", "audio/mpeg"},
		{"a.flac", "", "audio/flac"},
		{"a.webm", "video/webm", "video/webm"},
		{"a.unknown", "", ""},
	}
	for _, tc := range cases {
		if got := inferMime(tc.name, tc.mime); got != tc.want {
			t.Errorf("inferMime(%q,%q) = %q, want %q", tc.name, tc.mime, got, tc.want)
		}
	}
}

func TestExtForMime(t *testing.T) {
	if got := extForMime("video/x-matroska"); got != "mkv" {
		t.Fatalf("extForMime mkv = %q", got)
	}
	if got := extForMime("application/octet-stream"); got != "jpg" {
		t.Fatalf("extForMime fallback = %q", got)
	}
}

func TestTruncateTitle(t *testing.T) {
	if got := truncateTitle("  a \n b  "); got != "a b" {
		t.Fatalf("truncateTitle normalize = %q", got)
	}
	long := make([]rune, 200)
	for i := range long {
		long[i] = '字'
	}
	if got := truncateTitle(string(long)); len([]rune(got)) != 120 {
		t.Fatalf("truncateTitle length = %d", len([]rune(got)))
	}
}

func TestStreamURL(t *testing.T) {
	got := streamURL("abc", "a b.mp4")
	want := "/api/telegram/stream/abc/a%20b.mp4"
	if got != want {
		t.Fatalf("streamURL = %q, want %q", got, want)
	}
}

func TestDescribeDocumentVideo(t *testing.T) {
	doc := &tg.Document{
		ID:         42,
		AccessHash: 7,
		MimeType:   "video/mp4",
		Size:       1234,
		Attributes: []tg.DocumentAttributeClass{
			&tg.DocumentAttributeVideo{Duration: 65, W: 1920, H: 1080},
			&tg.DocumentAttributeFilename{FileName: "clip.mp4"},
		},
		Thumbs: []tg.PhotoSizeClass{
			&tg.PhotoSize{Type: "m", Size: 100},
			&tg.PhotoSize{Type: "x", Size: 300},
		},
	}
	doc.Flags.Set(0) // thumbs 字段为 flags.0 可选
	desc, ok := describeDocument(doc)
	if !ok {
		t.Fatal("describeDocument should accept video")
	}
	if desc.kind != "video" || desc.name != "clip.mp4" || desc.mime != "video/mp4" {
		t.Fatalf("unexpected desc: %+v", desc)
	}
	if desc.duration != 65 || desc.width != 1920 || desc.height != 1080 {
		t.Fatalf("unexpected metadata: %+v", desc)
	}
	if desc.thumbType != "x" || desc.thumbSize != 300 {
		t.Fatalf("unexpected thumb: %+v", desc)
	}
}

func TestDescribeDocumentSkipsOther(t *testing.T) {
	doc := &tg.Document{
		ID:       1,
		MimeType: "application/pdf",
		Attributes: []tg.DocumentAttributeClass{
			&tg.DocumentAttributeFilename{FileName: "a.pdf"},
		},
	}
	if _, ok := describeDocument(doc); ok {
		t.Fatal("pdf should be skipped")
	}
}

func TestImportSessionValidatesInput(t *testing.T) {
	m, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.ImportSession(context.Background(), 0, "", "", "", []byte{1}); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("missing credentials err = %v", err)
	}
	if _, err := m.ImportSession(context.Background(), 123, "hash", "", "", nil); err == nil {
		t.Fatal("empty session should be rejected")
	}
	if _, err := m.ImportSession(context.Background(), 123, "hash", "", "", make([]byte, maxImportSessionBytes+1)); err == nil {
		t.Fatal("oversized session should be rejected")
	}
}
