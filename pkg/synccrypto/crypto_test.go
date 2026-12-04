package synccrypto

import (
	"bytes"
	"testing"
)

func TestSealOpenRoundTrip(t *testing.T) {
	kid, priv, pub, err := NewKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	aad := BuildAAD("u_1", "credentials.telegram", "default", 123, kid)
	env, err := SealWithPublic(pub, kid, []byte(`{"x":1}`), aad)
	if err != nil {
		t.Fatal(err)
	}
	got, err := OpenWithPrivate(priv, env.Eph, env.Nonce, env.CT, aad)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, []byte(`{"x":1}`)) {
		t.Fatalf("round trip mismatch: %q", got)
	}
}

func TestOpenRejectsWrongAAD(t *testing.T) {
	kid, priv, pub, err := NewKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	aad := BuildAAD("u_1", "credentials.cf", "host", 1, kid)
	env, err := SealWithPublic(pub, kid, []byte("secret"), aad)
	if err != nil {
		t.Fatal(err)
	}
	wrong := BuildAAD("u_2", "credentials.cf", "host", 1, kid)
	if _, err := OpenWithPrivate(priv, env.Eph, env.Nonce, env.CT, wrong); err == nil {
		t.Fatal("expected auth failure for wrong AAD")
	}
}

func TestOpenRejectsTamperedCiphertext(t *testing.T) {
	kid, priv, pub, err := NewKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	aad := BuildAAD("u_1", "credentials.javdb", "default", 1, kid)
	env, err := SealWithPublic(pub, kid, []byte("secret"), aad)
	if err != nil {
		t.Fatal(err)
	}
	env.CT = "AAAA" + env.CT
	if _, err := OpenWithPrivate(priv, env.Eph, env.Nonce, env.CT, aad); err == nil {
		t.Fatal("expected auth failure for tampered ciphertext")
	}
}

func TestEmbeddedPublicParses(t *testing.T) {
	pub, kid, err := EmbeddedPublic()
	if err != nil {
		t.Fatal(err)
	}
	if pub == nil || kid == "" {
		t.Fatal("missing embedded public key")
	}
}
