package telegram

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/gotd/td/tg"
)

func TestTelegramLimit(t *testing.T) {
	tests := []struct {
		offset, want int64
		limit        int
	}{
		{0, 68754, 128 << 10},          // 小图尾部：128 KiB 是合法 2 的幂
		{0, chunkSize, chunkSize},      // 整块
		{0, 406599, 512 << 10},         // 视频尾块
		{chunkSize - 4096, 4096, 4096}, // 1 MiB 窗口末尾
		{chunkSize - 8192, 8192, 8192},
		{4096, 1<<20 - 4096, 512 << 10}, // 无法一次覆盖时退回窗口内最大 2 的幂
	}
	for _, tt := range tests {
		if got := telegramLimit(tt.offset, tt.want); got != tt.limit {
			t.Errorf("telegramLimit(%d, %d) = %d, want %d", tt.offset, tt.want, got, tt.limit)
		}
		limit := int64(telegramLimit(tt.offset, tt.want))
		if limit%chunkAlign != 0 || limit > chunkSize || chunkSize%limit != 0 {
			t.Errorf("telegramLimit(%d, %d) = %d is not a valid upload.getFile limit", tt.offset, tt.want, limit)
		}
		windowEnd := (tt.offset/chunkSize + 1) * chunkSize
		if tt.offset+limit > windowEnd {
			t.Errorf("telegramLimit(%d, %d) = %d crosses the 1 MiB window", tt.offset, tt.want, limit)
		}
	}
}

func TestInlineResultURL(t *testing.T) {
	tests := []struct {
		title, desc, url string
		want             string
	}{
		{"t", "d", "https://example.com/a", "https://example.com/a"},
		{"标题", "https://t.me/channel/123", "", "https://t.me/channel/123"},
		{"标题", "查看 https://t.me/ch/9 详情", "", "https://t.me/ch/9"},
		{"标题", "没有链接", "", ""},
	}
	for _, tt := range tests {
		v := &tg.BotInlineResult{Title: tt.title, Description: tt.desc}
		if tt.url != "" {
			v.SetURL(tt.url)
		}
		if got := inlineResultURL(v); got != tt.want {
			t.Errorf("inlineResultURL(%q, %q, %q) = %q, want %q", tt.title, tt.desc, tt.url, got, tt.want)
		}
	}
}

func TestHasUsername(t *testing.T) {
	u := &tg.User{}
	u.SetUsername("JisoCNBot")
	u.SetUsernames([]tg.Username{{Username: "jiso"}, {Username: "jisou2b"}})
	if !hasUsername(u, "jisocnbot") {
		t.Error("primary username should match case-insensitively")
	}
	if !hasUsername(u, "JISO") {
		t.Error("collectible username should match")
	}
	if hasUsername(u, "jisou") {
		t.Error("unexpected match")
	}
}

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

func TestMediaPageCache(t *testing.T) {
	m := &Manager{mediaPages: make(map[mediaPageKey]mediaPageEntry)}
	m.storeMediaPage(7, 42, 30, "", []Media{{MessageID: 42, Title: "a"}}, 41)

	items, next, ok := m.cachedMediaPage(7, 42, 30, "")
	if !ok || next != 41 || len(items) != 1 || items[0].MessageID != 42 {
		t.Fatalf("cache miss: ok=%v next=%d items=%+v", ok, next, items)
	}
	items[0].MessageID = 99
	again, _, _ := m.cachedMediaPage(7, 42, 30, "")
	if again[0].MessageID != 42 {
		t.Fatal("cached items should not be mutated by callers")
	}
	if _, _, ok := m.cachedMediaPage(7, 43, 30, ""); ok {
		t.Fatal("unexpected hit for different offset")
	}

	m.storeMediaPage(7, 50, 30, "", nil, 0)
	empty, _, ok := m.cachedMediaPage(7, 50, 30, "")
	if !ok || empty == nil {
		t.Fatal("empty cached page should be a non-nil slice")
	}

	key := mediaPageKey{channelID: 7, offsetID: 42, limit: 30}
	m.mediaPages[key] = mediaPageEntry{items: []Media{{MessageID: 42}}, at: time.Now().Add(-mediaPageTTL)}
	if _, _, ok := m.cachedMediaPage(7, 42, 30, ""); ok {
		t.Fatal("expired page should be evicted")
	}

	for i := 0; i < mediaPageMax+10; i++ {
		m.storeMediaPage(int64(i), 1, 30, "", []Media{{MessageID: i}}, 0)
	}
	if len(m.mediaPages) > mediaPageMax {
		t.Fatalf("cache grew to %d entries, want <= %d", len(m.mediaPages), mediaPageMax)
	}
}

func TestScanMediaPagesSkipsTextOnlyPages(t *testing.T) {
	m, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ch := &tg.Channel{ID: 1}
	calls := 0
	fetch := func(_ context.Context, cursor int) ([]tg.MessageClass, error) {
		calls++
		switch calls {
		case 1:
			if cursor != 0 {
				t.Fatalf("first cursor = %d, want 0", cursor)
			}
			return []tg.MessageClass{
				&tg.Message{ID: 10, Message: "text"},
				&tg.Message{ID: 9, Message: "text"},
			}, nil
		case 2:
			if cursor != 9 {
				t.Fatalf("second cursor = %d, want 9", cursor)
			}
			photo := &tg.Photo{
				ID:         100,
				AccessHash: 1,
				Sizes:      []tg.PhotoSizeClass{&tg.PhotoSize{Type: "m", W: 10, H: 10, Size: 123}},
			}
			return []tg.MessageClass{
				&tg.Message{ID: 8, Media: &tg.MessageMediaPhoto{Photo: photo}},
			}, nil
		default:
			t.Fatalf("unexpected extra fetch (call %d)", calls)
			return nil, nil
		}
	}
	items, next, err := m.scanMediaPages(context.Background(), ch, 0, 2, fetch)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || len(items) != 1 || next != 0 {
		t.Fatalf("calls=%d items=%d next=%d, want 2/1/0", calls, len(items), next)
	}
}

func TestScanMediaPagesStopsAtScanLimit(t *testing.T) {
	m, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ch := &tg.Channel{ID: 1}
	calls := 0
	fetch := func(_ context.Context, cursor int) ([]tg.MessageClass, error) {
		calls++
		base := 10 - (calls-1)*2
		return []tg.MessageClass{
			&tg.Message{ID: base, Message: "text"},
			&tg.Message{ID: base - 1, Message: "text"},
		}, nil
	}
	items, next, err := m.scanMediaPages(context.Background(), ch, 0, 2, fetch)
	if err != nil {
		t.Fatal(err)
	}
	if calls != mediaScanPages || len(items) != 0 || next != 5 {
		t.Fatalf("calls=%d items=%d next=%d, want %d/0/5", calls, len(items), next, mediaScanPages)
	}
}
