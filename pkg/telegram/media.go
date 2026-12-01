package telegram

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/gotd/td/tg"
)

type mediaDesc struct {
	kind      string
	name      string
	mime      string
	size      int64
	duration  int
	width     int
	height    int
	thumbType string
	thumbSize int64
}

func describeDocument(d *tg.Document) (mediaDesc, bool) {
	var (
		video, audio bool
		name         string
		desc         mediaDesc
	)
	for _, attr := range d.Attributes {
		switch a := attr.(type) {
		case *tg.DocumentAttributeVideo:
			video = true
			desc.duration = int(a.Duration)
			desc.width, desc.height = a.W, a.H
		case *tg.DocumentAttributeAudio:
			audio = true
			desc.duration = a.Duration
		case *tg.DocumentAttributeFilename:
			name = a.FileName
		}
	}
	mime := inferMime(name, d.MimeType)
	switch {
	case video || strings.HasPrefix(mime, "video/"):
		desc.kind = "video"
	case audio || strings.HasPrefix(mime, "audio/"):
		desc.kind = "audio"
	case strings.HasPrefix(mime, "image/"):
		desc.kind = "photo"
	default:
		return mediaDesc{}, false
	}
	if mime == "" {
		mime = "video/mp4"
	}
	desc.mime = mime
	desc.size = d.Size
	fallback := fmt.Sprintf("%s_%d.%s", desc.kind, d.ID, extForMime(mime))
	desc.name = sanitizeFileName(name, fallback)
	if !strings.Contains(filepath.Base(desc.name), ".") {
		desc.name += "." + extForMime(mime)
	}
	desc.thumbType, desc.thumbSize = pickDocumentThumb(d)
	return desc, true
}

func describePhoto(p *tg.Photo) (mediaDesc, bool) {
	typ, size := pickPhotoSize(p.Sizes)
	if typ == "" || size <= 0 {
		return mediaDesc{}, false
	}
	return mediaDesc{
		kind:      "photo",
		name:      fmt.Sprintf("photo_%d.jpg", p.ID),
		mime:      "image/jpeg",
		size:      int64(size),
		thumbType: typ,
		thumbSize: int64(size),
	}, true
}

func pickDocumentThumb(d *tg.Document) (string, int64) {
	thumbs, _ := d.GetThumbs()
	bestType := ""
	var best int64
	for _, t := range thumbs {
		switch s := t.(type) {
		case *tg.PhotoSize:
			if int64(s.Size) > best {
				bestType, best = s.Type, int64(s.Size)
			}
		case *tg.PhotoSizeProgressive:
			if len(s.Sizes) > 0 {
				v := s.Sizes[len(s.Sizes)-1]
				if int64(v) > best {
					bestType, best = s.Type, int64(v)
				}
			}
		}
	}
	if bestType != "" {
		return bestType, best
	}
	for _, t := range d.VideoThumbs {
		if s, ok := t.(*tg.VideoSize); ok && int64(s.Size) > best {
			bestType, best = s.Type, int64(s.Size)
		}
	}
	return bestType, best
}

func pickPhotoSize(sizes []tg.PhotoSizeClass) (string, int) {
	bestType := ""
	best := 0
	for _, sz := range sizes {
		switch s := sz.(type) {
		case *tg.PhotoSize:
			if s.Size > best {
				bestType, best = s.Type, s.Size
			}
		case *tg.PhotoSizeProgressive:
			if len(s.Sizes) > 0 {
				v := s.Sizes[len(s.Sizes)-1]
				if v > best {
					bestType, best = s.Type, v
				}
			}
		}
	}
	return bestType, best
}

func inferMime(name, mime string) string {
	mime = strings.ToLower(strings.TrimSpace(mime))
	if mime != "" && mime != "application/octet-stream" {
		return mime
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp4", ".m4v":
		return "video/mp4"
	case ".mkv":
		return "video/x-matroska"
	case ".webm":
		return "video/webm"
	case ".mov":
		return "video/quicktime"
	case ".avi":
		return "video/x-msvideo"
	case ".ts":
		return "video/mp2t"
	case ".mp3":
		return "audio/mpeg"
	case ".m4a":
		return "audio/mp4"
	case ".flac":
		return "audio/flac"
	case ".ogg", ".opus":
		return "audio/ogg"
	case ".wav":
		return "audio/wav"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	}
	return mime
}

func extForMime(mime string) string {
	switch strings.ToLower(mime) {
	case "video/mp4":
		return "mp4"
	case "video/x-matroska":
		return "mkv"
	case "video/webm":
		return "webm"
	case "video/quicktime":
		return "mov"
	case "video/x-msvideo":
		return "avi"
	case "video/mp2t":
		return "ts"
	case "audio/mpeg":
		return "mp3"
	case "audio/mp4":
		return "m4a"
	case "audio/flac":
		return "flac"
	case "audio/ogg":
		return "ogg"
	case "audio/wav":
		return "wav"
	case "image/png":
		return "png"
	case "image/webp":
		return "webp"
	case "image/gif":
		return "gif"
	default:
		return "jpg"
	}
}

