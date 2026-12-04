package goserver

import (
	"bytes"
	"crypto/ecdh"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"videoviewer/pkg/av"
	"videoviewer/pkg/javdb"
	"videoviewer/pkg/synccrypto"
	"videoviewer/pkg/syncproto"
	"videoviewer/pkg/syncserver"
)

const testLocalToken = "test-token-0123456789abcdef"

func newLocalSyncServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	jc, err := javdb.New()
	if err != nil {
		t.Fatal(err)
	}
	srv := &Server{javdb: jc, cfStore: av.NewCFStore(""), localToken: testLocalToken}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/auth/status", srv.nativeToken(srv.handleAuthStatus))
	mux.HandleFunc("GET /api/sync/status", srv.nativeToken(srv.handleSyncStatus))
	mux.HandleFunc("POST /api/sync/run", srv.nativeToken(srv.handleSyncRun))
	mux.HandleFunc("POST /api/sync/rebind", srv.nativeToken(srv.handleSyncRebind))
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return srv, ts
}

func callLocal(t *testing.T, ts *httptest.Server, method, path string, body any, token string, mutate func(*http.Request)) (*http.Response, []byte) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, ts.URL+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set(localTokenHeader, token)
	}
	if mutate != nil {
		mutate(req)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, data
}

// entryGateway fakes the nginx portal gateway: it maps the portal cookie to a
// uid for both /api/me and the vvsync identity headers.
type entryGateway struct {
	inner  http.Handler
	uidFor func(cookie string) string

	mu       sync.Mutex
	last     syncproto.Request
	haveLast bool
	innerAlt http.Handler
}

func (g *entryGateway) uid(cookie string) string {
	if g.uidFor == nil {
		return "u_1"
	}
	return g.uidFor(cookie)
}

func (g *entryGateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/api/me":
		uid := g.uid(r.Header.Get("Cookie"))
		if uid == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"user": map[string]string{
			"uid": uid, "username": "user-" + uid,
		}})
	case strings.HasPrefix(r.URL.Path, "/videoviewer/"):
		uid := g.uid(r.Header.Get("Cookie"))
		if uid == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		r.Body.Close()
		var decoded syncproto.Request
		if len(body) > 0 && json.Unmarshal(body, &decoded) == nil {
			g.mu.Lock()
			g.last = decoded
			g.haveLast = true
			g.mu.Unlock()
		}
		next := r.Clone(r.Context())
		next.URL.Path = strings.TrimPrefix(r.URL.Path, "/videoviewer")
		next.Body = io.NopCloser(bytes.NewReader(body))
		next.ContentLength = int64(len(body))
		next.Header.Set("X-Entry-Proxy-Key", "test-gateway-key")
		next.Header.Set("X-Entry-Service", "videoviewer")
		next.Header.Set("X-Entry-User-Id", uid)
		if g.innerAlt != nil {
			g.innerAlt.ServeHTTP(w, next)
			return
		}
		g.inner.ServeHTTP(w, next)
	default:
		http.NotFound(w, r)
	}
}

func (g *entryGateway) lastRequest() (syncproto.Request, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.last, g.haveLast
}

