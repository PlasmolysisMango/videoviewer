package telegram

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/gotd/contrib/middleware/floodwait"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

const (
	peerTTL  = 30 * time.Minute
	maxPeers = 512
)

type peerEntry struct {
	ch *tg.Channel
	at time.Time
}

// ChannelInfo 是频道详情/订阅页使用的频道摘要。
type ChannelInfo struct {
	ID           int64  `json:"id"`
	Title        string `json:"title"`
	Username     string `json:"username,omitempty"`
	Kind         string `json:"kind,omitempty"`
	Joined       bool   `json:"joined"`
	Participants int    `json:"participants,omitempty"`
}

// PostDetail 是帖子链接解析出的消息与主媒体。
type PostDetail struct {
	MessageID int    `json:"message_id"`
	Date      int    `json:"date,omitempty"`
	Caption   string `json:"caption,omitempty"`
	Media     *Media `json:"media,omitempty"`
}

// LinkDetail 是 /api/telegram/link 的响应。
type LinkDetail struct {
	Kind         LinkKind     `json:"kind"`
	URL          string       `json:"url"`
	Channel      *ChannelInfo `json:"channel,omitempty"`
	Post         *PostDetail  `json:"post,omitempty"`
	Preview      []Media      `json:"preview,omitempty"`
	PreviewError string       `json:"preview_error,omitempty"`
	Message      string       `json:"message,omitempty"`
}

func (m *Manager) clearPeers() {
	m.peerMu.Lock()
	m.peers = make(map[string]peerEntry)
	m.peerMu.Unlock()
}

func peerKeys(ch *tg.Channel) []string {
	keys := []string{"id:" + strconv.FormatInt(ch.ID, 10)}
	if name, ok := ch.GetUsername(); ok && name != "" {
		keys = append(keys, "user:"+strings.ToLower(name))
	}
	if names, ok := ch.GetUsernames(); ok {
		for _, u := range names {
			if u.Username != "" {
				keys = append(keys, "user:"+strings.ToLower(u.Username))
			}
		}
	}
	return keys
}

func hasChannelUsername(ch *tg.Channel, name string) bool {
	if u, ok := ch.GetUsername(); ok && strings.EqualFold(u, name) {
		return true
	}
	if names, ok := ch.GetUsernames(); ok {
		for _, u := range names {
			if strings.EqualFold(u.Username, name) {
				return true
			}
		}
	}
	return false
}

func (m *Manager) peerByKey(key string) *tg.Channel {
	m.peerMu.Lock()
	defer m.peerMu.Unlock()
	e, ok := m.peers[key]
	if !ok {
		return nil
	}
	if time.Since(e.at) > peerTTL {
		delete(m.peers, key)
		return nil
	}
	return e.ch
}

func (m *Manager) putPeer(ch *tg.Channel) {
	if ch == nil {
		return
	}
	m.peerMu.Lock()
	defer m.peerMu.Unlock()
	if m.peers == nil {
		m.peers = make(map[string]peerEntry)
	}
	now := time.Now()
	if len(m.peers) >= maxPeers {
		for k, v := range m.peers {
			if now.Sub(v.at) > peerTTL {
				delete(m.peers, k)
			}
		}
		for k := range m.peers {
			if len(m.peers) < maxPeers {
				break
			}
			delete(m.peers, k)
		}
	}
	for _, key := range peerKeys(ch) {
		m.peers[key] = peerEntry{ch: ch, at: now}
	}
}

func channelInfoFromTG(ch *tg.Channel) ChannelInfo {
	info := ChannelInfo{
		ID:     ch.ID,
		Title:  ch.Title,
		Kind:   channelKind(ch),
		Joined: !ch.Left,
	}
	if name, ok := ch.GetUsername(); ok {
		info.Username = name
	}
	if n, ok := ch.GetParticipantsCount(); ok {
		info.Participants = n
	}
	return info
}

// friendlyChannelError 把频道/消息相关 RPC 错误映射为可展示的结果。
func friendlyChannelError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case tgerr.Is(err, "USERNAME_NOT_OCCUPIED"),
		tgerr.Is(err, "USERNAME_INVALID"),
		tgerr.Is(err, "USERNAME_PURCHASE_AVAILABLE"):
		return ErrChannelNotFound
	case tgerr.Is(err, "CHANNEL_PRIVATE"),
		tgerr.Is(err, "CHANNEL_INVALID"),
		tgerr.Is(err, "CHANNEL_PUBLIC_GROUP_NA"),
		tgerr.Is(err, "CHAT_FORBIDDEN"):
		return ErrChannelPrivate
	case tgerr.Is(err, "MSG_ID_INVALID"),
		tgerr.Is(err, "MESSAGE_ID_INVALID"):
		return ErrPostNotFound
	}
	return friendlyError(err)
}

