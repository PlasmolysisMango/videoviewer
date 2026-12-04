package goserver

import "net/http"

// handleAuthStatus reports whether the backend has a JavDB session, without
// exposing any credential. The Flutter layer uses it after sync to reflect a
// restored login.
func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	cookie, token := s.javdb.Session()
	s.mu.Lock()
	username := s.username
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"logged_in": cookie != "" || token != "",
		"username":  username,
	})
}
