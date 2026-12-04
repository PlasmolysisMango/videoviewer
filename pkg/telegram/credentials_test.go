package telegram

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestRestoreSessionOfflinePreservesProxy(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "telegram"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfgData, _ := json.Marshal(Config{APIID: 1, APIHash: "old", Proxy: "socks5://127.0.0.1:7890"})
	if err := os.WriteFile(filepath.Join(dir, "telegram", "config.json"), cfgData, 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}

	if err := m.RestoreSession(123, "hash", "15550001111", "@chan", []byte("session-bytes")); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	proxy := m.cfg.Proxy
	m.mu.Unlock()
	if proxy != "socks5://127.0.0.1:7890" {
		t.Fatalf("proxy not preserved: %q", proxy)
	}
	if _, err := os.Stat(filepath.Join(dir, "telegram", "session.json")); err != nil {
		t.Fatalf("session file: %v", err)
	}

	creds, at, err := m.CredentialsSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if creds.APIID != 123 || creds.APIHash != "hash" || creds.Phone != "15550001111" || creds.BotUsername != "chan" {
		t.Fatalf("creds = %+v", creds)
	}
	if got, _ := base64.StdEncoding.DecodeString(creds.SessionBase64); string(got) != "session-bytes" {
		t.Fatalf("session = %q", got)
	}
	if at.IsZero() {
		t.Fatal("expected non-zero mtime")
	}

	if err := m.ClearCredentials(); err != nil {
		t.Fatal(err)
	}
	after, _, err := m.CredentialsSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	if after.APIID != 0 || after.SessionBase64 != "" {
		t.Fatalf("credentials not cleared: %+v", after)
	}
	for _, name := range []string{"session.json", "config.json"} {
		if _, err := os.Stat(filepath.Join(dir, "telegram", name)); !os.IsNotExist(err) {
			t.Fatalf("%s should be removed: %v", name, err)
		}
	}
}

func TestRestoreSessionRejectsInvalid(t *testing.T) {
	m, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := m.RestoreSession(0, "hash", "", "", []byte("s")); err == nil {
		t.Fatal("api_id 0 must be rejected")
	}
	if err := m.RestoreSession(1, "", "", "", []byte("s")); err == nil {
		t.Fatal("empty api_hash must be rejected")
	}
	if err := m.RestoreSession(1, "hash", "", "", nil); err == nil {
		t.Fatal("empty session must be rejected")
	}
}
