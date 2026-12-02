package goserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"videoviewer/pkg/telegram"
)

// TelegramService 是 HTTP 层依赖的 Telegram 能力（便于单测注入 fake）。
type TelegramService interface {
	AutoStart()
	Close()
	Status() telegram.Status
	Configure(apiID int, apiHash string) error
	SetBotUsername(name string) error
	SetProxy(proxy string) error
	LoginStart(ctx context.Context, apiID int, apiHash, phone string) error
	LoginCode(ctx context.Context, code string) error
	LoginPassword(ctx context.Context, password string) error
	ImportSession(ctx context.Context, apiID int, apiHash, phone, botUsername string, sessionData []byte) (telegram.Status, error)
	Logout(ctx context.Context) error
	Channels(ctx context.Context) ([]telegram.Channel, error)
	Media(ctx context.Context, channelID int64, offsetID, limit int) ([]telegram.Media, int, error)
	MediaSearch(ctx context.Context, channelID int64, query string, offsetID, limit int) ([]telegram.Media, int, error)
	Search(ctx context.Context, query, offset string) ([]telegram.SearchResult, string, error)
	ResolveLink(ctx context.Context, url string) (*telegram.LinkDetail, error)
	Channel(ctx context.Context, ref string) (telegram.ChannelInfo, error)
	JoinChannel(ctx context.Context, ref string) (telegram.ChannelInfo, error)
	OpenStream(ctx context.Context, token string) (*telegram.Stream, error)
	OpenThumb(ctx context.Context, token string) (*telegram.Stream, error)
}

func (s *Server) telegram() TelegramService {
	return s.tg
}

func writeTelegramError(w http.ResponseWriter, err error) {
	switch {
	case err == nil:
		writeError(w, http.StatusInternalServerError, "telegram: unknown error")
	case errors.Is(err, telegram.ErrNotConfigured):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, telegram.ErrNotLoggedIn):
		writeError(w, http.StatusUnauthorized, err.Error())
	case errors.Is(err, telegram.ErrLoginBusy), errors.Is(err, telegram.ErrLoginStage):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, telegram.ErrTokenNotFound), errors.Is(err, telegram.ErrNoMedia),
		errors.Is(err, telegram.ErrChannelNotFound), errors.Is(err, telegram.ErrChannelPrivate),
		errors.Is(err, telegram.ErrPostNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, telegram.ErrBotMissing), errors.Is(err, telegram.ErrLinkInvalid):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, telegram.ErrChannelNotJoined), errors.Is(err, telegram.ErrJoinApproval),
		errors.Is(err, telegram.ErrJoinLimit):
		writeError(w, http.StatusConflict, err.Error())
	default:
		var fw *telegram.FloodWaitError
		if errors.As(err, &fw) {
			w.Header().Set("Retry-After", strconv.Itoa(int(fw.Wait.Seconds())+1))
			writeError(w, http.StatusTooManyRequests, fw.Error())
			return
		}
		writeError(w, http.StatusBadGateway, err.Error())
	}
}

// loopbackOnly 拒绝非本机来源，避免后端被误暴露后泄露 Telegram 会话能力。
func loopbackOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			host = r.RemoteAddr
		}
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
			writeError(w, http.StatusForbidden, "telegram endpoints are loopback-only")
			return
		}
		next(w, r)
	}
}

func decodeBody(r *http.Request, v any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	return dec.Decode(v)
}

func (s *Server) requireTelegram(w http.ResponseWriter) TelegramService {
	tg := s.telegram()
	if tg == nil {
		writeError(w, http.StatusServiceUnavailable, "telegram is not available")
	}
	return tg
}

func (s *Server) handleTelegramStatus(w http.ResponseWriter, r *http.Request) {
	tg := s.requireTelegram(w)
	if tg == nil {
		return
	}
	writeJSON(w, http.StatusOK, tg.Status())
}

