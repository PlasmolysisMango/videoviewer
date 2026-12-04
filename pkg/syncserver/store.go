package syncserver

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"videoviewer/pkg/syncproto"
)

// ErrTooLarge is returned when a user's data would exceed the configured quota.
var ErrTooLarge = errors.New("syncserver: user data exceeds quota")

type storedRecord struct {
	Key    string              `json:"k"`
	T      int64               `json:"t"`
	Del    bool                `json:"del,omitempty"`
	Value  json.RawMessage     `json:"v,omitempty"`
	Enc    *syncproto.Envelope `json:"e,omitempty"`
	Rev    int64               `json:"r,omitempty"`
	Device string              `json:"dev,omitempty"`
}

type userFile struct {
	UID       string                              `json:"uid"`
	Rev       int64                               `json:"rev"`
	FirstDone bool                                `json:"first_done"`
	Records   map[string]map[string]*storedRecord `json:"records"`
}

// Store persists per-user sync state as JSON files with per-user locking.
type Store struct {
	dir   string
	mu    sync.Mutex
	users map[string]*userState
}

type userState struct {
	mu     sync.Mutex
	loaded bool
	file   *userFile
}

// NewStore creates the data directory if needed.
func NewStore(dir string) (*Store, error) {
	if dir == "" {
		return nil, errors.New("syncserver: empty store dir")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Store{dir: dir, users: make(map[string]*userState)}, nil
}

func (s *Store) state(uid string) *userState {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.users[uid]
	if st == nil {
		st = &userState{}
		s.users[uid] = st
	}
	return st
}

func (s *Store) path(uid string) string {
	sum := sha256.Sum256([]byte(uid))
	return filepath.Join(s.dir, hex.EncodeToString(sum[:])+".json")
}

// Update runs fn against a copy of the user's state, checks quotas, then
// atomically persists the result. fn errors leave the stored state untouched.
func (s *Store) Update(uid string, fn func(*userFile) error) error {
	st := s.state(uid)
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.loaded {
		f, err := s.load(uid)
		if err != nil {
			return err
		}
		st.file = f
		st.loaded = true
	}
	work := cloneUserFile(st.file)
	if err := fn(work); err != nil {
		return err
	}
	data, err := encodeChecked(work)
	if err != nil {
		return err
	}
	if err := writeAtomic(s.path(uid), data); err != nil {
		return err
	}
	st.file = work
	return nil
}

func (s *Store) load(uid string) (*userFile, error) {
	data, err := os.ReadFile(s.path(uid))
	if err != nil {
		if os.IsNotExist(err) {
			return &userFile{UID: uid, Records: make(map[string]map[string]*storedRecord)}, nil
		}
		return nil, err
	}
	if len(data) == 0 {
		return &userFile{UID: uid, Records: make(map[string]map[string]*storedRecord)}, nil
	}
	var f userFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("syncserver: corrupt user file: %w", err)
	}
	if f.UID == "" {
		f.UID = uid
	}
	if f.UID != uid {
		return nil, errors.New("syncserver: user file uid mismatch")
	}
	if f.Records == nil {
		f.Records = make(map[string]map[string]*storedRecord)
	}
	for dataset, records := range f.Records {
		for key, rec := range records {
			if rec == nil {
				return nil, fmt.Errorf("syncserver: nil record for %s/%s", dataset, key)
			}
			if rec.Key == "" {
				rec.Key = key
			}
			if rec.Key != key {
				return nil, fmt.Errorf("syncserver: record key mismatch for %s/%s", dataset, key)
			}
		}
	}
	return &f, nil
}

func encodeChecked(f *userFile) ([]byte, error) {
	count := 0
	for _, records := range f.Records {
		count += len(records)
	}
	if count > syncproto.MaxUserRecords {
		return nil, ErrTooLarge
	}
	data, err := json.Marshal(f)
	if err != nil {
		return nil, err
	}
	if len(data) > syncproto.MaxUserBytes {
		return nil, ErrTooLarge
	}
	return data, nil
}

func writeAtomic(path string, data []byte) error {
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

func cloneUserFile(f *userFile) *userFile {
	out := &userFile{
		UID:       f.UID,
		Rev:       f.Rev,
		FirstDone: f.FirstDone,
		Records:   make(map[string]map[string]*storedRecord, len(f.Records)),
	}
	for dataset, records := range f.Records {
		cp := make(map[string]*storedRecord, len(records))
		for key, rec := range records {
			cp[key] = cloneRecord(rec)
		}
		out.Records[dataset] = cp
	}
	return out
}

func cloneRecord(rec *storedRecord) *storedRecord {
	if rec == nil {
		return nil
	}
	out := *rec
	if rec.Value != nil {
		out.Value = append(json.RawMessage(nil), rec.Value...)
	}
	if rec.Enc != nil {
		env := *rec.Enc
		out.Enc = &env
	}
	return &out
}
