package goserver

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	telegramJoinCooldown      = time.Minute
	defaultTelegramJoinDaily  = 10
	maxTelegramJoinDailyLimit = 50
	minTelegramJoinDailyLimit = 1
)

type telegramJoinState struct {
	Day        string `json:"day,omitempty"`
	Count      int    `json:"count,omitempty"`
	LastJoinAt int64  `json:"last_join_at,omitempty"`
	DailyLimit int    `json:"daily_limit,omitempty"`
	FloodUntil int64  `json:"flood_until,omitempty"`
}

// TelegramJoinQuota 是前端展示的加入配额与冷却状态。
type TelegramJoinQuota struct {
	DailyLimit       int  `json:"daily_limit"`
	UsedToday        int  `json:"used_today"`
	Remaining        int  `json:"remaining"`
	CooldownSeconds  int  `json:"cooldown_seconds,omitempty"`
	FloodWaitSeconds int  `json:"flood_wait_seconds,omitempty"`
	CanJoin          bool `json:"can_join"`
	RetryAfterSecond int  `json:"retry_after_seconds,omitempty"`
	Busy             bool `json:"busy,omitempty"`
}

type telegramJoinBlock struct {
	Code       string
	Message    string
	RetryAfter time.Duration
}

type telegramJoinGate struct {
	mu      sync.Mutex
	path    string
	state   telegramJoinState
	joining bool
}

func telegramJoinFile() string {
	dir, err := storageDir()
	if err != nil {
		return "telegram_join.json"
	}
	return filepath.Join(dir, "telegram_join.json")
}

func newTelegramJoinGate() *telegramJoinGate {
	g := &telegramJoinGate{path: telegramJoinFile()}
	g.load()
	if !validJoinDailyLimit(g.state.DailyLimit) {
		g.state.DailyLimit = defaultTelegramJoinDaily
	}
	return g
}

// joinGate 返回进程内唯一的加入闸门；测试构造的 Server 也会惰性初始化。
func (s *Server) joinGate() *telegramJoinGate {
	s.tgGateMu.Lock()
	defer s.tgGateMu.Unlock()
	if s.tgJoin == nil {
		s.tgJoin = newTelegramJoinGate()
	}
	return s.tgJoin
}

func validJoinDailyLimit(v int) bool {
	return v >= minTelegramJoinDailyLimit && v <= maxTelegramJoinDailyLimit
}

func (g *telegramJoinGate) load() {
	data, err := os.ReadFile(g.path)
	if err != nil {
		return
	}
	if json.Unmarshal(data, &g.state) != nil {
		g.state = telegramJoinState{}
	}
}

func (g *telegramJoinGate) saveLocked() {
	data, err := json.MarshalIndent(g.state, "", "  ")
	if err != nil {
		log.Printf("telegram join: marshal state: %v", err)
		return
	}
	if err := os.MkdirAll(filepath.Dir(g.path), 0o700); err != nil {
		log.Printf("telegram join: create dir: %v", err)
		return
	}
	tmp := g.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		log.Printf("telegram join: write state: %v", err)
		return
	}
	if err := os.Rename(tmp, g.path); err != nil {
		log.Printf("telegram join: rename state: %v", err)
	}
}

func (g *telegramJoinGate) normalizeLocked(now time.Time) {
	if g.state.DailyLimit <= 0 {
		g.state.DailyLimit = defaultTelegramJoinDaily
	}
	day := now.Format("2006-01-02")
	if g.state.Day != day {
		g.state.Day = day
		g.state.Count = 0
	}
	if g.state.FloodUntil > 0 && g.state.FloodUntil <= now.Unix() {
		g.state.FloodUntil = 0
	}
}

