package goserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"videoviewer/pkg/telegram"
)

type fakeTelegram struct {
	status     telegram.Status
	channels   []telegram.Channel
	media      []telegram.Media
	next       int
	stream     *telegram.Stream
	imported   []byte
	importArgs [3]string
}

func (f *fakeTelegram) AutoStart() {}
func (f *fakeTelegram) Close()     {}
func (f *fakeTelegram) Status() telegram.Status {
	return f.status
}
func (f *fakeTelegram) Configure(int, string) error { return nil }
func (f *fakeTelegram) SetBotUsername(string) error { return nil }
func (f *fakeTelegram) SetProxy(string) error       { return nil }
func (f *fakeTelegram) LoginStart(context.Context, int, string, string) error {
	return nil
}
func (f *fakeTelegram) LoginCode(context.Context, string) error     { return nil }
func (f *fakeTelegram) LoginPassword(context.Context, string) error { return nil }
func (f *fakeTelegram) ImportSession(_ context.Context, apiID int, apiHash, phone, bot string, data []byte) (telegram.Status, error) {
	f.imported = append([]byte(nil), data...)
	f.importArgs = [3]string{apiHash, phone, bot}
	f.status = telegram.Status{Configured: true, LoggedIn: true, Running: true}
	if apiID <= 0 {
		return telegram.Status{}, telegram.ErrNotConfigured
	}
	return f.status, nil
}
func (f *fakeTelegram) Logout(context.Context) error { return nil }
func (f *fakeTelegram) Channels(context.Context) ([]telegram.Channel, error) {
	return f.channels, nil
}
func (f *fakeTelegram) Media(context.Context, int64, int, int) ([]telegram.Media, int, error) {
	return f.media, f.next, nil
}
func (f *fakeTelegram) MediaSearch(context.Context, int64, string, int, int) ([]telegram.Media, int, error) {
	return f.media, f.next, nil
}
func (f *fakeTelegram) Search(context.Context, string, string) ([]telegram.SearchResult, string, error) {
	return []telegram.SearchResult{{ID: "r1", Kind: "link", URL: "https://e/x"}}, "next", nil
}
func (f *fakeTelegram) ResolveLink(_ context.Context, raw string) (*telegram.LinkDetail, error) {
	return &telegram.LinkDetail{Kind: telegram.LinkChannel, URL: raw}, nil
}
func (f *fakeTelegram) Channel(_ context.Context, ref string) (telegram.ChannelInfo, error) {
	return telegram.ChannelInfo{ID: 42, Title: "chan", Joined: true}, nil
}
func (f *fakeTelegram) JoinChannel(_ context.Context, ref string) (telegram.ChannelInfo, error) {
	return telegram.ChannelInfo{ID: 42, Title: "chan", Joined: true}, nil
}
func (f *fakeTelegram) OpenStream(context.Context, string) (*telegram.Stream, error) {
	return f.stream, nil
}
func (f *fakeTelegram) OpenThumb(context.Context, string) (*telegram.Stream, error) {
	return f.stream, nil
}

func TestTelegramStatusRequiresLoopback(t *testing.T) {
	s := &Server{tg: &fakeTelegram{status: telegram.Status{Configured: true}}}
	h := loopbackOnly(s.handleTelegramStatus)

	req := httptest.NewRequest(http.MethodGet, "/api/telegram/status", nil)
	req.RemoteAddr = "192.0.2.10:5555"
	rec := httptest.NewRecorder()
	h(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-loopback status = %d, want 403", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/telegram/status", nil)
	req.RemoteAddr = "127.0.0.1:5555"
	rec = httptest.NewRecorder()
	h(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("loopback status = %d, want 200", rec.Code)
	}
	var got telegram.Status
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Configured {
		t.Fatal("expected configured status")
	}
}

func TestTelegramSessionImport(t *testing.T) {
	fake := &fakeTelegram{}
	s := &Server{tg: fake}
	body := `{"api_id":123,"api_hash":"hash","phone":"+100","bot_username":"@Foo","session_base64":"` +
		base64.StdEncoding.EncodeToString([]byte{1, 2, 3, 4}) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/telegram/session/import", strings.NewReader(body))
	rec := httptest.NewRecorder()
	s.handleTelegramSessionImport(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("import status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if string(fake.imported) != string([]byte{1, 2, 3, 4}) {
		t.Fatalf("imported bytes = %v", fake.imported)
	}
	if fake.importArgs != [3]string{"hash", "+100", "@Foo"} {
		t.Fatalf("import args = %v", fake.importArgs)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/telegram/session/import",
		strings.NewReader(`{"api_id":1,"api_hash":"h","session_base64":"not base64!!"}`))
	rec = httptest.NewRecorder()
	s.handleTelegramSessionImport(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid base64 status = %d, want 400", rec.Code)
	}
}

func TestTelegramChannelsAndMedia(t *testing.T) {
	fake := &fakeTelegram{
		channels: []telegram.Channel{{ID: 42, Title: "chan"}},
		media:    []telegram.Media{{MessageID: 7, Kind: "video", StreamURL: "/api/telegram/stream/tok/a.mp4"}},
		next:     3,
	}
	s := &Server{tg: fake}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/telegram/channels", loopbackOnly(s.handleTelegramChannels))
	mux.HandleFunc("GET /api/telegram/channels/{id}/media", loopbackOnly(s.handleTelegramMedia))

	req := httptest.NewRequest(http.MethodGet, "/api/telegram/channels", nil)
	req.RemoteAddr = "127.0.0.1:1"
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"chan"`) {
		t.Fatalf("channels response = %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/telegram/channels/42/media?offset_id=9&limit=5", nil)
	req.RemoteAddr = "127.0.0.1:1"
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("media status = %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"next_offset_id":3`) {
		t.Fatalf("media body = %s", rec.Body.String())
	}
}

func TestTelegramStreamRange(t *testing.T) {
	fake := &fakeTelegram{
		stream: &telegram.Stream{
			Reader: strings.NewReader("0123456789"),
			Name:   "a.mp4",
			Mime:   "video/mp4",
			Size:   10,
		},
	}
	s := &Server{tg: fake}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/telegram/stream/{token}/{name}", loopbackOnly(s.handleTelegramStream))

	req := httptest.NewRequest(http.MethodGet, "/api/telegram/stream/tok/a.mp4", nil)
	req.RemoteAddr = "127.0.0.1:1"
	req.Header.Set("Range", "bytes=2-5")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusPartialContent {
		t.Fatalf("range status = %d, want 206 (body %s)", rec.Code, rec.Body.String())
	}
	if got := rec.Body.String(); got != "2345" {
		t.Fatalf("range body = %q, want 2345", got)
	}
	if got := rec.Header().Get("Content-Range"); got != "bytes 2-5/10" {
		t.Fatalf("content-range = %q", got)
	}
}
