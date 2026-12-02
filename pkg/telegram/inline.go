package telegram

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/gotd/td/tg"
)

const (
	inlineCacheTTL = 5 * time.Minute
	inlineCacheMax = 128
)

// inlineEntry 缓存一次 inline 搜索结果，供翻页与 file_reference 刷新复用。
type inlineEntry struct {
	results []tg.BotInlineResultClass
	next    string
	at      time.Time
}

// Search 通过极搜机器人做 inline 搜索；offset 为上一页返回的 next_offset。
func (m *Manager) Search(ctx context.Context, query, offset string) ([]SearchResult, string, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, "", fmt.Errorf("telegram: 搜索词不能为空")
	}
	api, err := m.apiClient()
	if err != nil {
		return nil, "", err
	}
	m.mu.Lock()
	name := m.cfg.BotUsername
	m.mu.Unlock()
	if name == "" {
		return nil, "", ErrBotMissing
	}
	bot, err := m.resolveBot(ctx, api, name)
	if err != nil {
		return nil, "", err
	}
	cached, err := m.botResults(ctx, api, bot, name, query, offset)
	if err != nil {
		return nil, "", err
	}

	out := make([]SearchResult, 0, len(cached.results))
	for _, res := range cached.results {
		if item, ok := m.inlineResultToSearch(name, query, offset, res); ok {
			out = append(out, item)
		}
	}
	return out, cached.next, nil
}

func (m *Manager) resolveBot(ctx context.Context, api *tg.Client, name string) (*tg.User, error) {
	m.inlineMu.Lock()
	bot, at := m.bot, m.botAt
	m.inlineMu.Unlock()
	if bot != nil && time.Since(at) < channelsTTL {
		return bot, nil
	}
	res, err := api.ContactsResolveUsername(ctx, &tg.ContactsResolveUsernameRequest{Username: name})
	if err != nil {
		return nil, friendlyError(err)
	}
	var found *tg.User
	for _, u := range res.Users {
		if user, ok := u.(*tg.User); ok && hasUsername(user, name) {
			found = user
			break
		}
	}
	if found == nil {
		return nil, fmt.Errorf("telegram: 找不到机器人 @%s", name)
	}
	m.inlineMu.Lock()
	m.bot = found
	m.botAt = time.Now()
	m.inlineMu.Unlock()
	return found, nil
}

func userUsername(u *tg.User) string {
	if name, ok := u.GetUsername(); ok {
		return name
	}
	return ""
}

// hasUsername 兼顾可收藏用户名（如 @JISO）——这类用户名不在 User.Username
// 里，而是出现在 User.Usernames 列表中。
func hasUsername(u *tg.User, name string) bool {
	if strings.EqualFold(userUsername(u), name) {
		return true
	}
	for _, un := range u.Usernames {
		if strings.EqualFold(un.Username, name) {
			return true
		}
	}
	return false
}

func inlineCacheKey(name, query, offset string) string {
	return name + "|" + query + "|" + offset
}

// botResults 返回（可能缓存的）inline 搜索结果。
func (m *Manager) botResults(ctx context.Context, api *tg.Client, bot *tg.User, name, query, offset string) (inlineEntry, error) {
	key := inlineCacheKey(name, query, offset)
	if entry, ok := m.cachedBotResults(key); ok {
		return entry, nil
	}
	// 同一查询并发提交时只打一次 RPC；组内再查一次缓存，避免前一个请求
	// 刚写入后等待者又重复请求。
	v, err, _ := m.sf.Do("inline:"+key, func() (any, error) {
		if entry, ok := m.cachedBotResults(key); ok {
			return entry, nil
		}
		entry, err := m.fetchBotResults(ctx, api, bot, query, offset)
		if err != nil {
			return nil, err
		}
		m.storeBotResults(key, entry)
		return entry, nil
	})
	if err != nil {
		return inlineEntry{}, err
	}
	entry, _ := v.(inlineEntry)
	return entry, nil
}

