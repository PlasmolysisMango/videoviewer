package goserver

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

var errSyncStateCorrupt = errors.New("sync state corrupt")

// syncDatasetState tracks last-synced fingerprints for one backend dataset.
// Seen maps item keys to HMACs; Pending holds local deletions awaiting a
// successful push.
type syncDatasetState struct {
	Seen    map[string]string `json:"seen,omitempty"`
	Times   map[string]int64  `json:"times,omitempty"`
	Pending map[string]int64  `json:"pending,omitempty"`
}

type syncState struct {
	UID         string                       `json:"uid,omitempty"`
	PortalBase  string                       `json:"portal_base,omitempty"`
	Revision    int64                        `json:"revision"`
	FirstDone   bool                         `json:"first_done"`
	LastAt      int64                        `json:"last_at,omitempty"`
	SnapshotKey string                       `json:"snapshot_key,omitempty"`
	Datasets    map[string]*syncDatasetState `json:"datasets,omitempty"`
}

func syncStateFile() (string, error) {
	dir, err := storageDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "sync_state.json"), nil
}

func loadSyncState() (*syncState, error) {
	path, err := syncStateFile()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &syncState{Datasets: map[string]*syncDatasetState{}}, nil
		}
		return nil, err
	}
	var st syncState
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("%w: %v", errSyncStateCorrupt, err)
	}
	if st.Datasets == nil {
		st.Datasets = map[string]*syncDatasetState{}
	}
	return &st, nil
}

func saveSyncState(st *syncState) error {
	path, err := syncStateFile()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

func newSyncState(uid, portalBase string) (*syncState, error) {
	st := &syncState{
		UID:        uid,
		PortalBase: portalBase,
		Datasets:   map[string]*syncDatasetState{},
	}
	return st, st.ensureKey()
}

func (st *syncState) ensureKey() error {
	if st.SnapshotKey != "" {
		return nil
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return err
	}
	st.SnapshotKey = base64.RawURLEncoding.EncodeToString(raw[:])
	return nil
}

func (st *syncState) dataset(name string) *syncDatasetState {
	if st.Datasets == nil {
		st.Datasets = map[string]*syncDatasetState{}
	}
	ds := st.Datasets[name]
	if ds == nil {
		ds = &syncDatasetState{}
		st.Datasets[name] = ds
	}
	if ds.Seen == nil {
		ds.Seen = map[string]string{}
	}
	if ds.Times == nil {
		ds.Times = map[string]int64{}
	}
	if ds.Pending == nil {
		ds.Pending = map[string]int64{}
	}
	return ds
}

func (st *syncState) hashValue(dataset, key string, value []byte) string {
	keyBytes, err := base64.RawURLEncoding.DecodeString(st.SnapshotKey)
	if err != nil {
		return ""
	}
	mac := hmac.New(sha256.New, keyBytes)
	mac.Write([]byte(dataset))
	mac.Write([]byte{0})
	mac.Write([]byte(key))
	mac.Write([]byte{0})
	mac.Write(value)
	return hex.EncodeToString(mac.Sum(nil))
}

func (st *syncState) markLive(dataset, key, hash string, at int64) {
	ds := st.dataset(dataset)
	ds.Seen[key] = hash
	ds.Times[key] = at
	delete(ds.Pending, key)
}

func (st *syncState) markDeleted(dataset, key string) {
	ds := st.dataset(dataset)
	delete(ds.Seen, key)
	delete(ds.Times, key)
	delete(ds.Pending, key)
}
