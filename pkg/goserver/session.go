package goserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// persistedSession caches the JavDB auth material so a login survives server
// restarts (the mobile-API JWT and web cookie live only in memory otherwise).
// Username/Password enable the server to re-login automatically when the JWT
// expires (all four fields are secrets: the file is written with 0600
// permissions and must never be committed or logged).
type persistedSession struct {
	Cookie   string `json:"cookie,omitempty"`
	AppToken string `json:"app_token,omitempty"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
}

// sessionFile returns the session cache path (<data>/session.json), where
// <data> is the configured data dir or ~/.videoviewer on desktop.
func sessionFile() (string, error) {
	dir, err := storageDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "session.json"), nil
}

// loadSession reads the persisted session (auth material + saved credentials
// for auto re-login). Absent or corrupt files are treated as anonymous: a
// stale cache must never block startup.
func loadSession() (cookie, appToken, username, password string) {
	path, err := sessionFile()
	if err != nil {
		return "", "", "", ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", "", "", ""
	}
	var ps persistedSession
	if err := json.Unmarshal(data, &ps); err != nil {
		log.Printf("goserver: ignoring corrupt session cache: %v", err)
		return "", "", "", ""
	}
	return ps.Cookie, ps.AppToken, ps.Username, ps.Password
}

// saveSession persists the session atomically (temp file + rename).
func saveSession(cookie, appToken, username, password string) {
	if cookie == "" && appToken == "" && username == "" && password == "" {
		return
	}
	path, err := sessionFile()
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	data, _ := json.Marshal(persistedSession{
		Cookie: cookie, AppToken: appToken, Username: username, Password: password,
	})
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		log.Printf("goserver: save session: %v", err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		log.Printf("goserver: save session: %v", err)
	}
}

// clearSession drops the persisted session (logout).
func clearSession() {
	path, err := sessionFile()
	if err != nil {
		return
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		log.Printf("goserver: clear session: %v", err)
	}
}

// authRetryInterval throttles proactive re-login attempts while they keep
// failing (wrong password, upstream outage), so every request does not stall
// on a doomed login round-trip.
const authRetryInterval = 5 * time.Minute

// jwtExpiry decodes the "exp" claim of a JWT. Signature verification is the
// upstream's job; this only decides whether the session we hold is due for a
// proactive refresh.
func jwtExpiry(token string) (time.Time, bool) {
	parts := strings.Split(strings.TrimPrefix(strings.TrimSpace(token), "Bearer "), ".")
	if len(parts) != 3 {
		return time.Time{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		if payload, err = base64.URLEncoding.DecodeString(parts[1]); err != nil {
			return time.Time{}, false
		}
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil || claims.Exp <= 0 {
		return time.Time{}, false
	}
	return time.Unix(claims.Exp, 0), true
}

// refreshSessionIfExpired re-logins ahead of a request when the app JWT has
// expired or is missing. The app API now requires a session for detail and
// magnet endpoints; without this, javdb silently falls back to HTML scraping,
// which is several times slower and fails entirely when mirrors are blocked.
func (s *Server) refreshSessionIfExpired(ctx context.Context) {
	s.mu.Lock()
	hasCreds := s.username != "" && s.password != ""
	s.mu.Unlock()
	if !hasCreds {
		return
	}
	_, token := s.javdb.Session()
	if exp, ok := jwtExpiry(token); ok && time.Now().Before(exp.Add(-2*time.Minute)) {
		return
	}

	s.authMu.Lock()
	defer s.authMu.Unlock()
	if time.Since(s.authTriedAt) < authRetryInterval {
		return
	}
	s.authTriedAt = time.Now()
	if err := s.relogin(ctx); err != nil {
		log.Printf("goserver: proactive re-login failed: %v", err)
	}
}
