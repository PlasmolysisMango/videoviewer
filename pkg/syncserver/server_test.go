package syncserver

import (
	"bytes"
	"crypto/ecdh"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"videoviewer/pkg/synccrypto"
	"videoviewer/pkg/syncproto"
)

type testEnv struct {
	t        *testing.T
	server   *Server
	http     *httptest.Server
	store    *Store
	kid      string
	priv     *ecdh.PrivateKey
	pub      *ecdh.PublicKey
	proxyKey string
}

func newTestEnv(t *testing.T, dir string) *testEnv {
	t.Helper()
	kid, priv, pub, err := synccrypto.NewKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	if dir == "" {
		dir = t.TempDir()
	}
	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	proxyKey := "test-proxy-key"
	srv, err := New(store, map[string]*ecdh.PrivateKey{kid: priv}, []byte(proxyKey))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	t.Cleanup(ts.Close)
	return &testEnv{t: t, server: srv, http: ts, store: store, kid: kid, priv: priv, pub: pub, proxyKey: proxyKey}
}

func (e *testEnv) do(uid string, req syncproto.Request, mutate func(*http.Request)) (*http.Response, []byte) {
	e.t.Helper()
	body, err := json.Marshal(req)
	if err != nil {
		e.t.Fatal(err)
	}
	return e.doRaw(uid, body, mutate)
}

func (e *testEnv) doRaw(uid string, body []byte, mutate func(*http.Request)) (*http.Response, []byte) {
	e.t.Helper()
	r, err := http.NewRequest(http.MethodPost, e.http.URL+"/api/sync", bytes.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Entry-Proxy-Key", e.proxyKey)
	r.Header.Set("X-Entry-Service", "videoviewer")
	if uid != "" {
		r.Header.Set("X-Entry-User-Id", uid)
	}
	if mutate != nil {
		mutate(r)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		e.t.Fatal(err)
	}
	data, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		e.t.Fatal(err)
	}
	return resp, data
}

func (e *testEnv) sync(uid string, req syncproto.Request) syncproto.Response {
	e.t.Helper()
	resp, data := e.do(uid, req, nil)
	if resp.StatusCode != http.StatusOK {
		e.t.Fatalf("sync status %d: %s", resp.StatusCode, data)
	}
	var out syncproto.Response
	if err := json.Unmarshal(data, &out); err != nil {
		e.t.Fatalf("decode response: %v (%s)", err, data)
	}
	return out
}

func (e *testEnv) seal(uid, dataset, key string, at int64, plaintext string) *syncproto.Envelope {
	e.t.Helper()
	aad := synccrypto.BuildAAD(uid, dataset, key, at, e.kid)
	env, err := synccrypto.SealWithPublic(e.pub, e.kid, []byte(plaintext), aad)
	if err != nil {
		e.t.Fatal(err)
	}
	return env
}

func valRecord(dataset, key string, at int64, value string) syncproto.Record {
	return syncproto.Record{Dataset: dataset, Key: key, T: at, Value: json.RawMessage(value)}
}

func delRecord(dataset, key string, at int64) syncproto.Record {
	return syncproto.Record{Dataset: dataset, Key: key, T: at, Del: true}
}

func encRecord(dataset, key string, at int64, env *syncproto.Envelope) syncproto.Record {
	return syncproto.Record{Dataset: dataset, Key: key, T: at, Enc: env}
}

func findRecord(records []syncproto.Record, dataset, key string) *syncproto.Record {
	for i := range records {
		if records[i].Dataset == dataset && records[i].Key == key {
			return &records[i]
		}
	}
	return nil
}

func TestRejectsBadGatewayHeaders(t *testing.T) {
	e := newTestEnv(t, "")
	cases := map[string]func(*http.Request){
		"missing proxy":  func(r *http.Request) { r.Header.Del("X-Entry-Proxy-Key") },
		"wrong proxy":    func(r *http.Request) { r.Header.Set("X-Entry-Proxy-Key", "nope") },
		"wrong service":  func(r *http.Request) { r.Header.Set("X-Entry-Service", "other") },
		"missing uid":    func(r *http.Request) { r.Header.Del("X-Entry-User-Id") },
		"browser origin": func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") },
		"browser fetch":  func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			resp, _ := e.do("u_1", syncproto.Request{Protocol: 1, DeviceID: "d1"}, mutate)
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("status = %d, want 403", resp.StatusCode)
			}
		})
	}
}

