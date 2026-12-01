package goserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"videoviewer/pkg/asmrgay"
)

func newAsmrGayTestServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/fs/list":
			var body struct {
				Path string `json:"path"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Path == "/asmr4/fragments" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"code": 200, "message": "success",
					"data": map[string]any{
						"content": []map[string]any{
							{"name": "2024-01-01", "is_dir": true, "type": 1},
							{"name": "000.woff2", "is_dir": false, "size": 22459232, "type": 0},
						},
						"total": 2,
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200, "message": "success",
				"data": map[string]any{
					"content": []map[string]any{
						{"name": "2024-01-01", "is_dir": true, "type": 1},
						{"name": "[日南] 2023 合集", "is_dir": true, "type": 1},
						{"name": "[日南][2024-01-01]x.m3u8", "is_dir": false, "size": 4809, "type": 2},
						{"name": "000.woff2", "is_dir": false, "size": 22459232, "type": 0},
					},
					"total": 4,
				},
			})
		case "/api/fs/get":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200, "message": "success",
				"data": map[string]any{
					"name": "x.m3u8", "is_dir": false, "size": 4809, "type": 2,
					"raw_url": "https://media.example.com/a/x.m3u8",
				},
			})
		case "/api/fs/search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 200, "message": "success",
				"data": map[string]any{
					"content": []map[string]any{
						{"parent": "/asmr4/日南_canan/2024", "name": "[日南][2024-01-01]x.m3u8", "is_dir": false, "size": 4809, "type": 2},
					},
					"total": 1,
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	client, err := asmrgay.New(asmrgay.Options{BaseURLs: []string{upstream.URL}, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("asmrgay.New: %v", err)
	}
	return &Server{asmrGay: client}, upstream
}

func TestHandleAsmrGayList(t *testing.T) {
	srv, upstream := newAsmrGayTestServer(t)
	defer upstream.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/asmr/gay/list?path=/asmr4/%E6%97%A5%E5%8D%97_canan/2024&page=1", nil)
	srv.handleAsmrGayList(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Path  string           `json:"path"`
		Total int              `json:"total"`
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Items) != 2 {
		t.Fatalf("items = %d", len(resp.Items))
	}
	if resp.Items[0]["title"] != "[日南] 2023 合集" || resp.Items[0]["is_dir"] != true || resp.Items[0]["playable"] != false {
		t.Fatalf("dir item: %+v", resp.Items[0])
	}
	if resp.Items[1]["source"] != "asmrgay" || resp.Items[1]["playable"] != true || resp.Items[1]["format"] != "hls" {
		t.Fatalf("file item: %+v", resp.Items[1])
	}
	if resp.Items[1]["path"] != "/asmr4/日南_canan/2024/[日南][2024-01-01]x.m3u8" {
		t.Fatalf("file path: %v", resp.Items[1]["path"])
	}
}

func TestHandleAsmrGayListFragmentOnly(t *testing.T) {
	srv, upstream := newAsmrGayTestServer(t)
	defer upstream.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/asmr/gay/list?path=/asmr4/fragments&page=1", nil)
	srv.handleAsmrGayList(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Items   []map[string]any `json:"items"`
		Message string           `json:"message"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Items) != 0 || resp.Message == "" {
		t.Fatalf("items=%d message=%q", len(resp.Items), resp.Message)
	}
}

func TestHandleAsmrGayArticlePlayable(t *testing.T) {
	srv, upstream := newAsmrGayTestServer(t)
	defer upstream.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/asmr/gay/article?path=/asmr4/a/x.m3u8", nil)
	srv.handleAsmrGayArticle(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Playable bool             `json:"playable"`
		Streams  []map[string]any `json:"streams"`
		Message  string           `json:"message"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.Playable || len(resp.Streams) != 1 {
		t.Fatalf("playable=%v streams=%d message=%q", resp.Playable, len(resp.Streams), resp.Message)
	}
	stream := resp.Streams[0]
	if stream["url"] != "https://media.example.com/a/x.m3u8" || stream["format"] != "hls" || stream["direct"] != true {
		t.Fatalf("stream: %+v", stream)
	}
}

func TestHandleAsmrSearchAllGayOnly(t *testing.T) {
	srv, upstream := newAsmrGayTestServer(t)
	defer upstream.Close()

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/asmr/search?q=%E6%97%A5%E5%8D%97&source=asmrgay", nil)
	srv.handleAsmrSearchAll(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Groups []struct {
			Source string           `json:"source"`
			Items  []map[string]any `json:"items"`
			Error  string           `json:"error"`
		} `json:"groups"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(resp.Groups) != 1 || resp.Groups[0].Source != "asmrgay" {
		t.Fatalf("groups: %+v", resp.Groups)
	}
	if resp.Groups[0].Error != "" || len(resp.Groups[0].Items) != 1 {
		t.Fatalf("group: %+v", resp.Groups[0])
	}
	item := resp.Groups[0].Items[0]
	if item["source"] != "asmrgay" || item["path"] != "/asmr4/日南_canan/2024/[日南][2024-01-01]x.m3u8" {
		t.Fatalf("item: %+v", item)
	}
}
