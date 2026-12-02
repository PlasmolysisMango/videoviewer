package telegram

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gotd/td/tg"
)

const (
	channelsTTL  = 10 * time.Minute
	dialogPage   = 100
	maxDialogPgs = 20

	mediaPageTTL = 3 * time.Minute
	mediaPageMax = 128

	// 一页消息可能全是文字；最多再向后扫几页找媒体，避免前端误判“无媒体”。
	mediaScanPages = 3
)

type mediaPageKey struct {
	channelID int64
	offsetID  int
	limit     int
	query     string
}

type mediaPageEntry struct {
	items []Media
	next  int
	at    time.Time
}

// Channels 列出账号已加入的频道/超级群组。
func (m *Manager) Channels(ctx context.Context) ([]Channel, error) {
	api, err := m.apiClient()
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	chans := m.channels
	order := append([]int64(nil), m.channelOrder...)
	at := m.channelsAt
	m.mu.Unlock()

	if chans == nil || time.Since(at) > channelsTTL {
		if err := m.loadChannels(ctx, api); err != nil {
			return nil, err
		}
		m.mu.Lock()
		chans = m.channels
		order = append([]int64(nil), m.channelOrder...)
		m.mu.Unlock()
	}

	out := make([]Channel, 0, len(order))
	for _, id := range order {
		ch := chans[id]
		if ch == nil {
			continue
		}
		item := Channel{ID: ch.ID, Title: ch.Title}
		if name, ok := ch.GetUsername(); ok {
			item.Username = name
		}
		switch {
		case ch.Broadcast:
			item.Kind = "channel"
		case ch.Megagroup:
			item.Kind = "supergroup"
		default:
			item.Kind = "group"
		}
		out = append(out, item)
	}
	return out, nil
}

func channelKind(ch *tg.Channel) string {
	switch {
	case ch.Broadcast:
		return "channel"
	case ch.Megagroup:
		return "supergroup"
	default:
		return "group"
	}
}

func (m *Manager) loadChannels(ctx context.Context, api *tg.Client) error {
	req := &tg.MessagesGetDialogsRequest{
		OffsetPeer: &tg.InputPeerEmpty{},
		Limit:      dialogPage,
		Hash:       0,
	}
	seen := make(map[int64]bool)
	order := make([]int64, 0, 32)
	cache := make(map[int64]*tg.Channel)
	lastKey := ""

	for page := 0; page < maxDialogPgs; page++ {
		res, err := api.MessagesGetDialogs(ctx, req)
		if err != nil {
			return friendlyError(err)
		}
		var (
			dialogs []tg.DialogClass
			chats   []tg.ChatClass
			users   []tg.UserClass
			msgs    []tg.MessageClass
		)
		switch v := res.(type) {
		case *tg.MessagesDialogs:
			dialogs, chats, users, msgs = v.Dialogs, v.Chats, v.Users, v.Messages
		case *tg.MessagesDialogsSlice:
			dialogs, chats, users, msgs = v.Dialogs, v.Chats, v.Users, v.Messages
		default:
			dialogs = nil
		}
		if len(dialogs) == 0 {
			break
		}
		byID := make(map[int64]*tg.Channel, len(chats))
		for _, c := range chats {
			if ch, ok := c.(*tg.Channel); ok {
				byID[ch.ID] = ch
			}
		}
		added := 0
		for _, d := range dialogs {
			dl, ok := d.(*tg.Dialog)
			if !ok {
				continue
			}
			peer, ok := dl.Peer.(*tg.PeerChannel)
			if !ok {
				continue
			}
			ch := byID[peer.ChannelID]
			if ch == nil {
				continue
			}
			cache[ch.ID] = ch
			if !seen[ch.ID] {
				seen[ch.ID] = true
				order = append(order, ch.ID)
				added++
			}
		}
		last, ok := dialogs[len(dialogs)-1].(*tg.Dialog)
		if !ok {
			break
		}
		key := fmt.Sprintf("%T:%d", last.Peer, last.TopMessage)
		if key == lastKey {
			break
		}
		lastKey = key
		nextPeer := inputPeerFor(last.Peer, chats, users)
		if nextPeer == nil {
			break
		}
		req.OffsetPeer = nextPeer
		req.OffsetID = last.TopMessage
		req.OffsetDate = messageDate(msgs, last.TopMessage)
		if len(dialogs) < dialogPage {
			break
		}
		if added == 0 && page > 0 {
			break
		}
	}

	m.mu.Lock()
	m.channels = cache
	m.channelOrder = order
	m.channelsAt = time.Now()
	m.mu.Unlock()
	return nil
}