func TestRejectsMalformedRequests(t *testing.T) {
	e := newTestEnv(t, "")
	if resp, _ := e.do("u_1", syncproto.Request{Protocol: 2, DeviceID: "d1"}, nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("protocol: status %d", resp.StatusCode)
	}
	if resp, _ := e.do("u_1", syncproto.Request{Protocol: 1, DeviceID: "bad device"}, nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("device: status %d", resp.StatusCode)
	}
	if resp, _ := e.do("u_1", syncproto.Request{Protocol: 1, DeviceID: "d1", Changes: []syncproto.Record{
		valRecord(syncproto.DatasetSettings, "k", 1, `1`),
		valRecord(syncproto.DatasetSettings, "k", 2, `2`),
	}}, nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("duplicate: status %d", resp.StatusCode)
	}
	if resp, _ := e.do("u_1", syncproto.Request{Protocol: 1, DeviceID: "d1", Changes: []syncproto.Record{
		valRecord("bogus", "k", 1, `1`),
	}}, nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("dataset: status %d", resp.StatusCode)
	}
	if resp, _ := e.do("u_1", syncproto.Request{Protocol: 1, DeviceID: "d1", Changes: []syncproto.Record{
		valRecord(syncproto.DatasetJavDBCredentials, "default", 1, `{"x":1}`),
	}}, nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("plain sensitive: status %d", resp.StatusCode)
	}
	if resp, _ := e.do("u_1", syncproto.Request{Protocol: 1, DeviceID: "d1", Changes: []syncproto.Record{
		encRecord(syncproto.DatasetTelegramCredentials, "default", 1, &syncproto.Envelope{KID: "deadbeef", Eph: "AA", Nonce: "AA", CT: "AA"}),
	}}, nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown kid: status %d", resp.StatusCode)
	}
	if resp, _ := e.doRaw("u_1", []byte(`{"protocol":1,"device_id":"d1","changes":[{"d":"settings","k":"k","t":1,"v":not-json}]}`), nil); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad value: status %d", resp.StatusCode)
	}
	if resp, _ := e.do("u_1", syncproto.Request{Protocol: 1, DeviceID: "d1"}, func(r *http.Request) {
		r.Header.Set("Content-Type", "text/plain")
	}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("content type: status %d", resp.StatusCode)
	}
}

func TestRegularLWWAndPull(t *testing.T) {
	e := newTestEnv(t, "")
	e.sync("u_1", syncproto.Request{Protocol: 1, DeviceID: "dev-a", Changes: []syncproto.Record{
		valRecord(syncproto.DatasetSettings, "theme_mode", 200, `"dark"`),
	}})
	out := e.sync("u_1", syncproto.Request{Protocol: 1, DeviceID: "dev-b", Changes: []syncproto.Record{
		valRecord(syncproto.DatasetSettings, "theme_mode", 100, `"light"`),
	}})
	rec := findRecord(out.Records, syncproto.DatasetSettings, "theme_mode")
	if rec == nil || string(rec.Value) != `"dark"` {
		t.Fatalf("older write must lose, got %+v", rec)
	}
	out = e.sync("u_1", syncproto.Request{Protocol: 1, DeviceID: "dev-b", Changes: []syncproto.Record{
		valRecord(syncproto.DatasetSettings, "theme_mode", 300, `"light"`),
	}})
	if rec := findRecord(out.Records, syncproto.DatasetSettings, "theme_mode"); rec == nil || string(rec.Value) != `"light"` {
		t.Fatalf("newer write must win, got %+v", rec)
	}
	pulled := e.sync("u_1", syncproto.Request{Protocol: 1, DeviceID: "dev-c", Since: 0})
	if rec := findRecord(pulled.Records, syncproto.DatasetSettings, "theme_mode"); rec == nil || string(rec.Value) != `"light"` {
		t.Fatalf("pull got %+v", rec)
	}
	empty := e.sync("u_1", syncproto.Request{Protocol: 1, DeviceID: "dev-c", Since: pulled.Revision})
	if len(empty.Records) != 0 {
		t.Fatalf("expected no records after cursor, got %+v", empty.Records)
	}
}

func TestTieBreakUsesDevice(t *testing.T) {
	e := newTestEnv(t, "")
	e.sync("u_1", syncproto.Request{Protocol: 1, DeviceID: "dev-b", Changes: []syncproto.Record{
		valRecord(syncproto.DatasetSettings, "k", 10, `1`),
	}})
	out := e.sync("u_1", syncproto.Request{Protocol: 1, DeviceID: "dev-a", Changes: []syncproto.Record{
		valRecord(syncproto.DatasetSettings, "k", 10, `2`),
	}})
	if rec := findRecord(out.Records, syncproto.DatasetSettings, "k"); rec == nil || string(rec.Value) != `1` {
		t.Fatalf("lexicographically larger device should win, got %+v", rec)
	}
}