// ResolveChannel 把用户名或内部频道 ID 解析成带 access_hash 的频道。
// 用户名结果缓存 30 分钟，避免反复 contacts.resolveUsername 触发风控。
func (m *Manager) ResolveChannel(ctx context.Context, ref string) (*tg.Channel, error) {
	ref = strings.TrimSpace(strings.TrimPrefix(ref, "@"))
	if ref == "" {
		return nil, ErrLinkInvalid
	}

	if id, err := strconv.ParseInt(ref, 10, 64); err == nil && id > 0 {
		if ch := m.peerByKey("id:" + strconv.FormatInt(id, 10)); ch != nil {
			return ch, nil
		}
		m.mu.Lock()
		ch := m.channels[id]
		at := m.channelsAt
		m.mu.Unlock()
		if ch != nil && time.Since(at) <= channelsTTL {
			m.putPeer(ch)
			return ch, nil
		}
		api, err := m.apiClient()
		if err != nil {
			return nil, err
		}
		if err := m.loadChannels(ctx, api); err != nil {
			return nil, err
		}
		m.mu.Lock()
		ch = m.channels[id]
		m.mu.Unlock()
		if ch == nil {
			return nil, ErrChannelNotJoined
		}
		m.putPeer(ch)
		return ch, nil
	}

	if ch := m.peerByKey("user:" + strings.ToLower(ref)); ch != nil {
		return ch, nil
	}
	m.mu.Lock()
	for _, ch := range m.channels {
		if hasChannelUsername(ch, ref) {
			m.mu.Unlock()
			m.putPeer(ch)
			return ch, nil
		}
	}
	m.mu.Unlock()

	api, err := m.apiClient()
	if err != nil {
		return nil, err
	}
	res, err := api.ContactsResolveUsername(ctx, &tg.ContactsResolveUsernameRequest{Username: ref})
	if err != nil {
		return nil, friendlyChannelError(err)
	}
	for _, c := range res.Chats {
		if ch, ok := c.(*tg.Channel); ok && hasChannelUsername(ch, ref) {
			m.putPeer(ch)
			return ch, nil
		}
	}
	// 收藏用户名可能不在 Username 字段，但 Telegram 已按用户名返回了频道。
	for _, c := range res.Chats {
		if ch, ok := c.(*tg.Channel); ok {
			m.putPeer(ch)
			return ch, nil
		}
	}
	return nil, ErrChannelNotFound
}

// Channel 返回频道摘要（不解锁成员关系）。
func (m *Manager) Channel(ctx context.Context, ref string) (ChannelInfo, error) {
	ch, err := m.ResolveChannel(ctx, ref)
	if err != nil {
		return ChannelInfo{}, err
	}
	return channelInfoFromTG(ch), nil
}

// ResolveLink 解析 t.me / tg:// 链接；帖子会附带媒体，频道会附带最近媒体预览。
func (m *Manager) ResolveLink(ctx context.Context, raw string) (*LinkDetail, error) {
	parsed, err := ParseTelegramLink(raw)
	if err != nil {
		return nil, err
	}
	detail := &LinkDetail{Kind: parsed.Kind, URL: parsed.Raw}
	switch parsed.Kind {
	case LinkInvite:
		detail.Message = "该链接是频道邀请链接，请复制到 Telegram 中打开并加入。"
		return detail, nil
	case LinkChannel, LinkPost:
	default:
		detail.Kind = LinkUnsupported
		detail.Message = "暂不支持直接打开该链接，可复制后在 Telegram 中打开。"
		return detail, nil
	}

	ch, err := m.ResolveChannel(ctx, parsed.Ref())
	if err != nil {
		if errors.Is(err, ErrChannelPrivate) || errors.Is(err, ErrChannelNotJoined) {
			detail.Kind = LinkUnsupported
			detail.Message = "无法直接访问该私密频道链接，请复制后在 Telegram 中打开。"
			return detail, nil
		}
		return nil, err
	}
	info := channelInfoFromTG(ch)
	detail.Channel = &info

	api, err := m.apiClient()
	if err != nil {
		return nil, err
	}
	if parsed.Kind == LinkChannel {
		items, _, perr := m.mediaForChannel(ctx, api, ch, 0, 12)
		if perr != nil {
			detail.PreviewError = perr.Error()
		} else {
			detail.Preview = items
		}
		return detail, nil
	}

	msg, err := fetchMessage(ctx, api, ch, parsed.MessageID)
	if err != nil {
		detail.PreviewError = friendlyChannelError(err).Error()
		return detail, nil
	}
	post := &PostDetail{MessageID: msg.ID, Date: msg.Date, Caption: truncateTitle(msg.Message)}
	if item, ok := m.mediaFromMessage(ch, msg); ok {
		post.Media = &item
	} else {
		detail.PreviewError = ErrNoMedia.Error()
	}
	detail.Post = post
	return detail, nil
}

// JoinChannel 加入公开频道。遇到 FLOOD_WAIT 立即返回，不自动重试/等待。
func (m *Manager) JoinChannel(ctx context.Context, ref string) (ChannelInfo, error) {
	api, err := m.apiClient()
	if err != nil {
		return ChannelInfo{}, err
	}
	ch, err := m.ResolveChannel(ctx, ref)
	if err != nil {
		return ChannelInfo{}, err
	}

	jctx := floodwait.WithPolicy(ctx, floodwait.Policy{NoRetry: true})
	if _, err := api.ChannelsJoinChannel(jctx, ch.AsInput()); err != nil {
		switch {
		case tgerr.Is(err, "USER_ALREADY_PARTICIPANT"):
			// 已经加入：视为成功，继续更新本地缓存。
		case tgerr.Is(err, "INVITE_REQUEST_SENT"):
			return ChannelInfo{}, ErrJoinApproval
		case tgerr.Is(err, "CHANNELS_TOO_MUCH"):
			return ChannelInfo{}, ErrJoinLimit
		default:
			return ChannelInfo{}, friendlyChannelError(err)
		}
	}

	joined := *ch
	joined.SetLeft(false)
	m.putPeer(&joined)
	m.mu.Lock()
	m.channels = nil
	m.channelOrder = nil
	m.channelsAt = time.Time{}
	m.mu.Unlock()
	return channelInfoFromTG(&joined), nil
}