func (m *Manager) cachedBotResults(key string) (inlineEntry, bool) {
	m.inlineMu.Lock()
	defer m.inlineMu.Unlock()
	entry, ok := m.inline[key]
	if !ok || time.Since(entry.at) >= inlineCacheTTL {
		return inlineEntry{}, false
	}
	return entry, true
}

func (m *Manager) storeBotResults(key string, entry inlineEntry) {
	m.inlineMu.Lock()
	defer m.inlineMu.Unlock()
	if len(m.inline) >= inlineCacheMax {
		for k, v := range m.inline {
			if time.Since(v.at) > inlineCacheTTL {
				delete(m.inline, k)
			}
		}
		if len(m.inline) >= inlineCacheMax {
			for k := range m.inline {
				delete(m.inline, k)
				if len(m.inline) < inlineCacheMax {
					break
				}
			}
		}
	}
	m.inline[key] = entry
}

func (m *Manager) fetchBotResults(ctx context.Context, api *tg.Client, bot *tg.User, query, offset string) (inlineEntry, error) {
	res, err := api.MessagesGetInlineBotResults(ctx, &tg.MessagesGetInlineBotResultsRequest{
		Bot: bot.AsInput(),
		// Peer 必须是当前打开的会话；传机器人自己会导致部分机器人不应答
		// （BOT_RESPONSE_TIMEOUT），这里用“自己”作为上下文。
		Peer:   &tg.InputPeerSelf{},
		Query:  query,
		Offset: offset,
	})
	if err != nil {
		return inlineEntry{}, friendlyError(err)
	}
	return inlineEntry{results: res.Results, next: res.NextOffset, at: time.Now()}, nil
}

func (m *Manager) inlineResultToSearch(botName, query, offset string, res tg.BotInlineResultClass) (SearchResult, bool) {
	item := SearchResult{}
	switch v := res.(type) {
	case *tg.BotInlineMediaResult:
		item.ID = v.ID
		item.Title = truncateTitle(v.Title)
		item.Description = truncateTitle(v.Description)
		switch media := v.Document.(type) {
		case *tg.Document:
			desc, ok := describeDocument(media)
			if !ok {
				return SearchResult{}, false
			}
			main := &tg.InputDocumentFileLocation{ID: media.ID, AccessHash: media.AccessHash, FileReference: media.FileReference}
			var thumb tg.InputFileLocationClass
			if desc.thumbType != "" {
				thumb = &tg.InputDocumentFileLocation{
					ID: media.ID, AccessHash: media.AccessHash, FileReference: media.FileReference, ThumbSize: desc.thumbType,
				}
			}
			refresh := m.inlineLocationRefresh(botName, query, offset, v.ID, false)
			refreshThumb := m.inlineLocationRefresh(botName, query, offset, v.ID, true)
			cacheKey := fmt.Sprintf("inline-doc:%s:%s", botName, v.ID)
			token, thumbToken := m.registerMediaToken(desc, main, thumb, refresh, refreshThumb, cacheKey)
			if token == "" {
				return SearchResult{}, false
			}
			item.Kind = desc.kind
			item.FileName = desc.name
			item.MimeType = desc.mime
			item.Size = desc.size
			item.Duration = desc.duration
			item.StreamURL = streamURL(token, desc.name)
			if thumbToken != "" {
				item.ThumbURL = thumbURL(thumbToken)
			}
			if item.Title == "" {
				item.Title = desc.name
			}
			return item, true
		}
		if photo, ok := v.Photo.(*tg.Photo); ok {
			desc, ok := describePhoto(photo)
			if !ok {
				return SearchResult{}, false
			}
			loc := &tg.InputPhotoFileLocation{
				ID: photo.ID, AccessHash: photo.AccessHash, FileReference: photo.FileReference, ThumbSize: desc.thumbType,
			}
			refresh := m.inlineLocationRefresh(botName, query, offset, v.ID, false)
			refreshThumb := m.inlineLocationRefresh(botName, query, offset, v.ID, true)
			cacheKey := fmt.Sprintf("inline-photo:%s:%s", botName, v.ID)
			token, thumbToken := m.registerMediaToken(desc, loc, loc, refresh, refreshThumb, cacheKey)
			if token == "" {
				return SearchResult{}, false
			}
			item.Kind = desc.kind
			item.FileName = desc.name
			item.MimeType = desc.mime
			item.Size = desc.size
			item.StreamURL = streamURL(token, desc.name)
			if thumbToken != "" {
				item.ThumbURL = thumbURL(thumbToken)
			}
			if item.Title == "" {
				item.Title = desc.name
			}
			return item, true
		}
		return SearchResult{}, false
	case *tg.BotInlineResult:
		url := inlineResultURL(v)
		if url == "" {
			return SearchResult{}, false
		}
		item.ID = v.ID
		item.Kind = "link"
		item.Title = truncateTitle(v.Title)
		item.Description = truncateTitle(v.Description)
		item.URL = url
		if item.Title == "" {
			item.Title = url
		}
		return item, true
	default:
		return SearchResult{}, false
	}
}

