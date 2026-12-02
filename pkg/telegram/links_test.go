package telegram

import (
	"errors"
	"testing"
)

func TestParseTelegramLink(t *testing.T) {
	tests := []struct {
		in         string
		kind       LinkKind
		username   string
		channelID  int64
		messageID  int
		inviteHash string
	}{
		{"https://t.me/foo/123", LinkPost, "foo", 0, 123, ""},
		{"t.me/foo/123", LinkPost, "foo", 0, 123, ""},
		{"t.me/foo", LinkChannel, "foo", 0, 0, ""},
		{"https://t.me/s/foo", LinkChannel, "foo", 0, 0, ""},
		{"https://t.me/s/foo/9?single", LinkPost, "foo", 0, 9, ""},
		{"https://t.me/c/1234567890/42", LinkPost, "", 1234567890, 42, ""},
		{"https://t.me/c/1234567890", LinkChannel, "", 1234567890, 0, ""},
		{"https://t.me/+AbCdEf123", LinkInvite, "", 0, 0, "AbCdEf123"},
		{"https://t.me/joinchat/AbCdEf", LinkInvite, "", 0, 0, "AbCdEf"},
		{"tg://resolve?domain=foo&post=7", LinkPost, "foo", 0, 7, ""},
		{"tg://resolve?domain=foo", LinkChannel, "foo", 0, 0, ""},
		{"tg://join?invite=AbCdEf", LinkInvite, "", 0, 0, "AbCdEf"},
		{"@jiso", LinkChannel, "jiso", 0, 0, ""},
		{"JISO", LinkChannel, "JISO", 0, 0, ""},
		{"https://t.me/share/url?url=x", LinkUnsupported, "", 0, 0, ""},
		{"https://example.com/foo/1", LinkUnsupported, "", 0, 0, ""},
		{"not a link", LinkUnsupported, "", 0, 0, ""},
	}
	for _, tt := range tests {
		got, err := ParseTelegramLink(tt.in)
		if err != nil {
			t.Errorf("ParseTelegramLink(%q) error = %v", tt.in, err)
			continue
		}
		if got.Kind != tt.kind || got.Username != tt.username ||
			got.ChannelID != tt.channelID || got.MessageID != tt.messageID ||
			got.InviteHash != tt.inviteHash {
			t.Errorf("ParseTelegramLink(%q) = %+v, want kind=%s user=%q id=%d msg=%d invite=%q",
				tt.in, got, tt.kind, tt.username, tt.channelID, tt.messageID, tt.inviteHash)
		}
	}
}

func TestParseTelegramLinkEmpty(t *testing.T) {
	if _, err := ParseTelegramLink("   "); !errors.Is(err, ErrLinkInvalid) {
		t.Fatalf("empty link error = %v, want ErrLinkInvalid", err)
	}
}

func TestParsedLinkRef(t *testing.T) {
	if got := (ParsedLink{Username: "foo"}).Ref(); got != "foo" {
		t.Fatalf("username ref = %q", got)
	}
	if got := (ParsedLink{ChannelID: 42}).Ref(); got != "42" {
		t.Fatalf("channel id ref = %q", got)
	}
	if got := (ParsedLink{}).Ref(); got != "" {
		t.Fatalf("empty ref = %q", got)
	}
}
