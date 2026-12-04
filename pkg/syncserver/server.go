package syncserver

import (
	"crypto/ecdh"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"unicode"

	"videoviewer/pkg/synccrypto"
	"videoviewer/pkg/syncproto"
)

const serviceName = "videoviewer"

// Server implements the vvsync HTTP API. It trusts only identity headers
// injected by the entry nginx gateway.
type Server struct {
	store        *Store
	keys         map[string]*ecdh.PrivateKey
	proxyKeyHash [32]byte
	now          func() int64
}

// New creates a server. keys maps key ids to private keys; proxyKey is the
// expected X-Entry-Proxy-Key value.
func New(store *Store, keys map[string]*ecdh.PrivateKey, proxyKey []byte) (*Server, error) {
	if store == nil {
		return nil, errors.New("syncserver: nil store")
	}
	if len(keys) == 0 {
		return nil, errors.New("syncserver: no private keys")
	}
	if len(proxyKey) == 0 {
		return nil, errors.New("syncserver: empty proxy key")
	}
	return &Server{
		store:        store,
		keys:         keys,
		proxyKeyHash: sha256.Sum256(proxyKey),
		now:          syncproto.NowMillis,
	}, nil
}

// HasKey reports whether a private key with kid is loaded.
func (s *Server) HasKey(kid string) bool {
	_, ok := s.keys[kid]
	return ok
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
		writeError(w, http.StatusForbidden, "forbidden", "browser origin not allowed")
		return
	}
	switch {
	case r.URL.Path == "/healthz":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "")
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		io.WriteString(w, "ok\n")
	case r.URL.Path == "/" || r.URL.Path == "":
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"service": "vvsync", "protocol": syncproto.Protocol})
	case r.URL.Path == "/api/sync":
		s.handleSync(w, r)
	default:
		writeError(w, http.StatusNotFound, "not_found", "")
	}
}

func (s *Server) handleSync(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "")
		return
	}
	uid, ok := s.authorize(w, r)
	if !ok {
		return
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		writeError(w, http.StatusBadRequest, "bad_content_type", "application/json required")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, syncproto.MaxRequestBytes)
	dec := json.NewDecoder(r.Body)
	var req syncproto.Request
	if err := dec.Decode(&req); err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeError(w, http.StatusRequestEntityTooLarge, "too_large", "request body too large")
			return
		}
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON request")
		return
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		writeError(w, http.StatusBadRequest, "bad_request", "trailing data")
		return
	}
	if req.Protocol != syncproto.Protocol {
		writeError(w, http.StatusBadRequest, "bad_protocol", "unsupported protocol")
		return
	}
	if !validDeviceID(req.DeviceID) {
		writeError(w, http.StatusBadRequest, "bad_device", "invalid device_id")
		return
	}
	if req.Since < 0 {
		writeError(w, http.StatusBadRequest, "bad_since", "since must be >= 0")
		return
	}
	if len(req.Changes) > syncproto.MaxRecordsPerRequest {
		writeError(w, http.StatusRequestEntityTooLarge, "too_many_records", "too many records")
		return
	}

	changes := make([]change, 0, len(req.Changes))
	seen := make(map[string]struct{}, len(req.Changes))
	for _, rec := range req.Changes {
		ch, herr := s.prepareChange(uid, req.DeviceID, rec)
		if herr != nil {
			writeError(w, herr.status, herr.code, herr.message)
			return
		}
		dedupe := ch.dataset + "\x00" + ch.rec.Key
		if _, dup := seen[dedupe]; dup {
			writeError(w, http.StatusBadRequest, "duplicate_record", "duplicate dataset/key in request")
			return
		}
		seen[dedupe] = struct{}{}
		changes = append(changes, ch)
	}

	var response []syncproto.Record
	var warnings []string
	var revision int64
	err := s.store.Update(uid, func(f *userFile) error {
		first := req.First || !f.FirstDone
		for _, ch := range changes {
			s.applyChange(f, first, ch)
		}
		if first {
			f.FirstDone = true
		}
		revision = f.Rev

		type dk struct{ dataset, key string }
		wanted := make(map[dk]struct{})
		for dataset, records := range f.Records {
			for key, rec := range records {
				if rec.Rev > req.Since {
					wanted[dk{dataset, key}] = struct{}{}
				}
			}
		}
		for _, ch := range changes {
			wanted[dk{ch.dataset, ch.rec.Key}] = struct{}{}
		}
		keys := make([]dk, 0, len(wanted))
		for k := range wanted {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i].dataset != keys[j].dataset {
				return keys[i].dataset < keys[j].dataset
			}
			return keys[i].key < keys[j].key
		})
		for _, k := range keys {
			rec := f.Records[k.dataset][k.key]
			if rec == nil {
				continue
			}
			out, warn := s.responseRecord(uid, k.dataset, rec)
			if warn != "" {
				warnings = append(warnings, warn)
				continue
			}
			response = append(response, out)
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrTooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "quota_exceeded", "user data exceeds quota")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", "")
		return
	}

	writeJSON(w, http.StatusOK, syncproto.Response{
		Protocol:   syncproto.Protocol,
		Revision:   revision,
		ServerTime: s.now(),
		Records:    response,
		Warnings:   warnings,
	})
}

