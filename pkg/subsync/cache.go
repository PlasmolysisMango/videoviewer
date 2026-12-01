package subsync

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

const negativeTTL = 24 * time.Hour

type cacheEntry struct {
	Result SyncResult `json:"result"`
	At     time.Time  `json:"at"`
}

// Cache stores timing results by timing key and extracted audio by an
// audio-specific key. Result entries are tiny and kept; audio is evicted LRU
// under the configured byte limit.
type Cache struct {
	dir string

	mu       sync.Mutex
	limit    int64
	results  map[string]cacheEntry
	negative map[string]time.Time
	audio    map[string]int64
	used     int64
}

func NewCache(dir string, limitBytes int64) (*Cache, error) {
	c := &Cache{
		dir:      dir,
		limit:    limitBytes,
		results:  map[string]cacheEntry{},
		negative: map[string]time.Time{},
		audio:    map[string]int64{},
	}
	if err := os.MkdirAll(filepath.Join(dir, "audio"), 0o700); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dir, "tmp"), 0o700); err != nil {
		return nil, err
	}
	c.load()
	c.EnforceLimit()
	return c, nil
}

func (c *Cache) load() {
	if raw, err := os.ReadFile(filepath.Join(c.dir, "results.json")); err == nil {
		_ = json.Unmarshal(raw, &c.results)
	}
	if raw, err := os.ReadFile(filepath.Join(c.dir, "negative.json")); err == nil {
		_ = json.Unmarshal(raw, &c.negative)
	}
	now := time.Now()
	for k, at := range c.negative {
		if now.Sub(at) > negativeTTL {
			delete(c.negative, k)
		}
	}
	entries, err := os.ReadDir(filepath.Join(c.dir, "audio"))
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		c.audio[e.Name()] = info.Size()
		c.used += info.Size()
	}
}

func (c *Cache) saveResultsLocked() {
	c.writeJSON("results.json", c.results)
}

func (c *Cache) saveNegativeLocked() {
	c.writeJSON("negative.json", c.negative)
}

func (c *Cache) writeJSON(name string, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		return
	}
	path := filepath.Join(c.dir, name)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

func (c *Cache) GetResult(key string) (SyncResult, bool) {
	if key == "" {
		return SyncResult{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	ent, ok := c.results[key]
	return ent.Result, ok
}

func (c *Cache) HasResult(key string) bool {
	_, ok := c.GetResult(key)
	return ok
}

func (c *Cache) PutResult(key string, result SyncResult) {
	if key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.results[key] = cacheEntry{Result: result, At: time.Now()}
	delete(c.negative, key)
	c.saveResultsLocked()
	c.saveNegativeLocked()
}

func (c *Cache) IsNegative(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	at, ok := c.negative[key]
	if !ok {
		return false
	}
	if time.Since(at) > negativeTTL {
		delete(c.negative, key)
		c.saveNegativeLocked()
		return false
	}
	return true
}

func (c *Cache) PutNegative(key string) {
	if key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.negative[key] = time.Now()
	c.saveNegativeLocked()
}

func (c *Cache) ClearNegative(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.negative, key)
	c.saveNegativeLocked()
}

func audioFilename(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:]) + ".flac"
}

func (c *Cache) AudioPath(key string) string {
	return filepath.Join(c.dir, "audio", audioFilename(key))
}

func (c *Cache) HasAudio(key string) bool {
	if key == "" {
		return false
	}
	info, err := os.Stat(c.AudioPath(key))
	return err == nil && info.Size() > 0
}

// TouchAudio marks an audio entry as recently used for LRU eviction and
// returns its path.
func (c *Cache) TouchAudio(key string) string {
	path := c.AudioPath(key)
	now := time.Now()
	_ = os.Chtimes(path, now, now)
	return path
}

// SaveAudio moves (or copies) a freshly extracted FLAC into the cache.
func (c *Cache) SaveAudio(src, key string) (string, error) {
	dst := c.AudioPath(key)
	tmp := dst + ".part"
	if err := copyFile(src, tmp); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	info, err := os.Stat(dst)
	if err == nil {
		c.mu.Lock()
		name := filepath.Base(dst)
		c.used -= c.audio[name]
		c.audio[name] = info.Size()
		c.used += info.Size()
		c.mu.Unlock()
	}
	c.EnforceLimit()
	return dst, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}

func (c *Cache) SetLimit(limitBytes int64) {
	if limitBytes < 0 {
		limitBytes = 0
	}
	c.mu.Lock()
	c.limit = limitBytes
	c.mu.Unlock()
	c.EnforceLimit()
}

func (c *Cache) Limit() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.limit
}

type audioStat struct {
	name string
	size int64
	mod  time.Time
}

// EnforceLimit evicts least-recently-used audio files until the byte budget is
// satisfied. Timing results are deliberately retained: they are small and
// remain useful even when the audio sample is gone.
func (c *Cache) EnforceLimit() {
	c.mu.Lock()
	limit := c.limit
	names := make([]string, 0, len(c.audio))
	for name := range c.audio {
		names = append(names, name)
	}
	c.mu.Unlock()

	dir := filepath.Join(c.dir, "audio")
	stats := make([]audioStat, 0, len(names))
	var total int64
	for _, name := range names {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		stats = append(stats, audioStat{name: name, size: info.Size(), mod: info.ModTime()})
		total += info.Size()
	}
	if total <= limit {
		c.mu.Lock()
		c.used = total
		c.mu.Unlock()
		return
	}
	sort.Slice(stats, func(i, j int) bool { return stats[i].mod.Before(stats[j].mod) })
	for _, st := range stats {
		if total <= limit {
			break
		}
		_ = os.Remove(filepath.Join(dir, st.name))
		total -= st.size
		c.mu.Lock()
		delete(c.audio, st.name)
		c.mu.Unlock()
	}
	c.mu.Lock()
	c.used = total
	c.mu.Unlock()
}

type CacheStats struct {
	UsedBytes  int64 `json:"used_bytes"`
	LimitBytes int64 `json:"limit_bytes"`
	Entries    int   `json:"entries"`
}

func (c *Cache) Stats() CacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return CacheStats{UsedBytes: c.used, LimitBytes: c.limit, Entries: len(c.results)}
}

// Reset is used by tests and by a future "clear cache" action.
func (c *Cache) Reset() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := os.RemoveAll(filepath.Join(c.dir, "audio")); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(c.dir, "audio"), 0o700); err != nil {
		return err
	}
	c.results = map[string]cacheEntry{}
	c.negative = map[string]time.Time{}
	c.audio = map[string]int64{}
	c.used = 0
	c.saveResultsLocked()
	c.saveNegativeLocked()
	return nil
}

var errCacheDir = errors.New("subsync: cache directory unavailable")

func (c *Cache) Dir() string {
	if c == nil || c.dir == "" {
		return ""
	}
	return c.dir
}
