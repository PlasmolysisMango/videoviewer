package telegram

import (
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"
)

// Credentials is the syncable subset of the Telegram login state. Proxy is
// device-local and deliberately excluded.
type Credentials struct {
	APIID         int    `json:"api_id,omitempty"`
	APIHash       string `json:"api_hash,omitempty"`
	Phone         string `json:"phone,omitempty"`
	BotUsername   string `json:"bot_username,omitempty"`
	SessionBase64 string `json:"session_base64,omitempty"`
}

// CredentialsSnapshot returns the current login material and the newest
// config/session file mtime. It never starts a client or verifies the session.
func (m *Manager) CredentialsSnapshot() (Credentials, time.Time, error) {
	m.mu.Lock()
	cfg := m.cfg
	m.mu.Unlock()

	out := Credentials{
		APIID:       cfg.APIID,
		APIHash:     cfg.APIHash,
		Phone:       cfg.Phone,
		BotUsername: cfg.BotUsername,
	}
	var latest time.Time
	for _, path := range []string{m.configPath(), m.sessionPath()} {
		if info, err := os.Stat(path); err == nil && info.ModTime().After(latest) {
			latest = info.ModTime()
		}
	}
	session, err := os.ReadFile(m.sessionPath())
	if err != nil {
		if !os.IsNotExist(err) {
			return Credentials{}, time.Time{}, err
		}
	} else {
		out.SessionBase64 = base64.StdEncoding.EncodeToString(session)
	}
	if out.APIID <= 0 && out.SessionBase64 == "" {
		return Credentials{}, time.Time{}, nil
	}
	if latest.IsZero() {
		latest = time.Now()
	}
	return out, latest, nil
}

// RestoreSession replaces the stored session and config without connecting to
// Telegram. The device-local proxy setting is preserved.
func (m *Manager) RestoreSession(apiID int, apiHash, phone, botUsername string, sessionData []byte) error {
	apiHash = strings.TrimSpace(apiHash)
	if apiID <= 0 || apiHash == "" {
		return ErrNotConfigured
	}
	if len(sessionData) == 0 {
		return fmt.Errorf("telegram: 会话文件为空")
	}
	if len(sessionData) > maxImportSessionBytes {
		return fmt.Errorf("telegram: 会话文件过大")
	}
	phone = strings.TrimSpace(phone)
	bot := normalizeBot(botUsername)
	if len(apiHash) > 256 || len(phone) > 64 || len(bot) > 64 {
		return fmt.Errorf("telegram: 登录信息不合法")
	}

	m.loginMu.Lock()
	defer m.loginMu.Unlock()

	m.mu.Lock()
	prevCfg := m.cfg
	m.mu.Unlock()
	m.stopClient()

	cfg := Config{
		APIID:       apiID,
		APIHash:     apiHash,
		Phone:       phone,
		BotUsername: bot,
		Proxy:       prevCfg.Proxy,
	}
	if cfg.Phone == "" {
		cfg.Phone = prevCfg.Phone
	}
	if cfg.BotUsername == "" {
		cfg.BotUsername = prevCfg.BotUsername
	}
	if err := writeFileAtomic(m.sessionPath(), sessionData, 0o600); err != nil {
		return err
	}
	m.mu.Lock()
	m.cfg = cfg
	m.auth = false
	m.self = nil
	m.stage = ""
	m.phone = ""
	m.hash = ""
	m.loginAt = time.Time{}
	m.runErr = nil
	m.mu.Unlock()
	if err := m.persistConfig(); err != nil {
		return err
	}
	m.clearCaches()
	return nil
}

// ClearCredentials stops the client and removes the stored session/config.
func (m *Manager) ClearCredentials() error {
	m.loginMu.Lock()
	defer m.loginMu.Unlock()

	m.stopClient()
	var errs []error
	for _, path := range []string{m.sessionPath(), m.configPath()} {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	m.mu.Lock()
	m.cfg = Config{}
	m.auth = false
	m.self = nil
	m.stage = ""
	m.phone = ""
	m.hash = ""
	m.loginAt = time.Time{}
	m.runErr = nil
	m.mu.Unlock()
	m.clearCaches()
	if len(errs) > 0 {
		log.Printf("telegram: clear credentials: %v", errs)
	}
	return errors.Join(errs...)
}
