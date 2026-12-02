package goserver

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"videoviewer/pkg/telegram"
)

// TelegramSubscription 是用户在 app 内订阅的频道；只有订阅后的频道会出现在
// Telegram 首页。Joined 是响应时与当前 dialogs 合并得到的瞬时状态。
type TelegramSubscription struct {
	ID       int64  `json:"id"`
	Username string `json:"username,omitempty"`
	Title    string `json:"title"`
	Kind     string `json:"kind,omitempty"`
	AddedAt  int64  `json:"added_at,omitempty"`
	Joined   bool   `json:"joined"`
}

var tgSubsMu sync.Mutex

func telegramSubscriptionsFile() string {
	dir, err := storageDir()
	if err != nil {
		return "telegram_subscriptions.json"
	}
	return filepath.Join(dir, "telegram_subscriptions.json")
}

func loadTelegramSubscriptions() []TelegramSubscription {
	data, err := os.ReadFile(telegramSubscriptionsFile())
	if err != nil {
		return nil
	}
	var subs []TelegramSubscription
	if json.Unmarshal(data, &subs) != nil {
		return nil
	}
	out := subs[:0]
	for _, sub := range subs {
		if sub.ID > 0 {
			out = append(out, sub)
		}
	}
	return out
}

func saveTelegramSubscriptions(subs []TelegramSubscription) error {
	path := telegramSubscriptionsFile()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(subs, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func listTelegramSubscriptions() []TelegramSubscription {
	tgSubsMu.Lock()
	defer tgSubsMu.Unlock()
	subs := loadTelegramSubscriptions()
	if subs == nil {
		subs = []TelegramSubscription{}
	}
	sort.SliceStable(subs, func(i, j int) bool {
		if subs[i].AddedAt == subs[j].AddedAt {
			return subs[i].ID < subs[j].ID
		}
		return subs[i].AddedAt < subs[j].AddedAt
	})
	return subs
}

// addTelegramSubscription 按频道 ID 幂等 upsert；重复订阅只刷新元数据。
func addTelegramSubscription(sub TelegramSubscription) error {
	if sub.ID <= 0 {
		return fmt.Errorf("telegram subscription id required")
	}
	if sub.Title == "" {
		sub.Title = sub.Username
	}
	tgSubsMu.Lock()
	defer tgSubsMu.Unlock()
	subs := loadTelegramSubscriptions()
	for i, existing := range subs {
		if existing.ID == sub.ID {
			if existing.AddedAt > 0 {
				sub.AddedAt = existing.AddedAt
			}
			subs[i] = sub
			return saveTelegramSubscriptions(subs)
		}
	}
	if sub.AddedAt == 0 {
		sub.AddedAt = time.Now().Unix()
	}
	subs = append(subs, sub)
	return saveTelegramSubscriptions(subs)
}

func removeTelegramSubscription(id int64) error {
	tgSubsMu.Lock()
	defer tgSubsMu.Unlock()
	subs := loadTelegramSubscriptions()
	out := subs[:0]
	for _, sub := range subs {
		if sub.ID != id {
			out = append(out, sub)
		}
	}
	return saveTelegramSubscriptions(out)
}

func subscriptionFromChannel(info telegram.ChannelInfo) TelegramSubscription {
	return TelegramSubscription{
		ID:       info.ID,
		Username: info.Username,
		Title:    info.Title,
		Kind:     info.Kind,
		AddedAt:  time.Now().Unix(),
		Joined:   info.Joined,
	}
}