type change struct {
	dataset string
	rec     *storedRecord
}

type httpError struct {
	status  int
	code    string
	message string
}

func (e *httpError) Error() string { return e.code }

func (s *Server) prepareChange(uid, device string, rec syncproto.Record) (change, *httpError) {
	if !syncproto.ValidDataset(rec.Dataset) {
		return change{}, &httpError{http.StatusBadRequest, "unknown_dataset", "unknown dataset"}
	}
	if !validKey(rec.Key) {
		return change{}, &httpError{http.StatusBadRequest, "bad_key", "invalid key"}
	}
	if rec.T <= 0 {
		return change{}, &httpError{http.StatusBadRequest, "bad_timestamp", "t must be positive"}
	}
	size := len(rec.Value) + len(rec.Key)
	if rec.Enc != nil {
		size += len(rec.Enc.KID) + len(rec.Enc.Eph) + len(rec.Enc.Nonce) + len(rec.Enc.CT)
	}
	if size > syncproto.MaxRecordBytes {
		return change{}, &httpError{http.StatusRequestEntityTooLarge, "record_too_large", "record exceeds size limit"}
	}
	sensitive := syncproto.Sensitive(rec.Dataset)
	if rec.Del {
		if len(rec.Value) != 0 || rec.Enc != nil {
			return change{}, &httpError{http.StatusBadRequest, "bad_record", "delete must not carry value"}
		}
		return change{dataset: rec.Dataset, rec: &storedRecord{
			Key: rec.Key, T: rec.T, Del: true, Device: device,
		}}, nil
	}
	if sensitive {
		if rec.Enc == nil || len(rec.Value) != 0 {
			return change{}, &httpError{http.StatusBadRequest, "bad_record", "sensitive record must be encrypted"}
		}
		env := rec.Enc
		if env.KID == "" || env.Eph == "" || env.Nonce == "" || env.CT == "" {
			return change{}, &httpError{http.StatusBadRequest, "bad_record", "incomplete envelope"}
		}
		priv := s.keys[env.KID]
		if priv == nil {
			return change{}, &httpError{http.StatusBadRequest, "unknown_kid", "unknown key id"}
		}
		aad := synccrypto.BuildAAD(uid, rec.Dataset, rec.Key, rec.T, env.KID)
		plaintext, err := synccrypto.OpenWithPrivate(priv, env.Eph, env.Nonce, env.CT, aad)
		if err != nil {
			return change{}, &httpError{http.StatusBadRequest, "decrypt_failed", "cannot decrypt record"}
		}
		if len(plaintext) == 0 {
			return change{}, &httpError{http.StatusBadRequest, "empty_plaintext", "empty sensitive value"}
		}
		cp := *env
		return change{dataset: rec.Dataset, rec: &storedRecord{
			Key: rec.Key, T: rec.T, Enc: &cp, Device: device,
		}}, nil
	}
	if rec.Enc != nil {
		return change{}, &httpError{http.StatusBadRequest, "bad_record", "plain dataset must not be encrypted"}
	}
	if len(rec.Value) == 0 || !json.Valid(rec.Value) {
		return change{}, &httpError{http.StatusBadRequest, "bad_value", "invalid JSON value"}
	}
	return change{dataset: rec.Dataset, rec: &storedRecord{
		Key: rec.Key, T: rec.T, Value: append(json.RawMessage(nil), rec.Value...), Device: device,
	}}, nil
}

func (s *Server) applyChange(f *userFile, first bool, ch change) {
	if f.Records[ch.dataset] == nil {
		f.Records[ch.dataset] = make(map[string]*storedRecord)
	}
	records := f.Records[ch.dataset]
	existing := records[ch.rec.Key]

	var next *storedRecord
	accept := false
	switch {
	case ch.dataset == syncproto.DatasetHistory:
		next, accept = mergeHistory(existing, ch.rec)
	case first && !syncproto.Sensitive(ch.dataset):
		// First sync: remote data wins; only keys absent remotely are added.
		if existing == nil {
			next, accept = ch.rec, true
		}
	default:
		if lwwWins(ch.rec, existing) {
			next, accept = ch.rec, true
		}
	}
	if !accept {
		return
	}
	out := cloneRecord(next)
	f.Rev++
	out.Rev = f.Rev
	records[ch.rec.Key] = out
}

