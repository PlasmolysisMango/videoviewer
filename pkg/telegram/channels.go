package telegram

import (
	"context"
	"fmt"
	"time"

	"github.com/gotd/td/tg"
)

const (
	channelsTTL  = 10 * time.Minute
	dialogPage   = 100
	maxDialogPgs = 20
)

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
	if limit <= 0 {
		limit = 30
	}
	if limit > 100 {
		limit = 100
	}
	ch, err := m.channelByID(ctx, api, channelID)
	if err != nil {
		return nil, 0, err
	}
	res, err := api.MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{
		Peer:     ch.AsInputPeer(),
		OffsetID: offsetID,
		Limit:    limit,
	})
	if err != nil {
		return nil, 0, friendlyError(err)
	}
	msgs := messagesOf(res)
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
	return items, next, nil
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