func TestUserIsolation(t *testing.T) {
	e := newTestEnv(t, "")
	e.sync("u_a", syncproto.Request{Protocol: 1, DeviceID: "d1", Changes: []syncproto.Record{
		valRecord(syncproto.DatasetSettings, "k", 1, `"a"`),
	}})
	out := e.sync("u_b", syncproto.Request{Protocol: 1, DeviceID: "d1", Since: 0})
	if len(out.Records) != 0 {
		t.Fatalf("user b saw user a records: %+v", out.Records)
	}
}

func TestFirstSyncRemoteWinsExceptCredentials(t *testing.T) {
	e := newTestEnv(t, "")
	e.sync("u_1", syncproto.Request{Protocol: 1, DeviceID: "d1", First: true, Changes: []syncproto.Record{
		valRecord(syncproto.DatasetSettings, "theme_mode", 100, `"dark"`),
		valRecord(syncproto.DatasetSubscriptions, "movie|1", 100, `{"title":"A"}`),
		encRecord(syncproto.DatasetJavDBCredentials, "default", 200, e.seal("u_1", syncproto.DatasetJavDBCredentials, "default", 200, `{"cookie":"c1"}`)),
	}})

	out := e.sync("u_1", syncproto.Request{Protocol: 1, DeviceID: "d2", First: true, Changes: []syncproto.Record{
		valRecord(syncproto.DatasetSettings, "theme_mode", 900, `"light"`),
		valRecord(syncproto.DatasetSubscriptions, "movie|1", 900, `{"title":"B"}`),
		valRecord(syncproto.DatasetSubscriptions, "movie|2", 50, `{"title":"C"}`),
		encRecord(syncproto.DatasetJavDBCredentials, "default", 100, e.seal("u_1", syncproto.DatasetJavDBCredentials, "default", 100, `{"cookie":"old"}`)),
	}})
	if rec := findRecord(out.Records, syncproto.DatasetSettings, "theme_mode"); rec == nil || string(rec.Value) != `"dark"` {
		t.Fatalf("first sync must keep remote settings, got %+v", rec)
	}
	if rec := findRecord(out.Records, syncproto.DatasetSubscriptions, "movie|1"); rec == nil || string(rec.Value) != `{"title":"A"}` {
		t.Fatalf("first sync must keep remote subscription, got %+v", rec)
	}
	if rec := findRecord(out.Records, syncproto.DatasetSubscriptions, "movie|2"); rec == nil || string(rec.Value) != `{"title":"C"}` {
		t.Fatalf("first sync must add local-only key, got %+v", rec)
	}
	if rec := findRecord(out.Records, syncproto.DatasetJavDBCredentials, "default"); rec == nil || string(rec.Value) != `{"cookie":"c1"}` {
		t.Fatalf("credentials first sync must use LWW, got %+v", rec)
	}

	out = e.sync("u_1", syncproto.Request{Protocol: 1, DeviceID: "d2", First: true, Changes: []syncproto.Record{
		encRecord(syncproto.DatasetJavDBCredentials, "default", 300, e.seal("u_1", syncproto.DatasetJavDBCredentials, "default", 300, `{"cookie":"c2"}`)),
	}})
	if rec := findRecord(out.Records, syncproto.DatasetJavDBCredentials, "default"); rec == nil || string(rec.Value) != `{"cookie":"c2"}` {
		t.Fatalf("newer credentials must win even on first sync, got %+v", rec)
	}
}

