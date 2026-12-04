package goserver

import (
	"crypto/rand"
	"encoding/base64"
	"log"
	"os"
	"path/filepath"
	"strings"
)

const localTokenHeader = "X-VV-Local-Token"

// ensureLocalToken loads (or creates) the per-install capability token that
// native clients must present on sync/auth endpoints. Loopback alone is not a
// security boundary.
func (s *Server) ensureLocalToken() {
	dir, err := storageDir()
	if err != nil {
		log.Printf("goserver: local token disabled: %v", err)
		return
	}
	path := filepath.Join(dir, "local_api.token")
	token := ""
	if data, err := os.ReadFile(path); err == nil {
		token = strings.TrimSpace(string(data))
	}
	if !validLocalToken(token) {
		var raw [32]byte
		if _, err := rand.Read(raw[:]); err != nil {
			log.Printf("goserver: local token generate: %v", err)
			return
		}
		token = base64.RawURLEncoding.EncodeToString(raw[:])
		if err := os.MkdirAll(dir, 0o700); err != nil {
			log.Printf("goserver: local token dir: %v", err)
			return
		}
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, []byte(token+"\n"), 0o600); err != nil {
			log.Printf("goserver: local token write: %v", err)
			return
		}
		if err := os.Rename(tmp, path); err != nil {
			os.Remove(tmp)
			log.Printf("goserver: local token rename: %v", err)
			return
		}
	} else {
		_ = os.Chmod(path, 0o600)
	}
	s.localToken = token
}

func validLocalToken(token string) bool {
	if len(token) < 16 || len(token) > 128 {
		return false
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_'
		if !ok {
			return false
		}
	}
	return true
}