func newRealVVSync(t *testing.T) http.Handler {
	t.Helper()
	kid, priv, _, err := synccrypto.NewKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	store, err := syncserver.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	srv, err := syncserver.New(store, map[string]*ecdh.PrivateKey{kid: priv}, []byte("test-gateway-key"))
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

func runSyncRequest(t *testing.T, ts *httptest.Server, req syncRunRequest) (int, map[string]any) {
	t.Helper()
	resp, data := callLocal(t, ts, http.MethodPost, "/api/sync/run", req, testLocalToken, nil)
	var body map[string]any
	_ = json.Unmarshal(data, &body)
	return resp.StatusCode, body
}

func TestNativeTokenAuth(t *testing.T) {
	_, ts := newLocalSyncServer(t)
	if resp, _ := callLocal(t, ts, http.MethodGet, "/api/auth/status", nil, "", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing token: %d", resp.StatusCode)
	}
	if resp, _ := callLocal(t, ts, http.MethodGet, "/api/auth/status", nil, "wrong-token-0123456789", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong token: %d", resp.StatusCode)
	}
	if resp, _ := callLocal(t, ts, http.MethodGet, "/api/auth/status", nil, testLocalToken, func(r *http.Request) {
		r.Header.Set("Origin", "https://evil.example")
	}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("origin: %d", resp.StatusCode)
	}
	if resp, body := callLocal(t, ts, http.MethodGet, "/api/auth/status", nil, testLocalToken, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("valid token: %d %s", resp.StatusCode, body)
	}
}

func TestSyncRunEndToEndAndNoEcho(t *testing.T) {
	SetDataDir(t.TempDir())
	srv, ts := newLocalSyncServer(t)
	if err := addSubscription(Subscription{ID: "m1", Name: "Movie", Kind: KindMovie}); err != nil {
		t.Fatal(err)
	}
	if err := addTelegramSubscription(TelegramSubscription{ID: 42, Title: "Channel"}); err != nil {
		t.Fatal(err)
	}

	gw := &entryGateway{inner: newRealVVSync(t), uidFor: func(cookie string) string {
		if strings.Contains(cookie, "alice") {
			return "u_alice"
		}
		return ""
	}}
	portal := httptest.NewServer(gw)
	defer portal.Close()

	req := syncRunRequest{
		PortalBase:   portal.URL,
		PortalCookie: "__Host-entry_session=alice",
		DeviceID:     "dev-a",
		Changes: []syncproto.Record{
			{Dataset: syncproto.DatasetSettings, Key: "theme_mode", T: 1000, Value: json.RawMessage(`"dark"`)},
		},
	}
	status, body := runSyncRequest(t, ts, req)
	if status != http.StatusOK {
		t.Fatalf("sync status %d: %v", status, body)
	}
	if body["uid"] != "u_alice" {
		t.Fatalf("uid = %v", body["uid"])
	}
	records, _ := body["records"].([]any)
	if len(records) == 0 {
		t.Fatal("expected echoed Flutter setting")
	}
	pushed, _ := gw.lastRequest()
	if len(pushed.Changes) < 3 {
		t.Fatalf("expected subscriptions, telegram and flutter changes, got %d", len(pushed.Changes))
	}

	status, body = runSyncRequest(t, ts, req)
	if status != http.StatusOK {
		t.Fatalf("second sync status %d: %v", status, body)
	}
	pushed, _ = gw.lastRequest()
	if len(pushed.Changes) != 1 {
		t.Fatalf("only the repeated Flutter setting should be sent, got %d changes", len(pushed.Changes))
	}

	// A second device (fresh data dir) pulls the account's backend data.
	dir2 := t.TempDir()
	SetDataDir(dir2)
	_, ts2 := newLocalSyncServer(t)
	status, body = runSyncRequest(t, ts2, req)
	if status != http.StatusOK {
		t.Fatalf("device b sync status %d: %v", status, body)
	}
	subs := listSubscriptions()
	if len(subs) != 1 || subs[0].ID != "m1" {
		t.Fatalf("device b subscriptions = %+v", subs)
	}
	tgSubs := listTelegramSubscriptions()
	if len(tgSubs) != 1 || tgSubs[0].ID != 42 {
		t.Fatalf("device b telegram subs = %+v", tgSubs)
	}
	_ = srv
}

func TestSyncAccountMismatch(t *testing.T) {
	SetDataDir(t.TempDir())
	_, ts := newLocalSyncServer(t)
	gw := &entryGateway{inner: newRealVVSync(t), uidFor: func(cookie string) string {
		if strings.Contains(cookie, "alice") {
			return "u_alice"
		}
		return "u_bob"
	}}
	portal := httptest.NewServer(gw)
	defer portal.Close()

	base := syncRunRequest{PortalBase: portal.URL, PortalCookie: "s=alice", DeviceID: "dev-a"}
	if status, body := runSyncRequest(t, ts, base); status != http.StatusOK {
		t.Fatalf("first sync %d: %v", status, body)
	}
	base.PortalCookie = "s=bob"
	status, body := runSyncRequest(t, ts, base)
	if status != http.StatusConflict || body["error"] != "account_mismatch" {
		t.Fatalf("expected account_mismatch, got %d %v", status, body)
	}
}

func TestSyncRebindWipesCredentials(t *testing.T) {
	SetDataDir(t.TempDir())
	srv, ts := newLocalSyncServer(t)
	if err := addSubscription(Subscription{ID: "m1", Name: "Movie", Kind: KindMovie}); err != nil {
		t.Fatal(err)
	}
	srv.javdb.SetSession("_jdb_session=secret", "jwt-secret")
	saveSession("_jdb_session=secret", "jwt-secret", "alice", "pw")
	srv.mu.Lock()
	srv.username, srv.password = "alice", "pw"
	srv.mu.Unlock()
	st, err := newSyncState("u_old", "http://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	if err := saveSyncState(st); err != nil {
		t.Fatal(err)
	}

	gw := &entryGateway{inner: newRealVVSync(t), uidFor: func(string) string { return "u_new" }}
	portal := httptest.NewServer(gw)
	defer portal.Close()

	resp, data := callLocal(t, ts, http.MethodPost, "/api/sync/rebind", syncRebindRequest{
		PortalBase: portal.URL, PortalCookie: "s=new", DeviceID: "dev-a", Confirm: "WIPE",
	}, testLocalToken, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rebind %d: %s", resp.StatusCode, data)
	}
	if cookie, token := srv.javdb.Session(); cookie != "" || token != "" {
		t.Fatal("javdb session not cleared")
	}
	srv.mu.Lock()
	user := srv.username
	srv.mu.Unlock()
	if user != "" {
		t.Fatal("saved username not cleared")
	}
	if path, _ := sessionFile(); path != "" {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("session file still present: %v", err)
		}
	}
	if subs := listSubscriptions(); len(subs) != 1 {
		t.Fatalf("subscriptions should be retained, got %+v", subs)
	}
	st, err = loadSyncState()
	if err != nil {
		t.Fatal(err)
	}
	if st.UID != "u_new" || st.Revision != 0 || st.FirstDone {
		t.Fatalf("state after rebind: %+v", st)
	}
}

