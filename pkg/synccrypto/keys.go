package synccrypto

import (
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "embed"
)

//go:embed embedded_pubkey.json
var embeddedPubJSON []byte

// PublicKeyFile is the on-disk public key form compiled into clients.
type PublicKeyFile struct {
	KID       string `json:"kid"`
	PublicKey string `json:"public_key"`
}

// PrivateKeyFile is the server-only private key form.
type PrivateKeyFile struct {
	KID        string `json:"kid"`
	PrivateKey string `json:"private_key"`
}

// NewKeyPair generates an X25519 key pair and a stable short key id.
func NewKeyPair() (kid string, priv *ecdh.PrivateKey, pub *ecdh.PublicKey, err error) {
	priv, err = ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", nil, nil, err
	}
	pub = priv.PublicKey()
	sum := sha256.Sum256(pub.Bytes())
	kid = hex.EncodeToString(sum[:6])
	return kid, priv, pub, nil
}

func publicFileBytes(kid string, pub *ecdh.PublicKey) ([]byte, error) {
	return json.Marshal(PublicKeyFile{KID: kid, PublicKey: b64.EncodeToString(pub.Bytes())})
}

func privateFileBytes(kid string, priv *ecdh.PrivateKey) ([]byte, error) {
	return json.Marshal(PrivateKeyFile{KID: kid, PrivateKey: b64.EncodeToString(priv.Bytes())})
}

// WritePublicFile writes the public key as JSON (0644).
func WritePublicFile(path, kid string, pub *ecdh.PublicKey) error {
	data, err := publicFileBytes(kid, pub)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// WritePrivateKey writes a server private key atomically with 0600.
func WritePrivateKey(dir, kid string, priv *ecdh.PrivateKey) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	data, err := privateFileBytes(kid, priv)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, kid+".json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return "", err
	}
	return path, nil
}

// LoadPrivateKeys loads every <kid>.json in dir.
func LoadPrivateKeys(dir string) (map[string]*ecdh.PrivateKey, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	out := make(map[string]*ecdh.PrivateKey, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		var f PrivateKeyFile
		if err := json.Unmarshal(data, &f); err != nil {
			return nil, fmt.Errorf("parse key %s: %w", entry.Name(), err)
		}
		if f.KID == "" {
			f.KID = strings.TrimSuffix(entry.Name(), ".json")
		}
		raw, err := b64.DecodeString(f.PrivateKey)
		if err != nil {
			return nil, fmt.Errorf("decode key %s: %w", entry.Name(), err)
		}
		key, err := ecdh.X25519().NewPrivateKey(raw)
		if err != nil {
			return nil, fmt.Errorf("invalid key %s: %w", entry.Name(), err)
		}
		out[f.KID] = key
	}
	return out, nil
}

// LoadPublicFile parses a public key JSON file.
func LoadPublicFile(path string) (kid string, pub *ecdh.PublicKey, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", nil, err
	}
	var f PublicKeyFile
	if err := json.Unmarshal(data, &f); err != nil {
		return "", nil, err
	}
	raw, err := b64.DecodeString(f.PublicKey)
	if err != nil {
		return "", nil, err
	}
	pub, err = ecdh.X25519().NewPublicKey(raw)
	if err != nil {
		return "", nil, err
	}
	if f.KID == "" {
		return "", nil, errors.New("synccrypto: public key missing kid")
	}
	return f.KID, pub, nil
}

// EmbeddedPublic returns the application-embedded recipient public key.
func EmbeddedPublic() (*ecdh.PublicKey, string, error) {
	var f PublicKeyFile
	if err := json.Unmarshal(embeddedPubJSON, &f); err != nil {
		return nil, "", fmt.Errorf("synccrypto: embedded public key: %w", err)
	}
	if f.KID == "" {
		return nil, "", errors.New("synccrypto: embedded public key missing kid")
	}
	raw, err := b64.DecodeString(f.PublicKey)
	if err != nil {
		return nil, "", fmt.Errorf("synccrypto: embedded public key: %w", err)
	}
	pub, err := ecdh.X25519().NewPublicKey(raw)
	if err != nil {
		return nil, "", fmt.Errorf("synccrypto: embedded public key: %w", err)
	}
	return pub, f.KID, nil
}
