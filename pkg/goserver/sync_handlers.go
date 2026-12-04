package goserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"videoviewer/pkg/av"
	"videoviewer/pkg/syncproto"
)

var (
	errPortalUnauthorized = errors.New("portal unauthorized")
	errServiceForbidden   = errors.New("service forbidden")
	errPortalError        = errors.New("portal error")
	errSyncTooLarge       = errors.New("sync payload too large")
	errSyncRejected       = errors.New("sync request rejected")
	errSyncUnreachable    = errors.New("sync service unreachable")
)

var syncDeviceRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

var syncHTTPClient = &http.Client{
	Timeout: 30 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		// Never replay the portal cookie to a redirect target.
		return http.ErrUseLastResponse
	},
}

type syncRunRequest struct {
	PortalBase      string             `json:"portal_base"`
	PortalCookie    string             `json:"portal_cookie"`
	DeviceID        string             `json:"device_id"`
	First           bool               `json:"first,omitempty"`
	SkipCredentials bool               `json:"skip_credentials,omitempty"`
	Changes         []syncproto.Record `json:"changes,omitempty"`
}

type syncRunResponse struct {
	UID             string             `json:"uid"`
	Username        string             `json:"username,omitempty"`
	Revision        int64              `json:"revision"`
	Records         []syncproto.Record `json:"records"`
	AuthChanged     bool               `json:"auth_changed"`
	TelegramRestart bool               `json:"telegram_restart"`
	Warnings        []string           `json:"warnings,omitempty"`
}

type syncRebindRequest struct {
	PortalBase   string `json:"portal_base"`
	PortalCookie string `json:"portal_cookie"`
	DeviceID     string `json:"device_id"`
	Confirm      string `json:"confirm"`
}

type portalIdentity struct {
	UID      string
	Username string
}

func (s *Server) handleSyncStatus(w http.ResponseWriter, r *http.Request) {
	st, err := loadSyncState()
	if err != nil {
		writeSyncFailure(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"bound_uid":   st.UID,
		"portal_base": st.PortalBase,
		"revision":    st.Revision,
		"last_at":     st.LastAt,
		"first_done":  st.FirstDone,
	})
}

