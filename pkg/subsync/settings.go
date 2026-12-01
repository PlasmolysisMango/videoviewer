package subsync

import (
	"encoding/json"
	"os"
	"path/filepath"
)

const (
	DefaultCacheLimitMB = 512
	MinCacheLimitMB     = 128
	MaxCacheLimitMB     = 4096
)

// Settings is the persisted subsync configuration. Defaults favour a quiet
// foreground experience: on-demand sync is enabled, background prewarm is not.
type Settings struct {
	AutoSyncEnabled bool `json:"auto_sync_enabled"`
	PrewarmEnabled  bool `json:"prewarm_enabled"`
	CacheLimitMB    int  `json:"cache_limit_mb"`
	ASREnabled      bool `json:"asr_enabled"`
}

func DefaultSettings() Settings {
	return Settings{
		AutoSyncEnabled: true,
		PrewarmEnabled:  false,
		CacheLimitMB:    DefaultCacheLimitMB,
		ASREnabled:      false,
	}
}

func (s Settings) normalized() Settings {
	if s.CacheLimitMB < MinCacheLimitMB {
		s.CacheLimitMB = MinCacheLimitMB
	}
	if s.CacheLimitMB > MaxCacheLimitMB {
		s.CacheLimitMB = MaxCacheLimitMB
	}
	return s
}

// LoadSettings reads settings.json, returning defaults when the file is absent
// or unreadable. A corrupt file is ignored rather than blocking startup.
func LoadSettings(path string) Settings {
	def := DefaultSettings()
	raw, err := os.ReadFile(path)
	if err != nil {
		return def
	}
	var s Settings
	if json.Unmarshal(raw, &s) != nil {
		return def
	}
	return s.normalized()
}

// SaveSettings atomically persists settings with owner-only permissions.
func SaveSettings(path string, s Settings) error {
	s = s.normalized()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