func sanitizeFileName(name, fallback string) string {
	name = strings.ReplaceAll(strings.TrimSpace(name), "\\", "/")
	name = filepath.Base(name)
	name = strings.Map(func(r rune) rune {
		if r < 32 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	if name == "" || name == "." || name == "/" {
		return fallback
	}
	return name
}

func truncateTitle(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Join(strings.Fields(s), " ")
	if len([]rune(s)) <= 120 {
		return s
	}
	return string([]rune(s)[:120])
}

func streamURL(token, name string) string {
	return "/api/telegram/stream/" + token + "/" + url.PathEscape(name)
}

func thumbURL(token string) string {
	return "/api/telegram/thumb/" + token
}

// locationsFromMessage 重新从消息中提取主文件/缩略图位置（file_reference 刷新用）。
func locationsFromMessage(msg *tg.Message, thumb bool) (tg.InputFileLocationClass, error) {
	switch media := msg.Media.(type) {
	case *tg.MessageMediaDocument:
		d, ok := media.Document.(*tg.Document)
		if !ok || d == nil {
			return nil, ErrNoMedia
		}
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
	case *tg.MessageMediaPhoto:
		p, ok := media.Photo.(*tg.Photo)
		if !ok || p == nil {
			return nil, ErrNoMedia
		}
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

func (m *Manager) channelRefresh(ch *tg.Channel, msgID int, thumb bool) func(context.Context) (tg.InputFileLocationClass, error) {
	return func(ctx context.Context) (tg.InputFileLocationClass, error) {
		api, err := m.apiClient()
		if err != nil {
			return nil, err
		}
		msg, err := fetchMessage(ctx, api, ch, msgID)
		if err != nil {
			return nil, err
		}
		return locationsFromMessage(msg, thumb)
	}
}

func (m *Manager) registerMediaToken(desc mediaDesc, main, thumb tg.InputFileLocationClass,
	refreshMain, refreshThumb func(context.Context) (tg.InputFileLocationClass, error), cacheKey string) (string, string) {
	ref := &streamRef{cacheKey: cacheKey, size: desc.size, loc: main, refresh: refreshMain}
	entry := &tokenEntry{name: desc.name, mime: desc.mime, size: desc.size, ref: ref}
	thumbToken := ""
	if thumb != nil && desc.thumbType != "" {
		if refreshThumb == nil {
			refreshThumb = refreshMain
		}
		entry.thumbRef = &streamRef{
			cacheKey: cacheKey + ":" + desc.thumbType,
			size:     desc.thumbSize,
			loc:      thumb,
			refresh:  refreshThumb,
		}
		thumbToken = "self"
	}
	token := m.tokens.put(entry)
	if token == "" {
		return "", ""
	}
	if thumbToken == "self" {
		thumbToken = token
	}
	return token, thumbToken
}

// mediaFromMessage 把频道消息转换为 Media，并注册可播放 token。
func (m *Manager) mediaFromMessage(ch *tg.Channel, msg *tg.Message) (Media, bool) {
	caption := truncateTitle(msg.Message)
	item := Media{MessageID: msg.ID, Date: msg.Date, Caption: caption}
	switch media := msg.Media.(type) {
	case *tg.MessageMediaDocument:
		d, ok := media.Document.(*tg.Document)
		if !ok || d == nil {
			return Media{}, false
		}
		desc, ok := describeDocument(d)
		if !ok {
			return Media{}, false
		}
		main := &tg.InputDocumentFileLocation{ID: d.ID, AccessHash: d.AccessHash, FileReference: d.FileReference}
		var thumb tg.InputFileLocationClass
		if desc.thumbType != "" {
			thumb = &tg.InputDocumentFileLocation{
				ID: d.ID, AccessHash: d.AccessHash, FileReference: d.FileReference, ThumbSize: desc.thumbType,
			}
		}
		cacheKey := fmt.Sprintf("doc:%d", d.ID)
		token, thumbToken := m.registerMediaToken(desc, main, thumb,
			m.channelRefresh(ch, msg.ID, false), m.channelRefresh(ch, msg.ID, true), cacheKey)
		if token == "" {
			return Media{}, false
		}
		item.Kind = desc.kind
		item.FileName = desc.name
		item.MimeType = desc.mime
		item.Size = desc.size
		item.Duration = desc.duration
		item.Width, item.Height = desc.width, desc.height
		item.StreamURL = streamURL(token, desc.name)
		if thumbToken != "" {
			item.ThumbURL = thumbURL(thumbToken)
		}
	case *tg.MessageMediaPhoto:
		p, ok := media.Photo.(*tg.Photo)
		if !ok || p == nil {
			return Media{}, false
		}
		desc, ok := describePhoto(p)
		if !ok {
			return Media{}, false
		}
		loc := &tg.InputPhotoFileLocation{
			ID: p.ID, AccessHash: p.AccessHash, FileReference: p.FileReference, ThumbSize: desc.thumbType,
		}
		cacheKey := fmt.Sprintf("photo:%d", p.ID)
		token, thumbToken := m.registerMediaToken(desc, loc, loc,
			m.channelRefresh(ch, msg.ID, false), m.channelRefresh(ch, msg.ID, false), cacheKey)
		if token == "" {
			return Media{}, false
		}
		item.Kind = desc.kind
		item.FileName = desc.name
		item.MimeType = desc.mime
		item.Size = desc.size
		item.StreamURL = streamURL(token, desc.name)
		if thumbToken != "" {
			item.ThumbURL = thumbURL(thumbToken)
		}
	default:
		return Media{}, false
	}
	if caption != "" {
		item.Title = caption
	} else {
		item.Title = item.FileName
	}
	return item, true
}