func TestSyncAppliesAndClearsJavDBCredentials(t *testing.T) {
	SetDataDir(t.TempDir())
	srv, ts := newLocalSyncServer(t)
	response := syncproto.Response{Protocol: 1, Revision: 7, ServerTime: 1, Records: []syncproto.Record{
		{Dataset: syncproto.DatasetJavDBCredentials, Key: "default", T: 500, Rev: 7,
			Value: json.RawMessage(`{"cookie":"_jdb_session=x","app_token":"tok","username":"alice","password":"pw"}`)},
	}}
	gw := &entryGateway{uidFor: func(string) string { return "u_1" }}
	gw.innerAlt = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(response)
	})
	portal := httptest.NewServer(gw)
	defer portal.Close()

	req := syncRunRequest{PortalBase: portal.URL, PortalCookie: "s=1", DeviceID: "dev-a"}
	status, body := runSyncRequest(t, ts, req)
	if status != http.StatusOK {
		t.Fatalf("sync %d: %v", status, body)
	}
	if body["auth_changed"] != true {
		t.Fatalf("auth_changed = %v", body["auth_changed"])
	}
	cookie, token := srv.javdb.Session()
	if cookie != "_jdb_session=x" || token != "tok" {
		t.Fatalf("session = %q %q", cookie, token)
	}
	if path, _ := sessionFile(); path == "" {
		t.Fatal("no session path")
	} else if _, err := os.Stat(path); err != nil {
		t.Fatalf("session file: %v", err)
	}

	response.Records = []syncproto.Record{{Dataset: syncproto.DatasetJavDBCredentials, Key: "default", T: 600, Rev: 8, Del: true}}
	status, body = runSyncRequest(t, ts, req)
	if status != http.StatusOK {
		t.Fatalf("sync del %d: %v", status, body)
	}
	if cookie, token := srv.javdb.Session(); cookie != "" || token != "" {
		t.Fatal("session not cleared by tombstone")
	}
	if path, _ := sessionFile(); path != "" {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("session file should be removed: %v", err)
		}
	}
}

func TestSyncSkipCredentialsIgnoresRemote(t *testing.T) {
	SetDataDir(t.TempDir())
	srv, ts := newLocalSyncServer(t)
	response := syncproto.Response{Protocol: 1, Revision: 3, ServerTime: 1, Records: []syncproto.Record{
		{Dataset: syncproto.DatasetJavDBCredentials, Key: "default", T: 500, Rev: 3,
			Value: json.RawMessage(`{"cookie":"_jdb_session=x","app_token":"tok"}`)},
		{Dataset: syncproto.DatasetTelegramCredentials, Key: "default", T: 500, Rev: 3,
			Value: json.RawMessage(`{"api_id":1,"api_hash":"h"}`)},
	}}
	gw := &entryGateway{uidFor: func(string) string { return "u_1" }}
	gw.innerAlt = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(response)
	})
	portal := httptest.NewServer(gw)
	defer portal.Close()

	req := syncRunRequest{PortalBase: portal.URL, PortalCookie: "s=1", DeviceID: "dev-a", SkipCredentials: true}
	status, body := runSyncRequest(t, ts, req)
	if status != http.StatusOK {
		t.Fatalf("sync %d: %v", status, body)
	}
	if cookie, token := srv.javdb.Session(); cookie != "" || token != "" {
		t.Fatal("skip_credentials must not apply javdb credentials")
	}
	if path, _ := sessionFile(); path != "" {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatal("skip_credentials wrote a session file")
		}
	}
	records, _ := body["records"].([]any)
	if len(records) != 0 {
		t.Fatalf("backend credentials must not leak to Flutter: %v", records)
	}
	st, err := loadSyncState()
	if err != nil {
		t.Fatal(err)
	}
	if ds := st.Datasets[syncproto.DatasetJavDBCredentials]; ds != nil && len(ds.Seen) != 0 {
		t.Fatalf("skip_credentials must not update snapshots: %+v", ds)
	}
}

func TestValidatePortalBase(t *testing.T) {
	if _, err := normalizePortalBase("http://example.com"); err == nil {
		t.Fatal("plain http to remote host must be rejected")
	}
	if got, err := normalizePortalBase("http://127.0.0.1:8080/"); err != nil || got != "http://127.0.0.1:8080" {
		t.Fatalf("localhost = %q %v", got, err)
	}
	if _, err := normalizePortalBase("https://example.com/path"); err == nil {
		t.Fatal("portal base with path must be rejected")
	}
}
