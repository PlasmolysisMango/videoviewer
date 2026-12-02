package telegram

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// LinkKind 是 t.me / tg:// 链接解析后的类型。
type LinkKind string

const (
	LinkPost        LinkKind = "post"
	LinkChannel     LinkKind = "channel"
	LinkInvite      LinkKind = "invite"
	LinkUnsupported LinkKind = "unsupported"
)

// ParsedLink 是 Telegram 链接的结构化结果。
type ParsedLink struct {
	Raw        string   `json:"raw"`
	Kind       LinkKind `json:"kind"`
	Username   string   `json:"username,omitempty"`
	ChannelID  int64    `json:"channel_id,omitempty"`
	MessageID  int      `json:"message_id,omitempty"`
	InviteHash string   `json:"invite_hash,omitempty"`
}

// Ref 返回可用于解析频道的引用（用户名或内部频道 ID）。
func (p ParsedLink) Ref() string {
	if p.Username != "" {
		return p.Username
	}
	if p.ChannelID > 0 {
		return strconv.FormatInt(p.ChannelID, 10)
	}
	return ""
}

// ParseTelegramLink 解析公开的 t.me / tg:// 链接。无法识别但格式合法的
// 链接返回 LinkUnsupported 而不是错误，便于前端展示“复制到 Telegram 打开”。
func ParseTelegramLink(raw string) (ParsedLink, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ParsedLink{}, fmt.Errorf("%w：链接为空", ErrLinkInvalid)
	}
	p := ParsedLink{Raw: raw, Kind: LinkUnsupported}

	normalized := raw
	if strings.HasPrefix(normalized, "@") {
		normalized = "https://t.me/" + normalized[1:]
	} else if !strings.Contains(normalized, "://") {
		trimmed := strings.TrimPrefix(strings.TrimPrefix(normalized, "www."), "WWW.")
		lower := strings.ToLower(trimmed)
		switch {
		case strings.HasPrefix(lower, "t.me/"),
			strings.HasPrefix(lower, "telegram.me/"),
			strings.HasPrefix(lower, "telegram.dog/"):
			normalized = "https://" + trimmed
		case isTelegramUsername(trimmed):
			normalized = "https://t.me/" + trimmed
		default:
			return p, nil
		}
	}

	u, err := url.Parse(normalized)
	if err != nil {
		return p, nil
	}
	switch strings.ToLower(u.Scheme) {
	case "tg":
		return parseTGScheme(u, p), nil
	case "http", "https":
	default:
		return p, nil
	}

	host := strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
	switch host {
	case "t.me", "telegram.me", "telegram.dog":
	default:
		return p, nil
	}
	return parseTelegramPath(u, p), nil
}

func parseTGScheme(u *url.URL, p ParsedLink) ParsedLink {
	q := u.Query()
	switch strings.ToLower(u.Host) {
	case "resolve":
		p.Username = strings.TrimPrefix(strings.TrimSpace(q.Get("domain")), "@")
		if !isTelegramUsername(p.Username) {
			return p
		}
		if id, ok := positiveInt(q.Get("post")); ok {
			p.Kind = LinkPost
			p.MessageID = id
			return p
		}
		p.Kind = LinkChannel
	case "join":
		hash := strings.TrimSpace(q.Get("invite"))
		if hash == "" {
			return p
		}
		p.Kind = LinkInvite
		p.InviteHash = hash
	}
	return p
}

func parseTelegramPath(u *url.URL, p ParsedLink) ParsedLink {
	segments := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(segments) == 0 || segments[0] == "" {
		return p
	}
	if segments[0] == "s" {
		segments = segments[1:]
	}
	if len(segments) == 0 {
		return p
	}
	first := segments[0]

	if first == "c" {
		// t.me/c/<internal_channel_id>[/<message_id>]
		if len(segments) < 2 {
			return p
		}
		id, err := strconv.ParseInt(segments[1], 10, 64)
		if err != nil || id <= 0 {
			return p
		}
		p.ChannelID = id
		if len(segments) >= 3 {
			if msg, ok := positiveInt(segments[2]); ok {
				p.Kind = LinkPost
				p.MessageID = msg
				return p
			}
		}
		p.Kind = LinkChannel
		return p
	}

	if first == "joinchat" && len(segments) >= 2 {
		p.Kind = LinkInvite
		p.InviteHash = segments[1]
		return p
	}
	if strings.HasPrefix(first, "+") && len(first) > 1 {
		p.Kind = LinkInvite
		p.InviteHash = strings.TrimPrefix(first, "+")
		return p
	}
	if reservedTelegramPaths[strings.ToLower(first)] {
		return p
	}
	if !isTelegramUsername(first) {
		return p
	}
	p.Username = first
	if len(segments) >= 2 {
		if msg, ok := positiveInt(segments[1]); ok {
			p.Kind = LinkPost
			p.MessageID = msg
			return p
		}
	}
	if id, ok := positiveInt(u.Query().Get("post")); ok {
		p.Kind = LinkPost
		p.MessageID = id
		return p
	}
	p.Kind = LinkChannel
	return p
}

func positiveInt(raw string) (int, bool) {
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}

// reservedTelegramPaths 是 t.me 的功能路径，不是频道用户名。
var reservedTelegramPaths = map[string]bool{
	"addemoji": true, "addlist": true, "addstickers": true, "addtheme": true,
	"about": true, "apps": true, "bg": true, "blog": true, "boost": true,
	"c": true, "confirmphone": true, "contact": true, "dl": true, "ev": true,
	"faq": true, "fragment": true, "giftcode": true, "gifts": true, "help": true,
	"im": true, "invoice": true, "iv": true, "joinchat": true, "k": true,
	"login": true, "media": true, "newchannel": true, "newgroup": true,
	"nft": true, "premium": true, "privacy": true, "proxy": true, "s": true,
	"setlanguage": true, "settings": true, "share": true, "socks": true,
	"stars": true, "telegram": true, "telegrambeta": true, "terms": true,
	"username": true, "usernames": true, "wallet": true, "z": true,
}

// isTelegramUsername 接受公开用户名（3-32 位，字母开头）。收藏用户名允许
// 4 位，因此下限取 3。
func isTelegramUsername(name string) bool {
	if len(name) < 3 || len(name) > 32 {
		return false
	}
	for i, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		case i > 0 && (r >= '0' && r <= '9' || r == '_'):
		default:
			return false
		}
	}
	return true
}
