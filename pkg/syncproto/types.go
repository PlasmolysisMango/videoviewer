// Package syncproto defines the wire protocol shared by the local Go backend
// and the remote vvsync service. Records are per-dataset, per-key values with
// a millisecond timestamp; sensitive datasets carry an encrypted envelope.
package syncproto

import (
	"encoding/json"
	"time"
)

const (
	Protocol             = 1
	MaxRequestBytes      = 8 << 20
	MaxResponseBytes     = 16 << 20
	MaxRecordsPerRequest = 2000
	MaxRecordBytes       = 512 << 10
	MaxUserBytes         = 8 << 20
	MaxUserRecords       = 20000
)

const (
	DatasetHistory             = "history"
	DatasetSettings            = "settings"
	DatasetSubscriptions       = "subscriptions"
	DatasetTelegramChannels    = "telegram_channels"
	DatasetSubsyncSettings     = "subsync_settings"
	DatasetJavDBCredentials    = "credentials.javdb"
	DatasetTelegramCredentials = "credentials.telegram"
	DatasetCFCredentials       = "credentials.cf"
)

var datasets = map[string]struct{}{
	DatasetHistory:             {},
	DatasetSettings:            {},
	DatasetSubscriptions:       {},
	DatasetTelegramChannels:    {},
	DatasetSubsyncSettings:     {},
	DatasetJavDBCredentials:    {},
	DatasetTelegramCredentials: {},
	DatasetCFCredentials:       {},
}

var sensitiveDatasets = map[string]struct{}{
	DatasetJavDBCredentials:    {},
	DatasetTelegramCredentials: {},
	DatasetCFCredentials:       {},
}

var flutterDatasets = map[string]struct{}{
	DatasetHistory:  {},
	DatasetSettings: {},
}

// ValidDataset reports whether the dataset name is part of the sync contract.
func ValidDataset(name string) bool {
	_, ok := datasets[name]
	return ok
}

// Sensitive reports whether values for the dataset must be encrypted with the
// server public key and must never reach the Flutter layer.
func Sensitive(name string) bool {
	_, ok := sensitiveDatasets[name]
	return ok
}

// FlutterDataset reports whether the dataset is owned by the Flutter layer.
// Everything else in the whitelist is owned by the local Go backend; Flutter
// must not be allowed to write those datasets.
func FlutterDataset(name string) bool {
	_, ok := flutterDatasets[name]
	return ok
}

// Envelope is the AES-256-GCM ciphertext of a sensitive record value.
type Envelope struct {
	KID   string `json:"kid"`
	Eph   string `json:"eph"`
	Nonce string `json:"nonce"`
	CT    string `json:"ct"`
}

// Record is one per-key value in a dataset.
type Record struct {
	Dataset string          `json:"d"`
	Key     string          `json:"k"`
	T       int64           `json:"t"`
	Del     bool            `json:"del,omitempty"`
	Value   json.RawMessage `json:"v,omitempty"`
	Enc     *Envelope       `json:"e,omitempty"`
	Rev     int64           `json:"r,omitempty"`
	Device  string          `json:"dev,omitempty"`
}

// Request is one sync round-trip. Since is the last revision the client has
// observed; First forces remote-wins semantics for settings/subscriptions.
type Request struct {
	Protocol int      `json:"protocol"`
	DeviceID string   `json:"device_id"`
	Since    int64    `json:"since"`
	First    bool     `json:"first,omitempty"`
	Changes  []Record `json:"changes,omitempty"`
}

// Response carries all records changed after Since plus the final value of
// every key touched by the request.
type Response struct {
	Protocol   int      `json:"protocol"`
	Revision   int64    `json:"revision"`
	ServerTime int64    `json:"server_time"`
	Records    []Record `json:"records,omitempty"`
	Warnings   []string `json:"warnings,omitempty"`
}

// NowMillis returns the protocol timestamp for the current time.
func NowMillis() int64 { return time.Now().UnixMilli() }
