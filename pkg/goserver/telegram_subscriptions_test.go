package goserver

import (
	"os"
	"testing"
)

func withTempDataDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	dataDirMu.Lock()
	prev := dataDir
	dataDir = dir
	dataDirMu.Unlock()
	t.Cleanup(func() {
		dataDirMu.Lock()
		dataDir = prev
		dataDirMu.Unlock()
	})
	return dir
}

func TestTelegramSubscriptionStoreUpsertAndRemove(t *testing.T) {
	withTempDataDir(t)

	if err := addTelegramSubscription(TelegramSubscription{ID: 101, Username: "aaa", Title: "A"}); err != nil {
		t.Fatal(err)
	}
	if err := addTelegramSubscription(TelegramSubscription{ID: 102, Username: "bbb", Title: "B"}); err != nil {
		t.Fatal(err)
	}
	subs := listTelegramSubscriptions()
	if len(subs) != 2 || subs[0].ID != 101 || subs[1].ID != 102 {
		t.Fatalf("subs = %+v", subs)
	}
	addedAt := subs[0].AddedAt

	if err := addTelegramSubscription(TelegramSubscription{ID: 101, Username: "aaa2", Title: "A2"}); err != nil {
		t.Fatal(err)
	}
	subs = listTelegramSubscriptions()
	if len(subs) != 2 || subs[0].Title != "A2" || subs[0].Username != "aaa2" || subs[0].AddedAt != addedAt {
		t.Fatalf("upsert result = %+v", subs)
	}

	if err := removeTelegramSubscription(101); err != nil {
		t.Fatal(err)
	}
	subs = listTelegramSubscriptions()
	if len(subs) != 1 || subs[0].ID != 102 {
		t.Fatalf("after remove = %+v", subs)
	}
}

func TestTelegramSubscriptionStoreRejectsEmptyID(t *testing.T) {
	withTempDataDir(t)
	if err := addTelegramSubscription(TelegramSubscription{Title: "x"}); err == nil {
		t.Fatal("expected error for missing id")
	}
}

func TestTelegramSubscriptionStoreCorruptFile(t *testing.T) {
	withTempDataDir(t)
	if err := os.WriteFile(telegramSubscriptionsFile(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if subs := listTelegramSubscriptions(); len(subs) != 0 {
		t.Fatalf("corrupt file should degrade to empty, got %+v", subs)
	}
	if err := addTelegramSubscription(TelegramSubscription{ID: 7, Title: "Seven"}); err != nil {
		t.Fatal(err)
	}
	subs := listTelegramSubscriptions()
	if len(subs) != 1 || subs[0].ID != 7 || subs[0].Title != "Seven" {
		t.Fatalf("after repair = %+v", subs)
	}
}
