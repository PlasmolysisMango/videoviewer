package telegram

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"sync"
	"time"

	"github.com/gotd/td/tg"
)

const (
	chunkSize  = 1 << 20 // upload.getFile 单次上限 1MiB
	chunkAlign = 4 << 10 // offset/limit 的 4 KiB 对齐
	tokenTTL   = 2 * time.Hour
	maxTokens  = 1024
)

// telegramLimit 返回从 offset（4 KiB 对齐）起一次 upload.getFile 可用的最大合法
// limit。未设置 precise 时 limit 必须是 4 KiB 的 2 的幂、不超过 1 MiB，且请求
// 不能跨越 1 MiB 边界，否则 Telegram 返回 LIMIT_INVALID。
func telegramLimit(offset, want int64) int {
	windowEnd := (offset/chunkSize + 1) * chunkSize
	limit := int64(chunkAlign)
	for limit*2 <= windowEnd-offset && limit < want {
		limit *= 2
	}
	return int(limit)
}

type streamRef struct {
	cacheKey string // 区分主文件与缩略图，避免同 ID 冲突
	size     int64
	loc      tg.InputFileLocationClass
	refresh  func(context.Context) (tg.InputFileLocationClass, error)
	mu       sync.Mutex
}

type tokenEntry struct {
	at       time.Time
	name     string
	mime     string
	size     int64
	ref      *streamRef
	thumbRef *streamRef
}

type tokenStore struct {
	mu sync.Mutex
	m  map[string]*tokenEntry
}

func newTokenStore() *tokenStore {
	return &tokenStore{m: make(map[string]*tokenEntry)}
}

func (s *tokenStore) put(e *tokenEntry) string {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return ""
	}
	token := hex.EncodeToString(buf)
	e.at = time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for k, v := range s.m {
		if now.Sub(v.at) > tokenTTL {
			delete(s.m, k)
		}
	}
	if len(s.m) >= maxTokens {
		oldestKey := ""
		var oldest time.Time
		for k, v := range s.m {
			if oldestKey == "" || v.at.Before(oldest) {
				oldestKey, oldest = k, v.at
			}
		}
		if oldestKey != "" {
			delete(s.m, oldestKey)
		}
	}
	s.m[token] = e
	return token
}

func (s *tokenStore) get(token string) (*tokenEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.m[token]
	if !ok {
		return nil, false
	}
	if time.Since(e.at) > tokenTTL {
		delete(s.m, token)
		return nil, false
	}
	return e, true
}

func (s *tokenStore) clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m = make(map[string]*tokenEntry)
}

type chunkKey struct {
	id  string
	idx int64
}

type chunkItem struct {
	key  chunkKey
	data []byte
}

type chunkCache struct {
	mu    sync.Mutex
	max   int
	size  int
	items map[chunkKey]*chunkItem
	order []chunkKey // 简单 FIFO，够用且无额外依赖
}

func newChunkCache(max int) *chunkCache {
	return &chunkCache{max: max, items: make(map[chunkKey]*chunkItem)}
}

func (c *chunkCache) get(key chunkKey) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	it, ok := c.items[key]
	if !ok {
		return nil, false
	}
	return it.data, true
}

func (c *chunkCache) put(key chunkKey, data []byte) {
	if len(data) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if it, ok := c.items[key]; ok {
		c.size += len(data) - len(it.data)
		it.data = data
		return
	}
	c.items[key] = &chunkItem{key: key, data: data}
	c.size += len(data)
	c.order = append(c.order, key)
	for c.size > c.max && len(c.order) > 0 {
		old := c.order[0]
		c.order = c.order[1:]
		if it, ok := c.items[old]; ok {
			c.size -= len(it.data)
			delete(c.items, old)
		}
	}
}

func (c *chunkCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items = make(map[chunkKey]*chunkItem)
	c.order = nil
	c.size = 0
}

type fileReader struct {
	ctx context.Context
	m   *Manager
	api *tg.Client
	ref *streamRef
	pos int64
}

func (f *fileReader) Size() int64 { return f.ref.size }

func (f *fileReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	total := 0
	for total < len(p) && f.pos < f.ref.size {
		idx := f.pos / chunkSize
		off := f.pos % chunkSize
		data, err := f.fetchChunk(f.ctx, idx)
		if err != nil {
			return total, err
		}
		n := copy(p[total:], data[off:])
		if n == 0 {
			break
		}
		total += n
		f.pos += int64(n)
		if off+int64(n) >= int64(len(data)) && int64(len(data)) == chunkSize {
			f.prefetch(idx + 1)
		}
		if int64(len(data)) < chunkSize {
			break
		}
	}
	if total == 0 {
		if f.pos >= f.ref.size {
			return 0, io.EOF
		}
		return 0, io.ErrNoProgress
	}
	return total, nil
}

func (f *fileReader) Seek(offset int64, whence int) (int64, error) {
	var abs int64
	switch whence {
	case io.SeekStart:
		abs = offset
	case io.SeekCurrent:
		abs = f.pos + offset
	case io.SeekEnd:
		abs = f.ref.size + offset
	default:
		return 0, fmt.Errorf("telegram: invalid seek whence %d", whence)
	}
	if abs < 0 {
		return 0, fmt.Errorf("telegram: negative seek position")
	}
	f.pos = abs
	return abs, nil
}