// inlineResultURL 取结果链接。极搜等机器人把链接放在 description 里而
// 不填 url 字段，因此需要从标题/描述中提取。
func inlineResultURL(v *tg.BotInlineResult) string {
	if url := strings.TrimSpace(v.URL); url != "" {
		return url
	}
	for _, s := range []string{v.Description, v.Title} {
		for _, field := range strings.Fields(s) {
			field = strings.Trim(field, "()[]<>\"'.,，。")
			if strings.HasPrefix(field, "https://") || strings.HasPrefix(field, "http://") || strings.HasPrefix(field, "tg://") {
				return field
			}
		}
	}
	return ""
}

func inlineResultID(res tg.BotInlineResultClass) (string, bool) {
	switch v := res.(type) {
	case *tg.BotInlineMediaResult:
		return v.ID, true
	case *tg.BotInlineResult:
		return v.ID, true
	default:
		return "", false
	}
}

func (m *Manager) inlineLocationRefresh(botName, query, offset, resultID string, thumb bool) func(context.Context) (tg.InputFileLocationClass, error) {
	return func(ctx context.Context) (tg.InputFileLocationClass, error) {
		api, err := m.apiClient()
		if err != nil {
			return nil, err
		}
		bot, err := m.resolveBot(ctx, api, botName)
		if err != nil {
			return nil, err
		}
		entry, err := m.fetchBotResults(ctx, api, bot, query, offset)
		if err != nil {
			return nil, err
		}
		for _, res := range entry.results {
			id, ok := inlineResultID(res)
			if !ok || id != resultID {
				continue
			}
			return locationsFromInline(res, thumb)
		}
		return nil, ErrTokenNotFound
	}
}

// locationsFromInline 从 inline 结果中取文件位置（主文件或缩略图）。
func locationsFromInline(res tg.BotInlineResultClass, thumb bool) (tg.InputFileLocationClass, error) {
	v, ok := res.(*tg.BotInlineMediaResult)
	if !ok {
		return nil, ErrNoMedia
	}
	if d, ok := v.Document.(*tg.Document); ok {
		desc, ok := describeDocument(d)
		if !ok {
			return nil, ErrNoMedia
		}
		loc := &tg.InputDocumentFileLocation{
			ID:            d.ID,
			AccessHash:    d.AccessHash,
			FileReference: d.FileReference,
		}
		if thumb {
			if desc.thumbType == "" {
				return nil, ErrNoMedia
			}
			loc.ThumbSize = desc.thumbType
		}
		return loc, nil
	}
	if p, ok := v.Photo.(*tg.Photo); ok {
		desc, ok := describePhoto(p)
		if !ok {
			return nil, ErrNoMedia
		}
		return &tg.InputPhotoFileLocation{
			ID:            p.ID,
			AccessHash:    p.AccessHash,
			FileReference: p.FileReference,
			ThumbSize:     desc.thumbType,
		}, nil
	}
	return nil, ErrNoMedia
}