func (s *Server) handleSyncRun(w http.ResponseWriter, r *http.Request) {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()

	var req syncRunRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, syncproto.MaxRequestBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	base, err := normalizePortalBase(req.PortalBase)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_portal_base")
		return
	}
	cookie, err := validatePortalCookie(req.PortalCookie)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_portal_cookie")
		return
	}
	if !syncDeviceRe.MatchString(req.DeviceID) {
		writeError(w, http.StatusBadRequest, "invalid_device_id")
		return
	}
	if err := validateFlutterChanges(req.Changes); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_changes")
		return
	}

	user, err := fetchPortalIdentity(r.Context(), base, cookie)
	if err != nil {
		writeSyncFailure(w, err)
		return
	}

	st, err := loadSyncState()
	if err != nil {
		writeSyncFailure(w, err)
		return
	}
	if st.UID == "" {
		st.UID = user.UID
		st.PortalBase = base
	}
	if st.UID != user.UID || st.PortalBase != base {
		writeError(w, http.StatusConflict, "account_mismatch")
		return
	}
	if err := st.ensureKey(); err != nil {
		writeError(w, http.StatusInternalServerError, "sync_key_failed")
		return
	}

	localRecords, marks, err := s.collectBackendChanges(st, req.SkipCredentials)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "collect_failed")
		return
	}
	changes := append(localRecords, req.Changes...)
	if len(changes) > syncproto.MaxRecordsPerRequest {
		writeError(w, http.StatusBadRequest, "too_many_changes")
		return
	}
	first := !st.FirstDone || req.First

	resp, err := callRemoteSync(r.Context(), base, cookie, req.DeviceID, st.Revision, first, changes)
	if err != nil {
		writeSyncFailure(w, err)
		return
	}

	for _, mark := range marks {
		if mark.Del {
			st.markDeleted(mark.Dataset, mark.Key)
		} else {
			st.markLive(mark.Dataset, mark.Key, mark.Hash, mark.T)
		}
	}

	out := syncRunResponse{
		UID:      user.UID,
		Username: user.Username,
		Revision: resp.Revision,
		Records:  make([]syncproto.Record, 0, len(resp.Records)),
		Warnings: append([]string(nil), resp.Warnings...),
	}
	for _, rec := range resp.Records {
		if syncproto.FlutterDataset(rec.Dataset) {
			out.Records = append(out.Records, rec)
			continue
		}
		if req.SkipCredentials && syncproto.Sensitive(rec.Dataset) {
			continue
		}
		if !syncproto.ValidDataset(rec.Dataset) {
			out.Warnings = append(out.Warnings, "unknown dataset ignored")
			continue
		}
		res, err := s.applyBackendRecord(st, rec)
		if err != nil {
			log.Printf("goserver: sync apply %s failed", rec.Dataset)
			writeError(w, http.StatusInternalServerError, "apply_failed")
			return
		}
		if res.Warning != "" {
			out.Warnings = append(out.Warnings, res.Warning)
		}
		out.AuthChanged = out.AuthChanged || res.AuthChanged
		out.TelegramRestart = out.TelegramRestart || res.TelegramRestart
	}

	st.Revision = resp.Revision
	st.FirstDone = true
	st.LastAt = syncproto.NowMillis()
	if err := saveSyncState(st); err != nil {
		writeError(w, http.StatusInternalServerError, "state_save_failed")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleSyncRebind(w http.ResponseWriter, r *http.Request) {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()

	var req syncRebindRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if req.Confirm != "WIPE" {
		writeError(w, http.StatusBadRequest, "confirm_required")
		return
	}
	base, err := normalizePortalBase(req.PortalBase)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_portal_base")
		return
	}
	cookie, err := validatePortalCookie(req.PortalCookie)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_portal_cookie")
		return
	}
	if !syncDeviceRe.MatchString(req.DeviceID) {
		writeError(w, http.StatusBadRequest, "invalid_device_id")
		return
	}
	user, err := fetchPortalIdentity(r.Context(), base, cookie)
	if err != nil {
		writeSyncFailure(w, err)
		return
	}

	s.wipeLocalCredentials()
	st, err := newSyncState(user.UID, base)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "sync_key_failed")
		return
	}
	if err := saveSyncState(st); err != nil {
		writeError(w, http.StatusInternalServerError, "state_save_failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"bound_uid": user.UID,
		"username":  user.Username,
		"revision":  0,
	})
}

func (s *Server) wipeLocalCredentials() {
	s.javdb.ClearSession()
	clearSession()
	s.mu.Lock()
	s.username, s.password = "", ""
	s.authTriedAt = time.Time{}
	s.mu.Unlock()

	if snap, ok := s.tg.(telegramCredentials); ok {
		if err := snap.ClearCredentials(); err != nil {
			log.Printf("goserver: sync rebind: clear telegram: %v", err)
		}
	}
	if s.cfStore != nil {
		if err := s.cfStore.Replace(map[string]av.CFCredential{}); err != nil {
			log.Printf("goserver: sync rebind: clear cf store: %v", err)
		}
	}
	if path, err := syncStateFile(); err == nil {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			log.Printf("goserver: sync rebind: remove state: %v", err)
		}
	}
}

func normalizePortalBase(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("empty portal base")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Opaque != "" {
		return "", errors.New("invalid portal base")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("invalid portal base")
	}
	if u.Path != "" && u.Path != "/" {
		return "", errors.New("portal base must be an origin")
	}
	switch u.Scheme {
	case "https":
	case "http":
		switch strings.ToLower(u.Hostname()) {
		case "127.0.0.1", "localhost", "::1":
		default:
			return "", errors.New("plain http only allowed for localhost")
		}
	default:
		return "", errors.New("invalid portal scheme")
	}
	return u.Scheme + "://" + u.Host, nil
}

func validatePortalCookie(raw string) (string, error) {
	cookie := strings.TrimSpace(raw)
	if cookie == "" || len(cookie) > 8192 {
		return "", errors.New("invalid cookie")
	}
	if strings.ContainsAny(cookie, "\r\n") {
		return "", errors.New("invalid cookie")
	}
	return cookie, nil
}