func (g *telegramJoinGate) quotaLocked(now time.Time) TelegramJoinQuota {
	g.normalizeLocked(now)
	q := TelegramJoinQuota{
		DailyLimit: g.state.DailyLimit,
		UsedToday:  g.state.Count,
		Remaining:  g.state.DailyLimit - g.state.Count,
	}
	if q.Remaining < 0 {
		q.Remaining = 0
	}
	if g.state.FloodUntil > now.Unix() {
		q.FloodWaitSeconds = int(g.state.FloodUntil - now.Unix())
	}
	if g.state.LastJoinAt > 0 {
		elapsed := now.Sub(time.Unix(g.state.LastJoinAt, 0))
		if elapsed < telegramJoinCooldown {
			q.CooldownSeconds = int((telegramJoinCooldown - elapsed + time.Second - 1) / time.Second)
		}
	}
	q.Busy = g.joining
	q.CanJoin = !q.Busy && q.FloodWaitSeconds == 0 && q.CooldownSeconds == 0 && q.Remaining > 0
	switch {
	case q.FloodWaitSeconds > 0:
		q.RetryAfterSecond = q.FloodWaitSeconds
	case q.CooldownSeconds > 0:
		q.RetryAfterSecond = q.CooldownSeconds
	case q.Remaining <= 0:
		q.RetryAfterSecond = int(secondsUntilTomorrow(now))
	case q.Busy:
		q.RetryAfterSecond = 1
	}
	return q
}

func (g *telegramJoinGate) quota(now time.Time) TelegramJoinQuota {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.quotaLocked(now)
}

func (g *telegramJoinGate) beginJoin(now time.Time) *telegramJoinBlock {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.normalizeLocked(now)
	switch {
	case g.joining:
		return &telegramJoinBlock{
			Code:       "join_busy",
			Message:    "另一个加入请求正在进行，请稍候",
			RetryAfter: time.Second,
		}
	case g.state.FloodUntil > now.Unix():
		wait := time.Duration(g.state.FloodUntil-now.Unix()) * time.Second
		return &telegramJoinBlock{
			Code:       "flood_wait",
			Message:    fmt.Sprintf("Telegram 要求等待 %d 秒后才能再次加入频道", int(wait.Seconds())),
			RetryAfter: wait,
		}
	case g.state.LastJoinAt > 0 && now.Sub(time.Unix(g.state.LastJoinAt, 0)) < telegramJoinCooldown:
		wait := telegramJoinCooldown - now.Sub(time.Unix(g.state.LastJoinAt, 0))
		return &telegramJoinBlock{
			Code:       "join_cooldown",
			Message:    fmt.Sprintf("两次加入频道至少间隔 %d 秒", int(telegramJoinCooldown.Seconds())),
			RetryAfter: wait,
		}
	case g.state.Count >= g.state.DailyLimit:
		return &telegramJoinBlock{
			Code:       "join_daily_limit",
			Message:    fmt.Sprintf("今日加入频道次数已达上限（%d），可在订阅管理中调整", g.state.DailyLimit),
			RetryAfter: time.Duration(secondsUntilTomorrow(now)) * time.Second,
		}
	}
	g.joining = true
	return nil
}

func (g *telegramJoinGate) finishJoin(success bool, floodWait time.Duration, now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.joining = false
	g.normalizeLocked(now)
	if success {
		g.state.Count++
		g.state.LastJoinAt = now.Unix()
	}
	if floodWait > 0 {
		until := now.Add(floodWait).Unix()
		if until > g.state.FloodUntil {
			g.state.FloodUntil = until
		}
	}
	g.saveLocked()
}

func (g *telegramJoinGate) setDailyLimit(limit int, now time.Time) error {
	if !validJoinDailyLimit(limit) {
		return fmt.Errorf("每日上限需在 %d-%d 之间", minTelegramJoinDailyLimit, maxTelegramJoinDailyLimit)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.normalizeLocked(now)
	g.state.DailyLimit = limit
	g.saveLocked()
	return nil
}

func secondsUntilTomorrow(now time.Time) int64 {
	tomorrow := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).AddDate(0, 0, 1)
	s := int64(tomorrow.Sub(now) / time.Second)
	if s < 1 {
		s = 1
	}
	return s
}