func (m *Manager) channelByID(ctx context.Context, api *tg.Client, id int64) (*tg.Channel, error) {
	m.mu.Lock()
	ch := m.channels[id]
	at := m.channelsAt
	m.mu.Unlock()
	if ch != nil && time.Since(at) <= channelsTTL {
		return ch, nil
	}
	if err := m.loadChannels(ctx, api); err != nil {
		return nil, err
	}
	m.mu.Lock()
	ch = m.channels[id]
	m.mu.Unlock()
	if ch == nil {
		return nil, fmt.Errorf("telegram: 频道 %d 不在已加入列表中", id)
	}
	return ch, nil
}

// Media 分页列出频道内带视频/音频/图片的消息；nextOffsetID 为下一页游标，0 表示到底。
func (m *Manager) Media(ctx context.Context, channelID int64, offsetID, limit int) ([]Media, int, error) {
	api, err := m.apiClient()
	if err != nil {
		return nil, 0, err
	}
	ch, err := m.channelByID(ctx, api, channelID)
	if err != nil {
		return nil, 0, err
	}
	limit = mediaLimit(limit)
	if offsetID > 0 {
		if items, next, ok := m.cachedMediaPage(ch.ID, offsetID, limit, ""); ok {
			return items, next, nil
		}
	}
	items, next, err := m.mediaForChannel(ctx, api, ch, offsetID, limit)
	if err != nil {
		return nil, 0, err
	}
	if offsetID > 0 {
		m.storeMediaPage(ch.ID, offsetID, limit, "", items, next)
	}
	return items, next, nil
}

// MediaSearch 在频道内按关键词搜索媒体；空关键词退化为按时间分页。
func (m *Manager) MediaSearch(ctx context.Context, channelID int64, query string, offsetID, limit int) ([]Media, int, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return m.Media(ctx, channelID, offsetID, limit)
	}
	api, err := m.apiClient()
	if err != nil {
		return nil, 0, err
	}
	ch, err := m.channelByID(ctx, api, channelID)
	if err != nil {
		return nil, 0, err
	}
	limit = mediaLimit(limit)
	if offsetID > 0 {
		if items, next, ok := m.cachedMediaPage(ch.ID, offsetID, limit, query); ok {
			return items, next, nil
		}
	}
	items, next, err := m.scanMediaPages(ctx, ch, offsetID, limit,
		func(ctx context.Context, cursor int) ([]tg.MessageClass, error) {
			res, err := api.MessagesSearch(ctx, &tg.MessagesSearchRequest{
				Peer:     ch.AsInputPeer(),
				Q:        query,
				Filter:   &tg.InputMessagesFilterEmpty{},
				OffsetID: cursor,
				Limit:    limit,
			})
			if err != nil {
				return nil, friendlyChannelError(err)
			}
			return messagesOf(res), nil
		})
	if err != nil {
		return nil, 0, err
	}
	if offsetID > 0 {
		m.storeMediaPage(ch.ID, offsetID, limit, query, items, next)
	}
	return items, next, nil
}

func mediaLimit(limit int) int {
	if limit <= 0 {
		return 30
	}
	if limit > 100 {
		return 100
	}
	return limit
}

func cloneMedia(items []Media) []Media {
	out := make([]Media, len(items))
	copy(out, items)
	return out
}

// 首屏（offsetID == 0）不缓存，保证下拉刷新能拿到最新消息；后续页按 offset
// 缓存，因为 Telegram 的 offset_id 是消息 ID，新消息不会使旧页错位。
func (m *Manager) cachedMediaPage(channelID int64, offsetID, limit int, query string) ([]Media, int, bool) {
	key := mediaPageKey{channelID: channelID, offsetID: offsetID, limit: limit, query: query}
	m.mediaMu.Lock()
	defer m.mediaMu.Unlock()
	entry, ok := m.mediaPages[key]
	if !ok {
		return nil, 0, false
	}
	if time.Since(entry.at) >= mediaPageTTL {
		delete(m.mediaPages, key)
		return nil, 0, false
	}
	return cloneMedia(entry.items), entry.next, true
}

