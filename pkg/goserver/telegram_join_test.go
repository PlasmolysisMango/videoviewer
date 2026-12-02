package goserver

import (
	"path/filepath"
	"testing"
	"time"
)

func newTestJoinGate(t *testing.T) *telegramJoinGate {
	t.Helper()
	return &telegramJoinGate{path: filepath.Join(t.TempDir(), "telegram_join.json")}
}

func TestTelegramJoinGateCooldownAndDailyLimit(t *testing.T) {
	g := newTestJoinGate(t)
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.Local)

	if block := g.beginJoin(now); block != nil {
		t.Fatalf("first join blocked: %+v", block)
	}
	g.finishJoin(true, 0, now)

	q := g.quota(now.Add(10 * time.Second))
	if q.CanJoin || q.CooldownSeconds != 50 || q.UsedToday != 1 {
		t.Fatalf("quota after join = %+v", q)
	}
	if block := g.beginJoin(now.Add(10 * time.Second)); block == nil || block.Code != "join_cooldown" {
		t.Fatalf("cooldown block = %+v", block)
	}

	if block := g.beginJoin(now.Add(61 * time.Second)); block != nil {
		t.Fatalf("join after cooldown blocked: %+v", block)
	}
	g.finishJoin(false, 0, now.Add(61*time.Second))

	if err := g.setDailyLimit(1, now.Add(61*time.Second)); err != nil {
		t.Fatal(err)
	}
	if block := g.beginJoin(now.Add(62 * time.Second)); block == nil || block.Code != "join_daily_limit" {
		t.Fatalf("daily limit block = %+v", block)
	}
}

func TestTelegramJoinGateFlood(t *testing.T) {
	g := newTestJoinGate(t)
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.Local)
	g.finishJoin(false, 2*time.Minute, now)

	q := g.quota(now.Add(30 * time.Second))
	if q.CanJoin || q.FloodWaitSeconds != 90 {
		t.Fatalf("flood quota = %+v", q)
	}
	block := g.beginJoin(now.Add(30 * time.Second))
	if block == nil || block.Code != "flood_wait" || block.RetryAfter != 90*time.Second {
		t.Fatalf("flood block = %+v", block)
	}
}

func TestTelegramJoinGateDailyReset(t *testing.T) {
	g := newTestJoinGate(t)
	now := time.Date(2026, 12, 2, 23, 59, 0, 0, time.Local)
	if block := g.beginJoin(now); block != nil {
		t.Fatalf("join blocked: %+v", block)
	}
	g.finishJoin(true, 0, now)

	q := g.quota(now.Add(2 * time.Minute))
	if q.UsedToday != 0 || q.Remaining != defaultTelegramJoinDaily || !q.CanJoin {
		t.Fatalf("quota after midnight = %+v", q)
	}
}

func TestTelegramJoinGateBusy(t *testing.T) {
	g := newTestJoinGate(t)
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.Local)
	if block := g.beginJoin(now); block != nil {
		t.Fatalf("join blocked: %+v", block)
	}
	if block := g.beginJoin(now); block == nil || block.Code != "join_busy" {
		t.Fatalf("busy block = %+v", block)
	}
	g.finishJoin(false, 0, now)
	if q := g.quota(now); q.Busy || !q.CanJoin {
		t.Fatalf("quota after finish = %+v", q)
	}
}

func TestTelegramJoinGatePersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "telegram_join.json")
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.Local)
	g := &telegramJoinGate{path: path}
	if err := g.setDailyLimit(5, now); err != nil {
		t.Fatal(err)
	}
	if block := g.beginJoin(now); block != nil {
		t.Fatalf("join blocked: %+v", block)
	}
	g.finishJoin(true, 0, now)

	reloaded := &telegramJoinGate{path: path}
	reloaded.load()
	q := reloaded.quota(now.Add(10 * time.Second))
	if q.DailyLimit != 5 || q.UsedToday != 1 || q.CooldownSeconds != 50 {
		t.Fatalf("reloaded quota = %+v", q)
	}
}

func TestTelegramJoinGateLimitValidation(t *testing.T) {
	g := newTestJoinGate(t)
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.Local)
	for _, limit := range []int{0, -1, 51} {
		if err := g.setDailyLimit(limit, now); err == nil {
			t.Fatalf("daily limit %d should be rejected", limit)
		}
	}
	for _, limit := range []int{1, 10, 50} {
		if err := g.setDailyLimit(limit, now); err != nil {
			t.Fatalf("daily limit %d rejected: %v", limit, err)
		}
	}
}