func TestHistoryMaxMergeAndTombstone(t *testing.T) {
	e := newTestEnv(t, "")
	e.sync("u_1", syncproto.Request{Protocol: 1, DeviceID: "d1", Changes: []syncproto.Record{
		valRecord(syncproto.DatasetHistory, "m1", 100, `{"id":"m1","title":"A","viewedAt":100,"watchSeconds":10}`),
	}})
	out := e.sync("u_1", syncproto.Request{Protocol: 1, DeviceID: "d2", Changes: []syncproto.Record{
		valRecord(syncproto.DatasetHistory, "m1", 200, `{"id":"m1","title":"B","viewedAt":50,"watchSeconds":30}`),
	}})
	rec := findRecord(out.Records, syncproto.DatasetHistory, "m1")
	if rec == nil {
		t.Fatal("missing merged history record")
	}
	var v map[string]any
	if err := json.Unmarshal(rec.Value, &v); err != nil {
		t.Fatal(err)
	}
	if v["viewedAt"].(float64) != 100 || v["watchSeconds"].(float64) != 30 {
		t.Fatalf("progress not max-merged: %s", rec.Value)
	}
	if v["title"] != "B" || rec.T != 200 {
		t.Fatalf("newer fields/timestamp not used: %s t=%d", rec.Value, rec.T)
	}

	out = e.sync("u_1", syncproto.Request{Protocol: 1, DeviceID: "d1", Changes: []syncproto.Record{
		delRecord(syncproto.DatasetHistory, "m1", 300),
	}})
	out = e.sync("u_1", syncproto.Request{Protocol: 1, DeviceID: "d2", Changes: []syncproto.Record{
		valRecord(syncproto.DatasetHistory, "m1", 250, `{"id":"m1","viewedAt":150,"watchSeconds":50}`),
	}})
	if rec := findRecord(out.Records, syncproto.DatasetHistory, "m1"); rec == nil || !rec.Del {
		t.Fatalf("older live record must not resurrect tombstone, got %+v", rec)
	}

	out = e.sync("u_1", syncproto.Request{Protocol: 1, DeviceID: "d2", Changes: []syncproto.Record{
		valRecord(syncproto.DatasetHistory, "m1", 400, `{"id":"m1","viewedAt":400,"watchSeconds":50}`),
	}})
	if rec := findRecord(out.Records, syncproto.DatasetHistory, "m1"); rec == nil || rec.Del {
		t.Fatalf("newer live record must resurrect, got %+v", rec)
	}
}

func TestSensitiveStoredEncryptedAndReturnedPlain(t *testing.T) {
	e := newTestEnv(t, "")
	secret := `{"api_id":123,"api_hash":"SUPERSECRET"}`
	out := e.sync("u_1", syncproto.Request{Protocol: 1, DeviceID: "d1", Changes: []syncproto.Record{
		encRecord(syncproto.DatasetTelegramCredentials, "default", 10, e.seal("u_1", syncproto.DatasetTelegramCredentials, "default", 10, secret)),
	}})
	rec := findRecord(out.Records, syncproto.DatasetTelegramCredentials, "default")
	if rec == nil || string(rec.Value) != secret || rec.Enc != nil {
		t.Fatalf("response should carry decrypted plaintext only, got %+v", rec)
	}

	raw, err := os.ReadFile(e.store.path("u_1"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("SUPERSECRET")) {
		t.Fatal("plaintext credential leaked to disk")
	}

	pulled := e.sync("u_1", syncproto.Request{Protocol: 1, DeviceID: "d2", Since: 0})
	if rec := findRecord(pulled.Records, syncproto.DatasetTelegramCredentials, "default"); rec == nil || string(rec.Value) != secret {
		t.Fatalf("pull should decrypt credential, got %+v", rec)
	}
}

func TestPersistsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	first := newTestEnv(t, dir)
	first.sync("u_1", syncproto.Request{Protocol: 1, DeviceID: "d1", Changes: []syncproto.Record{
		valRecord(syncproto.DatasetSettings, "k", 5, `"v"`),
	}})

	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := New(store, map[string]*ecdh.PrivateKey{first.kid: first.priv}, []byte(first.proxyKey))
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	e2 := &testEnv{t: t, server: srv, http: ts, store: store, kid: first.kid, priv: first.priv, pub: first.pub, proxyKey: first.proxyKey}
	out := e2.sync("u_1", syncproto.Request{Protocol: 1, DeviceID: "d2", Since: 0})
	if rec := findRecord(out.Records, syncproto.DatasetSettings, "k"); rec == nil || string(rec.Value) != `"v"` {
		t.Fatalf("record lost across restart: %+v", out.Records)
	}
}

func TestStoreQuota(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	err = store.Update("u_1", func(f *userFile) error {
		f.Records["settings"] = make(map[string]*storedRecord, syncproto.MaxUserRecords+1)
		for i := 0; i <= syncproto.MaxUserRecords; i++ {
			k := fmt.Sprintf("k%05d", i)
			f.Records["settings"][k] = &storedRecord{Key: k, T: int64(i + 1), Value: json.RawMessage(`1`)}
		}
		return nil
	})
	if err == nil || !errorsIs(err, ErrTooLarge) {
		t.Fatalf("expected ErrTooLarge, got %v", err)
	}
}

func errorsIs(err, target error) bool {
	for err != nil {
		if err == target {
			return true
		}
		type unwrapper interface{ Unwrap() error }
		u, ok := err.(unwrapper)
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

func TestHealthAndOrigin(t *testing.T) {
	e := newTestEnv(t, "")
	resp, err := http.Get(e.http.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != "ok" {
		t.Fatalf("healthz = %d %q", resp.StatusCode, body)
	}
}