func validateFlutterChanges(changes []syncproto.Record) error {
	if len(changes) > syncproto.MaxRecordsPerRequest {
		return errors.New("too many changes")
	}
	seen := make(map[string]struct{}, len(changes))
	for _, rec := range changes {
		if !syncproto.FlutterDataset(rec.Dataset) {
			return errors.New("dataset not client-owned")
		}
		if rec.Key == "" || len(rec.Key) > 512 || strings.ContainsAny(rec.Key, "\x00\r\n") {
			return errors.New("invalid key")
		}
		if rec.T <= 0 {
			return errors.New("invalid timestamp")
		}
		if rec.Enc != nil {
			return errors.New("client records must be plaintext")
		}
		if rec.Del {
			if len(rec.Value) != 0 {
				return errors.New("delete must not carry value")
			}
		} else {
			if len(rec.Value) == 0 || !json.Valid(rec.Value) {
				return errors.New("invalid value")
			}
			if len(rec.Value) > syncproto.MaxRecordBytes {
				return errors.New("value too large")
			}
		}
		dedupe := rec.Dataset + "\x00" + rec.Key
		if _, dup := seen[dedupe]; dup {
			return errors.New("duplicate record")
		}
		seen[dedupe] = struct{}{}
	}
	return nil
}

func fetchPortalIdentity(ctx context.Context, base, cookie string) (portalIdentity, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/me", nil)
	if err != nil {
		return portalIdentity{}, errPortalError
	}
	req.Header.Set("Cookie", cookie)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "videoviewer-sync/1")
	resp, err := syncHTTPClient.Do(req)
	if err != nil {
		return portalIdentity{}, errPortalError
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return portalIdentity{}, errPortalUnauthorized
	case http.StatusForbidden:
		return portalIdentity{}, errServiceForbidden
	default:
		return portalIdentity{}, errPortalError
	}
	var body struct {
		User struct {
			UID      string `json:"uid"`
			Username string `json:"username"`
		} `json:"user"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return portalIdentity{}, errPortalError
	}
	uid := strings.TrimSpace(body.User.UID)
	if uid == "" || len(uid) > 128 || strings.ContainsFunc(uid, func(r rune) bool { return r < 0x20 }) {
		return portalIdentity{}, errPortalError
	}
	return portalIdentity{UID: uid, Username: body.User.Username}, nil
}

func callRemoteSync(ctx context.Context, base, cookie, deviceID string, since int64, first bool, changes []syncproto.Record) (*syncproto.Response, error) {
	payload, err := json.Marshal(syncproto.Request{
		Protocol: syncproto.Protocol,
		DeviceID: deviceID,
		Since:    since,
		First:    first,
		Changes:  changes,
	})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/videoviewer/api/sync", bytes.NewReader(payload))
	if err != nil {
		return nil, errSyncRejected
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Cookie", cookie)
	req.Header.Set("X-VV-Client", "videoviewer-app")
	req.Header.Set("User-Agent", "videoviewer-sync/1")
	resp, err := syncHTTPClient.Do(req)
	if err != nil {
		return nil, errSyncUnreachable
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return nil, errPortalUnauthorized
	case http.StatusForbidden:
		return nil, errServiceForbidden
	case http.StatusRequestEntityTooLarge:
		return nil, errSyncTooLarge
	case http.StatusBadRequest:
		return nil, errSyncRejected
	default:
		return nil, fmt.Errorf("%w: status %d", errSyncUnreachable, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, syncproto.MaxResponseBytes+1))
	if err != nil {
		return nil, errSyncUnreachable
	}
	if len(data) > syncproto.MaxResponseBytes {
		return nil, errSyncTooLarge
	}
	var out syncproto.Response
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, errSyncUnreachable
	}
	if out.Protocol != syncproto.Protocol {
		return nil, errSyncUnreachable
	}
	return &out, nil
}

func writeSyncFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errSyncStateCorrupt):
		writeError(w, http.StatusInternalServerError, "state_corrupt")
	case errors.Is(err, errPortalUnauthorized):
		writeError(w, http.StatusUnauthorized, "portal_unauthorized")
	case errors.Is(err, errServiceForbidden):
		writeError(w, http.StatusForbidden, "service_forbidden")
	case errors.Is(err, errPortalError):
		writeError(w, http.StatusBadGateway, "portal_error")
	case errors.Is(err, errSyncTooLarge):
		writeError(w, http.StatusRequestEntityTooLarge, "sync_too_large")
	case errors.Is(err, errSyncRejected):
		writeError(w, http.StatusBadGateway, "sync_rejected")
	default:
		writeError(w, http.StatusBadGateway, "sync_unreachable")
	}
}
