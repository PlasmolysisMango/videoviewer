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
	LoginStart(ctx context.Context, apiID int, apiHash, phone string) error
	LoginCode(ctx context.Context, code string) error
	LoginPassword(ctx context.Context, password string) error
	ImportSession(ctx context.Context, apiID int, apiHash, phone, botUsername string, sessionData []byte) (telegram.Status, error)
	Logout(ctx context.Context) error
	Channels(ctx context.Context) ([]telegram.Channel, error)
	Media(ctx context.Context, channelID int64, offsetID, limit int) ([]telegram.Media, int, error)
	Search(ctx context.Context, query, offset string) ([]telegram.SearchResult, string, error)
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
	case errors.Is(err, telegram.ErrTokenNotFound), errors.Is(err, telegram.ErrNoMedia):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, telegram.ErrBotMissing):
		writeError(w, http.StatusBadRequest, err.Error())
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
	items, next, err := tg.Media(r.Context(), id, offsetID, limit)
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
