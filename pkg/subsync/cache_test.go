package subsync

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCacheResultPersists(t *testing.T) {
	dir := t.TempDir()
	c, err := NewCache(dir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	c.PutResult("k1", SyncResult{OffsetMs: 7300, Rate: 1, Confidence: ConfidenceHigh})
	if !c.HasResult("k1") {
		t.Fatal("result missing")
	}
	c2, err := NewCache(dir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := c2.GetResult("k1")
	if !ok || got.OffsetMs != 7300 || got.Confidence != ConfidenceHigh {
		t.Fatalf("got=%+v ok=%v", got, ok)
	}
}

func TestCacheNegativeExpires(t *testing.T) {
	c, err := NewCache(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	c.PutNegative("bad")
	if !c.IsNegative("bad") {
		t.Fatal("fresh negative entry missing")
	}
	c.negative["bad"] = time.Now().Add(-negativeTTL - time.Minute)
	if c.IsNegative("bad") {
		t.Fatal("expired negative entry was not cleared")
	}
}

func TestCacheAudioLRU(t *testing.T) {
	dir := t.TempDir()
	c, err := NewCache(dir, 150)
	if err != nil {
		t.Fatal(err)
	}
	mk := func(name string, size int) string {
		p := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	c.PutResult("k-lru", SyncResult{OffsetMs: 7300, Rate: 1})
	if _, err := c.SaveAudio(mk("a.flac", 100), "audio-a"); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(c.AudioPath("audio-a"), old, old)
	if _, err := c.SaveAudio(mk("b.flac", 100), "audio-b"); err != nil {
		t.Fatal(err)
	}
	if c.HasAudio("audio-a") {
		t.Fatal("least recently used audio should have been evicted")
	}
	if !c.HasAudio("audio-b") {
		t.Fatal("newest audio should remain")
	}
	if !c.HasResult("k-lru") {
		t.Fatal("timing results must survive audio eviction")
	}
	if c.Stats().UsedBytes > 150 {
		t.Fatalf("used=%d exceeds limit", c.Stats().UsedBytes)
	}
}

func TestCacheSetLimitEvicts(t *testing.T) {
	c, err := NewCache(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "a.flac")
	if err := os.WriteFile(src, make([]byte, 200), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SaveAudio(src, "audio"); err != nil {
		t.Fatal(err)
	}
	c.SetLimit(100)
	if c.HasAudio("audio") {
		t.Fatal("audio should be evicted after lowering the limit")
	}
	if c.Stats().LimitBytes != 100 {
		t.Fatalf("limit=%d", c.Stats().LimitBytes)
	}
}

func TestCacheReset(t *testing.T) {
	c, err := NewCache(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	c.PutResult("k", SyncResult{OffsetMs: 1})
	c.PutNegative("n")
	if err := c.Reset(); err != nil {
		t.Fatal(err)
	}
	if c.HasResult("k") || c.IsNegative("n") {
		t.Fatal("reset did not clear entries")
	}
}

func TestCachePermissionsAndAtomicWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "subsync")
	c, err := NewCache(dir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{dir, filepath.Join(dir, "audio"), filepath.Join(dir, "tmp")} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o700 {
			t.Fatalf("%s perm=%o, want 700", p, perm)
		}
	}
	c.PutResult("k", SyncResult{OffsetMs: 1})
	c.PutNegative("n")
	for _, name := range []string{"results.json", "negative.json"} {
		p := filepath.Join(dir, name)
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("%s perm=%o, want 600", p, perm)
		}
		if _, err := os.Stat(p + ".tmp"); !os.IsNotExist(err) {
			t.Fatalf("%s.tmp must be renamed away", p)
		}
	}
	src := filepath.Join(t.TempDir(), "a.flac")
	if err := os.WriteFile(src, make([]byte, 64), 0o600); err != nil {
		t.Fatal(err)
	}
	dst, err := c.SaveAudio(src, "audio")
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("%s perm=%o, want 600", dst, perm)
	}
	if _, err := os.Stat(dst + ".part"); !os.IsNotExist(err) {
		t.Fatalf("%s.part must be renamed away", dst)
	}
}