func lwwWins(in, existing *storedRecord) bool {
	if existing == nil {
		return true
	}
	if in.T != existing.T {
		return in.T > existing.T
	}
	if in.Device != existing.Device {
		return in.Device > existing.Device
	}
	return true
}

func mergeHistory(existing, in *storedRecord) (*storedRecord, bool) {
	if existing == nil {
		return in, true
	}
	if existing.Del || in.Del {
		if lwwWins(in, existing) {
			return in, true
		}
		return existing, false
	}

	var a, b map[string]any
	if err := json.Unmarshal(existing.Value, &a); err != nil || a == nil {
		a = map[string]any{}
	}
	if err := json.Unmarshal(in.Value, &b); err != nil || b == nil {
		b = map[string]any{}
	}
	var merged map[string]any
	base := existing
	if in.T >= existing.T {
		merged = cloneMap(b)
		fillMissing(merged, a)
		base = in
	} else {
		merged = cloneMap(a)
		fillMissing(merged, b)
	}
	if v, ok := maxNumber(a["viewedAt"], b["viewedAt"]); ok {
		merged["viewedAt"] = v
	}
	if v, ok := maxNumber(a["watchSeconds"], b["watchSeconds"]); ok {
		merged["watchSeconds"] = v
	}

	t := existing.T
	if in.T > t {
		t = in.T
	}
	if t == existing.T && reflect.DeepEqual(merged, a) {
		return existing, false
	}
	data, err := json.Marshal(merged)
	if err != nil {
		return existing, false
	}
	out := cloneRecord(base)
	out.Del = false
	out.Enc = nil
	out.T = t
	out.Value = data
	return out, true
}

func cloneMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func fillMissing(dst, src map[string]any) {
	for k, v := range src {
		if _, ok := dst[k]; !ok {
			dst[k] = v
		}
	}
}

func maxNumber(a, b any) (float64, bool) {
	af, aok := a.(float64)
	bf, bok := b.(float64)
	switch {
	case aok && bok:
		if bf > af {
			return bf, true
		}
		return af, true
	case aok:
		return af, true
	case bok:
		return bf, true
	default:
		return 0, false
	}
}

func (s *Server) responseRecord(uid, dataset string, rec *storedRecord) (syncproto.Record, string) {
	out := syncproto.Record{
		Dataset: dataset,
		Key:     rec.Key,
		T:       rec.T,
		Del:     rec.Del,
		Rev:     rec.Rev,
		Device:  rec.Device,
	}
	if rec.Del {
		return out, ""
	}
	if rec.Enc != nil {
		kid := rec.Enc.KID
		priv := s.keys[kid]
		if priv == nil {
			return out, fmt.Sprintf("decrypt skipped for %s/%s: unknown kid %s", dataset, rec.Key, kid)
		}
		aad := synccrypto.BuildAAD(uid, dataset, rec.Key, rec.T, kid)
		plaintext, err := synccrypto.OpenWithPrivate(priv, rec.Enc.Eph, rec.Enc.Nonce, rec.Enc.CT, aad)
		if err != nil {
			return out, fmt.Sprintf("decrypt skipped for %s/%s: kid %s", dataset, rec.Key, kid)
		}
		out.Value = append(json.RawMessage(nil), plaintext...)
		return out, ""
	}
	if rec.Value != nil {
		out.Value = append(json.RawMessage(nil), rec.Value...)
	}
	return out, ""
}

func (s *Server) authorize(w http.ResponseWriter, r *http.Request) (string, bool) {
	given := sha256.Sum256([]byte(r.Header.Get("X-Entry-Proxy-Key")))
	proxyOK := subtle.ConstantTimeCompare(given[:], s.proxyKeyHash[:]) == 1
	serviceOK := r.Header.Get("X-Entry-Service") == serviceName
	uid := r.Header.Get("X-Entry-User-Id")
	uidOK := validUID(uid)
	if !proxyOK || !serviceOK || !uidOK {
		writeError(w, http.StatusForbidden, "forbidden", "")
		return "", false
	}
	return uid, true
}

func validUID(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func validDeviceID(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

func validKey(s string) bool {
	if s == "" || len(s) > 512 {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	body := map[string]string{"error": code}
	if message != "" {
		body["message"] = message
	}
	writeJSON(w, status, body)
}

// TrimProxyKey normalizes a proxy key file's contents.
func TrimProxyKey(data []byte) []byte {
	return []byte(strings.TrimSpace(string(data)))
}
