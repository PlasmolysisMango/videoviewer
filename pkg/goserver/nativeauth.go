package goserver

import (
	"crypto/sha256"
	"crypto/subtle"
	"net"
	"net/http"
)

// nativeOnly accepts requests only from native clients: loopback peers and no
// browser origin markers. It protects endpoints that expose login material.
func nativeOnly(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackPeer(r.RemoteAddr) {
			writeError(w, http.StatusForbidden, "loopback-only")
			return
		}
		if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
			writeError(w, http.StatusForbidden, "browser requests not allowed")
			return
		}
		next(w, r)
	}
}

// nativeToken additionally requires the per-install X-VV-Local-Token header.
func (s *Server) nativeToken(next http.HandlerFunc) http.HandlerFunc {
	return nativeOnly(func(w http.ResponseWriter, r *http.Request) {
		given := sha256.Sum256([]byte(r.Header.Get(localTokenHeader)))
		want := sha256.Sum256([]byte(s.localToken))
		if s.localToken == "" || subtle.ConstantTimeCompare(given[:], want[:]) != 1 {
			writeError(w, http.StatusUnauthorized, "local token required")
			return
		}
		next(w, r)
	})
}

func isLoopbackPeer(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