func (m *Manager) storeMediaPage(channelID int64, offsetID, limit int, query string, items []Media, next int) {
	key := mediaPageKey{channelID: channelID, offsetID: offsetID, limit: limit, query: query}
	entry := mediaPageEntry{
		items: cloneMedia(items),
		next:  next,
		at:    time.Now(),
	}
	m.mediaMu.Lock()
	defer m.mediaMu.Unlock()
	if len(m.mediaPages) >= mediaPageMax {
		for k, v := range m.mediaPages {
			if time.Since(v.at) >= mediaPageTTL {
				delete(m.mediaPages, k)
			}
		}
		for k := range m.mediaPages {
			if len(m.mediaPages) < mediaPageMax {
				break
			}
			delete(m.mediaPages, k)
		}
	}
	m.mediaPages[key] = entry
}

func (m *Manager) mediaForChannel(ctx context.Context, api *tg.Client, ch *tg.Channel, offsetID, limit int) ([]Media, int, error) {
	limit = mediaLimit(limit)
	return m.scanMediaPages(ctx, ch, offsetID, limit,
		func(ctx context.Context, cursor int) ([]tg.MessageClass, error) {
			res, err := api.MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{
				Peer:     ch.AsInputPeer(),
				OffsetID: cursor,
				Limit:    limit,
			})
			if err != nil {
				return nil, friendlyChannelError(err)
			}
			return messagesOf(res), nil
		})
}

// scanMediaPages 从 offsetID 开始取消息并过滤媒体；若整页都是文字，
// 继续向后取，最多 mediaScanPages 页，避免“有游标却显示无媒体”。
func (m *Manager) scanMediaPages(ctx context.Context, ch *tg.Channel, offsetID, limit int,
	fetch func(context.Context, int) ([]tg.MessageClass, error)) ([]Media, int, error) {
	items := make([]Media, 0, limit)
	cursor := offsetID
	lastNext := 0
	for page := 0; page < mediaScanPages; page++ {
		msgs, err := fetch(ctx, cursor)
		if err != nil {
			return nil, 0, err
		}
		pageItems, next := m.collectMedia(ch, msgs, limit)
		items = append(items, pageItems...)
		lastNext = next
		if len(pageItems) > 0 || next == 0 {
			return items, next, nil
		}
		cursor = next
	}
	return items, lastNext, nil
}

func (m *Manager) collectMedia(ch *tg.Channel, msgs []tg.MessageClass, limit int) ([]Media, int) {
	items := make([]Media, 0, len(msgs))
	for _, mc := range msgs {
		msg, ok := mc.(*tg.Message)
		if !ok {
			continue
		}
		if item, ok := m.mediaFromMessage(ch, msg); ok {
			items = append(items, item)
		}
	}
	next := 0
	if len(msgs) >= limit {
		for i := len(msgs) - 1; i >= 0; i-- {
			if msg, ok := msgs[i].(*tg.Message); ok {
				next = msg.ID
				break
			}
		}
	}
	return items, next
}

func messagesOf(res tg.MessagesMessagesClass) []tg.MessageClass {
	switch v := res.(type) {
	case *tg.MessagesChannelMessages:
		return v.Messages
	case *tg.MessagesMessages:
		return v.Messages
	case *tg.MessagesMessagesSlice:
		return v.Messages
	default:
		return nil
	}
}

func messageDate(msgs []tg.MessageClass, id int) int {
	for _, mc := range msgs {
		if msg, ok := mc.(*tg.Message); ok && msg.ID == id {
			return msg.Date
		}
	}
	return 0
}

// inputPeerFor 把对话框 Peer 转成分页所需的 InputPeer（access_hash 来自同页 chats/users）。
func inputPeerFor(peer tg.PeerClass, chats []tg.ChatClass, users []tg.UserClass) tg.InputPeerClass {
	switch p := peer.(type) {
	case *tg.PeerChannel:
		for _, c := range chats {
			if ch, ok := c.(*tg.Channel); ok && ch.ID == p.ChannelID {
				return ch.AsInputPeer()
			}
		}
	case *tg.PeerChat:
		return &tg.InputPeerChat{ChatID: p.ChatID}
	case *tg.PeerUser:
		for _, u := range users {
			if user, ok := u.(*tg.User); ok && user.ID == p.UserID {
				return user.AsInputPeer()
			}
		}
	}
	return nil
}

func fetchMessage(ctx context.Context, api *tg.Client, ch *tg.Channel, msgID int) (*tg.Message, error) {
	res, err := api.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{
		Channel: ch.AsInput(),
		ID:      []tg.InputMessageClass{&tg.InputMessageID{ID: msgID}},
	})
	if err != nil {
		return nil, friendlyError(err)
	}
	msgs := messagesOf(res)
	for _, mc := range msgs {
		if msg, ok := mc.(*tg.Message); ok {
			return msg, nil
		}
	}
	return nil, ErrNoMedia
}
