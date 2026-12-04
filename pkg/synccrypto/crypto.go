package synccrypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"

	"videoviewer/pkg/syncproto"
)

const hkdfInfo = "videoviewer-sync-v1"

var b64 = base64.RawURLEncoding

// BuildAAD binds a ciphertext to its user, dataset, key, timestamp and key id.
// Length prefixes keep the concatenation unambiguous even though subscription
// keys contain '|'.
func BuildAAD(uid, dataset, key string, updatedAt int64, kid string) []byte {
	return []byte(fmt.Sprintf("vv1|%d:%s|%d:%s|%d:%s|%d|%s",
		len(uid), uid, len(dataset), dataset, len(key), key, updatedAt, kid))
}

func deriveKey(shared []byte) ([]byte, error) {
	return hkdf.Key(sha256.New, shared, nil, hkdfInfo, 32)
}

// SealWithPublic encrypts plaintext to a recipient X25519 public key using an
// ephemeral key pair, HKDF-SHA256 and AES-256-GCM.
func SealWithPublic(pub *ecdh.PublicKey, kid string, plaintext, aad []byte) (*syncproto.Envelope, error) {
	if pub == nil {
		return nil, fmt.Errorf("synccrypto: nil public key")
	}
	if kid == "" {
		return nil, fmt.Errorf("synccrypto: empty kid")
	}
	eph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	shared, err := eph.ECDH(pub)
	if err != nil {
		return nil, err
	}
	key, err := deriveKey(shared)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	ct := gcm.Seal(nil, nonce, plaintext, aad)
	return &syncproto.Envelope{
		KID:   kid,
		Eph:   b64.EncodeToString(eph.PublicKey().Bytes()),
		Nonce: b64.EncodeToString(nonce),
		CT:    b64.EncodeToString(ct),
	}, nil
}

// Seal encrypts with the embedded application public key.
func Seal(plaintext, aad []byte) (*syncproto.Envelope, error) {
	pub, kid, err := EmbeddedPublic()
	if err != nil {
		return nil, err
	}
	return SealWithPublic(pub, kid, plaintext, aad)
}

// OpenWithPrivate decrypts an envelope using the server's private key.
func OpenWithPrivate(priv *ecdh.PrivateKey, ephB64, nonceB64, ctB64 string, aad []byte) ([]byte, error) {
	if priv == nil {
		return nil, fmt.Errorf("synccrypto: nil private key")
	}
	ephBytes, err := b64.DecodeString(ephB64)
	if err != nil {
		return nil, fmt.Errorf("synccrypto: bad eph: %w", err)
	}
	eph, err := ecdh.X25519().NewPublicKey(ephBytes)
	if err != nil {
		return nil, fmt.Errorf("synccrypto: bad eph key: %w", err)
	}
	shared, err := priv.ECDH(eph)
	if err != nil {
		return nil, err
	}
	key, err := deriveKey(shared)
	if err != nil {
		return nil, err
	}
	nonce, err := b64.DecodeString(nonceB64)
	if err != nil {
		return nil, fmt.Errorf("synccrypto: bad nonce: %w", err)
	}
	ct, err := b64.DecodeString(ctB64)
	if err != nil {
		return nil, fmt.Errorf("synccrypto: bad ciphertext: %w", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(nonce) != gcm.NonceSize() {
		return nil, fmt.Errorf("synccrypto: bad nonce length")
	}
	return gcm.Open(nil, nonce, ct, aad)
}
