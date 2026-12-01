package goserver

import (
	"encoding/base64"
	"testing"
	"time"
)

func TestJWTExpiry(t *testing.T) {
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"exp":1700000000}`))
	token := "eyJhbGciOiJIUzI1NiJ9." + payload + ".sig"
	exp, ok := jwtExpiry(token)
	if !ok {
		t.Fatal("jwtExpiry: expected exp claim to parse")
	}
	if exp.Unix() != 1700000000 {
		t.Fatalf("jwtExpiry: got %v, want 1700000000", exp.Unix())
	}

	exp, ok = jwtExpiry("Bearer " + token)
	if !ok || !exp.Equal(time.Unix(1700000000, 0)) {
		t.Fatalf("jwtExpiry with Bearer prefix: got %v ok=%v", exp, ok)
	}

	for _, bad := range []string{"", "not-a-jwt", "a.b", "x." + payload} {
		if _, ok := jwtExpiry(bad); ok {
			t.Fatalf("jwtExpiry(%q): expected failure", bad)
		}
	}
}