func (f *fileReader) fetchChunk(ctx context.Context, idx int64) ([]byte, error) {
	key := chunkKey{id: f.ref.cacheKey, idx: idx}
	if data, ok := f.m.chunks.get(key); ok {
		return data, nil
	}
	v, err, _ := f.m.sf.Do(fmt.Sprintf("%s#%d", f.ref.cacheKey, idx), func() (any, error) {
		if data, ok := f.m.chunks.get(key); ok {
			return data, nil
		}
		data, err := f.downloadChunk(ctx, idx)
		if err != nil {
			return nil, err
		}
		f.m.chunks.put(key, data)
		return data, nil
	})
	if err != nil {
		return nil, err
	}
	data, _ := v.([]byte)
	return data, nil
}

func (f *fileReader) downloadChunk(ctx context.Context, idx int64) ([]byte, error) {
	start := idx * chunkSize
	if start >= f.ref.size {
		return nil, io.EOF
	}
	size := int64(chunkSize)
	if remain := f.ref.size - start; remain < size {
		size = remain
	}
	end := start + size
	out := make([]byte, 0, size)
	pos := start
	refreshed := false
	// Telegram 按 4 KiB 块返回数据，文件末尾的非对齐分片可能需要多次请求拼满。
	for pos < end {
		aligned := pos / chunkAlign * chunkAlign
		skip := pos - aligned
		limit := telegramLimit(aligned, end-aligned)

		f.ref.mu.Lock()
		loc := f.ref.loc
		f.ref.mu.Unlock()
		res, err := f.api.UploadGetFile(ctx, &tg.UploadGetFileRequest{
			Location: loc,
			Offset:   aligned,
			Limit:    limit,
		})
		if err != nil {
			if !refreshed && tg.IsFileReferenceExpired(err) && f.ref.refresh != nil {
				newLoc, rerr := f.ref.refresh(ctx)
				if rerr == nil && newLoc != nil {
					f.ref.mu.Lock()
					f.ref.loc = newLoc
					f.ref.mu.Unlock()
					refreshed = true
					continue
				}
			}
			log.Printf("telegram: download %s#%d offset %d limit %d: %v", f.ref.cacheKey, idx, aligned, limit, err)
			return nil, friendlyError(err)
		}
		file, ok := res.(*tg.UploadFile)
		if !ok {
			log.Printf("telegram: download %s#%d: unexpected %T", f.ref.cacheKey, idx, res)
			return nil, fmt.Errorf("telegram: upload.getFile 返回了非文件响应")
		}
		data := file.Bytes
		if int64(len(data)) <= skip {
			log.Printf("telegram: download %s#%d offset %d limit %d: short chunk %d (skip %d)", f.ref.cacheKey, idx, aligned, limit, len(data), skip)
			return nil, fmt.Errorf("telegram: 文件分片读取未推进（offset %d）", aligned)
		}
		data = data[skip:]
		if remain := end - pos; int64(len(data)) > remain {
			data = data[:remain]
		}
		out = append(out, data...)
		pos += int64(len(data))
	}
	return out, nil
}

func (f *fileReader) prefetch(index int64) {
	if index*chunkSize >= f.ref.size {
		return
	}
	key := chunkKey{id: f.ref.cacheKey, idx: index}
	if _, ok := f.m.chunks.get(key); ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	go func() {
		defer cancel()
		_, _ = f.fetchChunk(ctx, index)
	}()
}

// Stream 是可交给 http.ServeContent 的只读流。
type Stream struct {
	Reader io.ReadSeeker
	Name   string
	Mime   string
	Size   int64
}

// OpenStream 按 token 打开媒体流；token 不存在或过期返回 ErrTokenNotFound。
func (m *Manager) OpenStream(ctx context.Context, token string) (*Stream, error) {
	api, err := m.apiClient()
	if err != nil {
		return nil, err
	}
	e, ok := m.tokens.get(token)
	if !ok || e.ref == nil {
		return nil, ErrTokenNotFound
	}
	return &Stream{
		Reader: &fileReader{ctx: ctx, m: m, api: api, ref: e.ref},
		Name:   e.name,
		Mime:   e.mime,
		Size:   e.size,
	}, nil
}

// OpenThumb 按 token 打开缩略图；无缩略图时返回 ErrTokenNotFound。
func (m *Manager) OpenThumb(ctx context.Context, token string) (*Stream, error) {
	api, err := m.apiClient()
	if err != nil {
		return nil, err
	}
	e, ok := m.tokens.get(token)
	if !ok || e.thumbRef == nil {
		return nil, ErrTokenNotFound
	}
	return &Stream{
		Reader: &fileReader{ctx: ctx, m: m, api: api, ref: e.thumbRef},
		Name:   "thumb.jpg",
		Mime:   "image/jpeg",
		Size:   e.thumbRef.size,
	}, nil
}
