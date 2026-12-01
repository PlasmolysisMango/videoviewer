package subsync

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultSettings(t *testing.T) {
	s := DefaultSettings()
	if !s.AutoSyncEnabled || s.PrewarmEnabled || s.CacheLimitMB != 512 || s.ASREnabled {
		t.Fatalf("defaults=%+v", s)
	}
}

func TestSettingsNormalizeClampsCacheLimit(t *testing.T) {
	if got := (Settings{CacheLimitMB: 1}).normalized().CacheLimitMB; got != MinCacheLimitMB {
		t.Fatalf("low clamp=%d want %d", got, MinCacheLimitMB)
	}
	if got := (Settings{CacheLimitMB: 99999}).normalized().CacheLimitMB; got != MaxCacheLimitMB {
		t.Fatalf("high clamp=%d want %d", got, MaxCacheLimitMB)
	}
	if got := (Settings{CacheLimitMB: 1024}).normalized().CacheLimitMB; got != 1024 {
		t.Fatalf("valid limit changed to %d", got)
	}
}

func TestSettingsRoundTripAndCorruptFallback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "subsync", "settings.json")
	want := Settings{AutoSyncEnabled: false, PrewarmEnabled: true, CacheLimitMB: 256, ASREnabled: true}
	if err := SaveSettings(path, want); err != nil {
		t.Fatalf("save: %v", err)
	}
	if got := LoadSettings(path); got != want {
		t.Fatalf("load=%+v want %+v", got, want)
	}

	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatalf("corrupt: %v", err)
	}
	if got := LoadSettings(path); got != DefaultSettings() {
		t.Fatalf("corrupt load=%+v want defaults", got)
	}
	if got := LoadSettings(filepath.Join(t.TempDir(), "missing.json")); got != DefaultSettings() {
		t.Fatalf("missing load=%+v want defaults", got)
	}
}
