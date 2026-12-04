package goserver

import (
	"encoding/base64"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"videoviewer/pkg/av"
	"videoviewer/pkg/subsync"
	"videoviewer/pkg/syncproto"
	"videoviewer/pkg/telegram"
)

// telegramCredentials is the optional offline credential API implemented by
// telegram.Manager. Defined here so fake TelegramService implementations used
// by handler tests do not need to grow.
type telegramCredentials interface {
	CredentialsSnapshot() (telegram.Credentials, time.Time, error)
	RestoreSession(apiID int, apiHash, phone, botUsername string, sessionData []byte) error
	ClearCredentials() error
}

type syncLocalItem struct {
	Key   string
	T     int64
	Value json.RawMessage
}

type syncMark struct {
	Dataset string
	Key     string
	Hash    string
	T       int64
	Del     bool
}

type syncApplyResult struct {
	AuthChanged     bool
	TelegramRestart bool
	Warning         string
}

func fileMTimeMillis(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.ModTime().UnixMilli()
}

// collectBackendChanges diffs local backend storage against the last-synced
// fingerprints. It returns records to push plus marks to commit only after the
// push succeeds (so failures retry).
func (s *Server) collectBackendChanges(st *syncState, skipCredentials bool) ([]syncproto.Record, []syncMark, error) {
	now := syncproto.NowMillis()
	var records []syncproto.Record
	var marks []syncMark

	addList := func(dataset string, items []syncLocalItem) {
		ds := st.dataset(dataset)
		current := make(map[string]syncLocalItem, len(items))
		keys := make([]string, 0, len(items))
		for _, it := range items {
			current[it.Key] = it
			keys = append(keys, it.Key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			it := current[key]
			hash := st.hashValue(dataset, key, it.Value)
			if ds.Seen[key] == hash {
				if _, pending := ds.Pending[key]; !pending {
					continue
				}
			}
			at := it.T
			if at <= 0 {
				at = now
			}
			records = append(records, syncproto.Record{Dataset: dataset, Key: key, T: at, Value: it.Value})
			marks = append(marks, syncMark{Dataset: dataset, Key: key, Hash: hash, T: at})
		}
		gone := make([]string, 0, len(ds.Seen))
		for key := range ds.Seen {
			if _, ok := current[key]; !ok {
				gone = append(gone, key)
			}
		}
		sort.Strings(gone)
		for _, key := range gone {
			at := ds.Pending[key]
			if at <= 0 {
				at = now
			}
			records = append(records, syncproto.Record{Dataset: dataset, Key: key, T: at, Del: true})
			marks = append(marks, syncMark{Dataset: dataset, Key: key, T: at, Del: true})
		}
	}

	addFile := func(dataset, key string, value []byte, at int64) {
		if value == nil {
			addList(dataset, nil)
			return
		}
		addList(dataset, []syncLocalItem{{Key: key, T: at, Value: value}})
	}

	subs := listSubscriptions()
	subItems := make([]syncLocalItem, 0, len(subs))
	for _, sub := range subs {
		data, err := json.Marshal(sub)
		if err != nil {
			return nil, nil, err
		}
		subItems = append(subItems, syncLocalItem{Key: subKey(sub), Value: data})
	}
	addList(syncproto.DatasetSubscriptions, subItems)

	tgSubs := loadTelegramSubscriptions()
	tgItems := make([]syncLocalItem, 0, len(tgSubs))
	for _, sub := range tgSubs {
		data, err := json.Marshal(sub)
		if err != nil {
			return nil, nil, err
		}
		tgItems = append(tgItems, syncLocalItem{Key: strconv.FormatInt(sub.ID, 10), Value: data})
	}
	addList(syncproto.DatasetTelegramChannels, tgItems)

	if s.sync != nil && s.syncSettingsPath != "" {
		if _, err := os.Stat(s.syncSettingsPath); err == nil {
			data, err := json.Marshal(s.sync.Settings())
			if err != nil {
				return nil, nil, err
			}
			addFile(syncproto.DatasetSubsyncSettings, "default", data, fileMTimeMillis(s.syncSettingsPath))
		} else if os.IsNotExist(err) {
			addFile(syncproto.DatasetSubsyncSettings, "default", nil, 0)
		} else {
			return nil, nil, err
		}
	}

	if !skipCredentials {
		if path, err := sessionFile(); err == nil {
			if _, statErr := os.Stat(path); statErr == nil {
				cookie, appToken, username, password := loadSession()
				if cookie != "" || appToken != "" || username != "" || password != "" {
					data, err := json.Marshal(persistedSession{
						Cookie: cookie, AppToken: appToken, Username: username, Password: password,
					})
					if err != nil {
						return nil, nil, err
					}
					addFile(syncproto.DatasetJavDBCredentials, "default", data, fileMTimeMillis(path))
				} else {
					addFile(syncproto.DatasetJavDBCredentials, "default", nil, 0)
				}
			} else if os.IsNotExist(statErr) {
				addFile(syncproto.DatasetJavDBCredentials, "default", nil, 0)
			} else {
				return nil, nil, statErr
			}
		}

		if snap, ok := s.tg.(telegramCredentials); ok {
			creds, at, err := snap.CredentialsSnapshot()
			if err != nil {
				log.Printf("goserver: sync telegram credentials snapshot: %v", err)
			} else if creds.APIID > 0 && creds.SessionBase64 != "" {
				data, merr := json.Marshal(creds)
				if merr != nil {
					return nil, nil, merr
				}
				t := at.UnixMilli()
				if t <= 0 {
					t = now
				}
				addFile(syncproto.DatasetTelegramCredentials, "default", data, t)
			} else {
				addFile(syncproto.DatasetTelegramCredentials, "default", nil, 0)
			}
		}

		if s.cfStore != nil {
			all := s.cfStore.All()
			cfFileT := int64(0)
			if dir, err := storageDir(); err == nil {
				cfFileT = fileMTimeMillis(filepath.Join(dir, "cf_cookies.json"))
			}
			cfItems := make([]syncLocalItem, 0, len(all))
			for host, cred := range all {
				data, err := json.Marshal(cred)
				if err != nil {
					return nil, nil, err
				}
				at := cred.UpdatedAt.UnixMilli()
				if at <= 0 {
					at = cfFileT
				}
				cfItems = append(cfItems, syncLocalItem{Key: host, T: at, Value: data})
			}
			addList(syncproto.DatasetCFCredentials, cfItems)
		}
	}

	return records, marks, nil
}

// applyBackendRecord writes one remote backend record locally and updates its
// fingerprint. Flutter-owned datasets are handled by the app, not here.
func (s *Server) applyBackendRecord(st *syncState, rec syncproto.Record) (syncApplyResult, error) {
	var res syncApplyResult
	switch rec.Dataset {
	case syncproto.DatasetSubscriptions:
		kind, id, ok := splitSubKey(rec.Key)
		if !ok {
			res.Warning = "subscription key invalid"
			return res, nil
		}
		if rec.Del {
			if err := removeSubscription(id, kind); err != nil {
				res.Warning = "subscription delete rejected"
				return res, nil
			}
			st.markDeleted(rec.Dataset, rec.Key)
			return res, nil
		}
		var sub Subscription
		if err := json.Unmarshal(rec.Value, &sub); err != nil {
			res.Warning = "subscription value invalid"
			return res, nil
		}
		sub.Kind, sub.ID = kind, id
		if err := addSubscription(sub); err != nil {
			res.Warning = "subscription value rejected"
			return res, nil
		}
		for _, cur := range listSubscriptions() {
			if subKey(cur) == rec.Key {
				data, _ := json.Marshal(cur)
				st.markLive(rec.Dataset, rec.Key, st.hashValue(rec.Dataset, rec.Key, data), rec.T)
				break
			}
		}
		return res, nil

	case syncproto.DatasetTelegramChannels:
		id, err := strconv.ParseInt(rec.Key, 10, 64)
		if err != nil || id <= 0 {
			res.Warning = "telegram channel key invalid"
			return res, nil
		}
		if rec.Del {
			if err := removeTelegramSubscription(id); err != nil {
				return res, err
			}
			st.markDeleted(rec.Dataset, rec.Key)
			return res, nil
		}
		var sub TelegramSubscription
		if err := json.Unmarshal(rec.Value, &sub); err != nil {
			res.Warning = "telegram channel value invalid"
			return res, nil
		}
		sub.ID = id
		sub.Joined = false
		if sub.Title == "" {
			sub.Title = sub.Username
		}
		if err := addTelegramSubscription(sub); err != nil {
			res.Warning = "telegram channel value rejected"
			return res, nil
		}
		for _, cur := range listTelegramSubscriptions() {
			if cur.ID == id {
				data, _ := json.Marshal(cur)
				st.markLive(rec.Dataset, rec.Key, st.hashValue(rec.Dataset, rec.Key, data), rec.T)
				break
			}
		}
		return res, nil

	case syncproto.DatasetSubsyncSettings:
		if rec.Key != "default" {
			res.Warning = "subsync settings key ignored"
			return res, nil
		}
		if s.sync == nil {
			res.Warning = "subtitle sync unavailable"
			return res, nil
		}
		next := subsync.DefaultSettings()
		if !rec.Del {
			if err := json.Unmarshal(rec.Value, &next); err != nil {
				res.Warning = "subsync settings value invalid"
				return res, nil
			}
		}
		prev := s.sync.Settings()
		s.sync.SetSettings(next)
		if s.syncSettingsPath != "" {
			if err := subsync.SaveSettings(s.syncSettingsPath, next); err != nil {
				return res, err
			}
		}
		if prev.PrewarmEnabled != next.PrewarmEnabled {
			s.setPrewarmEnabled(next.PrewarmEnabled)
		}
		data, _ := json.Marshal(s.sync.Settings())
		st.markLive(rec.Dataset, rec.Key, st.hashValue(rec.Dataset, rec.Key, data), rec.T)
		return res, nil

	case syncproto.DatasetJavDBCredentials:
		if rec.Key != "default" {
			res.Warning = "javdb credentials key ignored"
			return res, nil
		}
		var ps persistedSession
		if !rec.Del {
			if err := json.Unmarshal(rec.Value, &ps); err != nil {
				res.Warning = "javdb credentials value invalid"
				return res, nil
			}
		}
		empty := ps.Cookie == "" && ps.AppToken == "" && ps.Username == "" && ps.Password == ""
		if rec.Del || empty {
			s.javdb.ClearSession()
			clearSession()
			s.mu.Lock()
			s.username, s.password = "", ""
			s.mu.Unlock()
			st.markDeleted(rec.Dataset, rec.Key)
			res.AuthChanged = true
			return res, nil
		}
		s.javdb.SetSession(ps.Cookie, ps.AppToken)
		saveSession(ps.Cookie, ps.AppToken, ps.Username, ps.Password)
		s.mu.Lock()
		s.username, s.password = ps.Username, ps.Password
		s.mu.Unlock()
		data, _ := json.Marshal(ps)
		st.markLive(rec.Dataset, rec.Key, st.hashValue(rec.Dataset, rec.Key, data), rec.T)
		res.AuthChanged = true
		return res, nil

	case syncproto.DatasetTelegramCredentials:
		if rec.Key != "default" {
			res.Warning = "telegram credentials key ignored"
			return res, nil
		}
		snap, ok := s.tg.(telegramCredentials)
		if !ok {
			res.Warning = "telegram available but credentials API missing"
			return res, nil
		}
		if rec.Del {
			if err := snap.ClearCredentials(); err != nil {
				return res, err
			}
			st.markDeleted(rec.Dataset, rec.Key)
			res.TelegramRestart = true
			return res, nil
		}
		var creds telegram.Credentials
		if err := json.Unmarshal(rec.Value, &creds); err != nil {
			res.Warning = "telegram credentials value invalid"
			return res, nil
		}
		session, err := base64.StdEncoding.DecodeString(strings.TrimSpace(creds.SessionBase64))
		if err != nil || len(session) == 0 {
			res.Warning = "telegram session invalid"
			return res, nil
		}
		if err := snap.RestoreSession(creds.APIID, creds.APIHash, creds.Phone, creds.BotUsername, session); err != nil {
			res.Warning = "telegram session rejected"
			return res, nil
		}
		if after, _, err := snap.CredentialsSnapshot(); err == nil {
			data, _ := json.Marshal(after)
			st.markLive(rec.Dataset, rec.Key, st.hashValue(rec.Dataset, rec.Key, data), rec.T)
		}
		res.TelegramRestart = true
		return res, nil

	case syncproto.DatasetCFCredentials:
		if s.cfStore == nil {
			res.Warning = "cf store unavailable"
			return res, nil
		}
		if rec.Del {
			s.cfStore.Delete(rec.Key)
			st.markDeleted(rec.Dataset, rec.Key)
			return res, nil
		}
		var cred av.CFCredential
		if err := json.Unmarshal(rec.Value, &cred); err != nil {
			res.Warning = "cf credential value invalid"
			return res, nil
		}
		s.cfStore.Set(rec.Key, cred)
		if cur, ok := s.cfStore.All()[rec.Key]; ok {
			data, _ := json.Marshal(cur)
			at := cur.UpdatedAt.UnixMilli()
			if at <= 0 {
				at = rec.T
			}
			st.markLive(rec.Dataset, rec.Key, st.hashValue(rec.Dataset, rec.Key, data), at)
		}
		return res, nil

	default:
		res.Warning = "unknown dataset ignored"
		return res, nil
	}
}

func splitSubKey(key string) (kind, id string, ok bool) {
	kind, id, ok = strings.Cut(key, "|")
	if !ok || id == "" {
		return "", "", false
	}
	if _, err := normalizeKind(kind); err != nil {
		return "", "", false
	}
	return kind, id, true
}