func (s *Server) handleTelegramConfig(w http.ResponseWriter, r *http.Request) {
	tg := s.requireTelegram(w)
	if tg == nil {
		return
	}
	var body struct {
		APIID       int     `json:"api_id"`
		APIHash     string  `json:"api_hash"`
		BotUsername *string `json:"bot_username"`
		Proxy       *string `json:"proxy"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if body.APIID > 0 || strings.TrimSpace(body.APIHash) != "" {
		if err := tg.Configure(body.APIID, body.APIHash); err != nil {
			writeTelegramError(w, err)
			return
		}
	}
	if body.BotUsername != nil {
		if err := tg.SetBotUsername(*body.BotUsername); err != nil {
			writeTelegramError(w, err)
			return
		}
	}
	if body.Proxy != nil {
		if err := tg.SetProxy(*body.Proxy); err != nil {
			writeTelegramError(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, tg.Status())
}

func (s *Server) handleTelegramLoginStart(w http.ResponseWriter, r *http.Request) {
	tg := s.requireTelegram(w)
	if tg == nil {
		return
	}
	var body struct {
		APIID   int    `json:"api_id"`
		APIHash string `json:"api_hash"`
		Phone   string `json:"phone"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := tg.LoginStart(r.Context(), body.APIID, body.APIHash, body.Phone); err != nil {
		writeTelegramError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tg.Status())
}

func (s *Server) handleTelegramLoginCode(w http.ResponseWriter, r *http.Request) {
	tg := s.requireTelegram(w)
	if tg == nil {
		return
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := tg.LoginCode(r.Context(), body.Code); err != nil {
		writeTelegramError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tg.Status())
}

func (s *Server) handleTelegramLoginPassword(w http.ResponseWriter, r *http.Request) {
	tg := s.requireTelegram(w)
	if tg == nil {
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := tg.LoginPassword(r.Context(), body.Password); err != nil {
		writeTelegramError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tg.Status())
}

// handleTelegramSessionImport 用导出的 session.json（原始字节的 base64）替换本地会话。
func (s *Server) handleTelegramSessionImport(w http.ResponseWriter, r *http.Request) {
	tg := s.requireTelegram(w)
	if tg == nil {
		return
	}
	var body struct {
		APIID         int     `json:"api_id"`
		APIHash       string  `json:"api_hash"`
		Phone         string  `json:"phone"`
		BotUsername   *string `json:"bot_username"`
		SessionBase64 string  `json:"session_base64"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(body.SessionBase64))
	if err != nil || len(raw) == 0 {
		writeError(w, http.StatusBadRequest, "invalid session_base64")
		return
	}
	bot := ""
	if body.BotUsername != nil {
		bot = *body.BotUsername
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	st, err := tg.ImportSession(ctx, body.APIID, body.APIHash, body.Phone, bot, raw)
	if err != nil {
		writeTelegramError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleTelegramLogout(w http.ResponseWriter, r *http.Request) {
	tg := s.requireTelegram(w)
	if tg == nil {
		return
	}
	if err := tg.Logout(r.Context()); err != nil {
		writeTelegramError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, tg.Status())
}

func (s *Server) handleTelegramChannels(w http.ResponseWriter, r *http.Request) {
	tg := s.requireTelegram(w)
	if tg == nil {
		return
	}
	channels, err := tg.Channels(r.Context())
	if err != nil {
		writeTelegramError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channels": channels})
}

func (s *Server) handleTelegramMedia(w http.ResponseWriter, r *http.Request) {
	tg := s.requireTelegram(w)
	if tg == nil {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid channel id")
		return
	}
	q := r.URL.Query()
	offsetID, _ := strconv.Atoi(q.Get("offset_id"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	query := strings.TrimSpace(q.Get("q"))
	var (
		items []telegram.Media
		next  int
	)
	if query != "" {
		items, next, err = tg.MediaSearch(r.Context(), id, query, offsetID, limit)
	} else {
		items, next, err = tg.Media(r.Context(), id, offsetID, limit)
	}
	if err != nil {
		writeTelegramError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":          items,
		"next_offset_id": next,
	})
}

func (s *Server) handleTelegramSearch(w http.ResponseWriter, r *http.Request) {
	tg := s.requireTelegram(w)
	if tg == nil {
		return
	}
	q := r.URL.Query()
	results, next, err := tg.Search(r.Context(), q.Get("q"), q.Get("offset"))
	if err != nil {
		writeTelegramError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"results":        results,
		"next_offset_id": next,
	})
}

// handleTelegramLink 解析 t.me 链接：帖子返回媒体，频道返回信息 + 最近媒体预览。
func (s *Server) handleTelegramLink(w http.ResponseWriter, r *http.Request) {
	tg := s.requireTelegram(w)
	if tg == nil {
		return
	}
	raw := strings.TrimSpace(r.URL.Query().Get("url"))
	if raw == "" {
		writeError(w, http.StatusBadRequest, "missing url")
		return
	}
	if len(raw) > 2048 {
		writeError(w, http.StatusBadRequest, "url too long")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	detail, err := tg.ResolveLink(ctx, raw)
	if err != nil {
		writeTelegramError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

// handleTelegramSubscriptions 返回本地订阅，并与当前已加入频道合并 joined 状态。
func (s *Server) handleTelegramSubscriptions(w http.ResponseWriter, r *http.Request) {
	tg := s.requireTelegram(w)
	if tg == nil {
		return
	}
	subs := listTelegramSubscriptions()
	channels, err := tg.Channels(r.Context())
	if err != nil {
		for i := range subs {
			subs[i].Joined = false
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"subscriptions": subs,
			"degraded":      true,
			"error":         err.Error(),
		})
		return
	}
	byID := make(map[int64]telegram.Channel, len(channels))
	for _, ch := range channels {
		byID[ch.ID] = ch
	}
	for i := range subs {
		ch, ok := byID[subs[i].ID]
		subs[i].Joined = ok
		if !ok {
			continue
		}
		if ch.Title != "" {
			subs[i].Title = ch.Title
		}
		if ch.Username != "" {
			subs[i].Username = ch.Username
		}
		if ch.Kind != "" {
			subs[i].Kind = ch.Kind
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"subscriptions": subs})
}

func (s *Server) handleTelegramSubscribe(w http.ResponseWriter, r *http.Request) {
	tg := s.requireTelegram(w)
	if tg == nil {
		return
	}
	var body struct {
		ChannelID int64  `json:"channel_id"`
		Username  string `json:"username"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	ref := strings.TrimSpace(body.Username)
	if ref == "" {
		if body.ChannelID <= 0 {
			writeError(w, http.StatusBadRequest, "channel_id or username required")
			return
		}
		ref = strconv.FormatInt(body.ChannelID, 10)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	info, err := tg.Channel(ctx, ref)
	if err != nil {
		writeTelegramError(w, err)
		return
	}
	if !info.Joined {
		writeError(w, http.StatusConflict, "尚未加入该频道，请先在详情页加入并订阅")
		return
	}
	sub := subscriptionFromChannel(info)
	if err := addTelegramSubscription(sub); err != nil {
		writeError(w, http.StatusInternalServerError, "订阅保存失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, sub)
}

func (s *Server) handleTelegramUnsubscribe(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid channel id")
		return
	}
	if err := removeTelegramSubscription(id); err != nil {
		writeError(w, http.StatusInternalServerError, "取消订阅失败: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func writeTelegramJoinBlock(w http.ResponseWriter, block *telegramJoinBlock) {
	secs := int(block.RetryAfter.Seconds())
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	writeJSON(w, http.StatusTooManyRequests, map[string]any{
		"error":               block.Message,
		"code":                block.Code,
		"retry_after_seconds": secs,
	})
}

// handleTelegramJoin 是唯一会改变账号成员关系的接口：必须显式 confirm。
func (s *Server) handleTelegramJoin(w http.ResponseWriter, r *http.Request) {
	tg := s.requireTelegram(w)
	if tg == nil {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid channel id")
		return
	}
	var body struct {
		Confirm  bool   `json:"confirm"`
		Username string `json:"username"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if !body.Confirm {
		writeError(w, http.StatusBadRequest, "加入频道需要显式确认")
		return
	}
	ref := strings.TrimSpace(body.Username)
	if ref == "" {
		ref = strconv.FormatInt(id, 10)
	}

	gate := s.joinGate()
	if block := gate.beginJoin(time.Now()); block != nil {
		writeTelegramJoinBlock(w, block)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	info, err := tg.JoinChannel(ctx, ref)
	if err != nil {
		var fw *telegram.FloodWaitError
		if errors.As(err, &fw) {
			gate.finishJoin(false, fw.Wait, time.Now())
			writeTelegramJoinBlock(w, &telegramJoinBlock{
				Code:       "flood_wait",
				Message:    fw.Error(),
				RetryAfter: fw.Wait,
			})
			return
		}
		gate.finishJoin(false, 0, time.Now())
		writeTelegramError(w, err)
		return
	}
	gate.finishJoin(true, 0, time.Now())

	resp := map[string]any{
		"channel": info,
		"quota":   gate.quota(time.Now()),
	}
	sub := subscriptionFromChannel(info)
	if serr := addTelegramSubscription(sub); serr != nil {
		resp["subscription_error"] = serr.Error()
	} else {
		resp["subscription"] = sub
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleTelegramJoinQuota(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.joinGate().quota(time.Now()))
}

func (s *Server) handleTelegramJoinConfig(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DailyLimit int `json:"daily_limit"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	gate := s.joinGate()
	if err := gate.setDailyLimit(body.DailyLimit, time.Now()); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, gate.quota(time.Now()))
}

func (s *Server) serveTelegramStream(w http.ResponseWriter, r *http.Request, stream *telegram.Stream) {
	w.Header().Set("Content-Type", stream.Mime)
	w.Header().Set("Content-Disposition", fmt.Sprintf("inline; filename*=UTF-8''%s", url.PathEscape(stream.Name)))
	w.Header().Set("Cache-Control", "private, max-age=3600")
	// 长视频可能远超 60s WriteTimeout；清除本次响应的写截止时间。
	s.clearRelayWriteDeadline(w)
	http.ServeContent(w, r, stream.Name, time.Time{}, stream.Reader)
}

func (s *Server) handleTelegramStream(w http.ResponseWriter, r *http.Request) {
	tg := s.requireTelegram(w)
	if tg == nil {
		return
	}
	token := r.PathValue("token")
	if token == "" {
		writeError(w, http.StatusBadRequest, "missing token")
		return
	}
	stream, err := tg.OpenStream(r.Context(), token)
	if err != nil {
		writeTelegramError(w, err)
		return
	}
	s.serveTelegramStream(w, r, stream)
}

func (s *Server) handleTelegramThumb(w http.ResponseWriter, r *http.Request) {
	tg := s.requireTelegram(w)
	if tg == nil {
		return
	}
	stream, err := tg.OpenThumb(r.Context(), r.PathValue("token"))
	if err != nil {
		writeTelegramError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=86400")
	s.clearRelayWriteDeadline(w)
	http.ServeContent(w, r, stream.Name, time.Time{}, stream.Reader)
}
