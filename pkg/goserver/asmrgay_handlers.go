package goserver

import (
	"context"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"videoviewer/pkg/asmr"
	"videoviewer/pkg/asmrgay"
)

// ASMR 第二数据源：asmrgay.com（ASMR 基佬中心）是 OpenList 文件站，经
// /api/fs/list|search|get 浏览目录、搜索与解析播放直链。作品多为 HLS 播放
// 列表（.m3u8），媒体主机开放 CORS，客户端可直接播放，无需本机中继。

const asmrSearchPerSource = 20

func (s *Server) requireAsmrGay(w http.ResponseWriter) bool {
	if s.asmrGay == nil {
		writeError(w, http.StatusServiceUnavailable, "asmrgay client unavailable")
		return false
	}
	return true
}

// handleAsmrSources 返回专区可用数据源（前端源切换）。
func (s *Server) handleAsmrSources(w http.ResponseWriter, r *http.Request) {
	sources := []map[string]any{
		{
			"id":        "asmr1",
			"name":      "asmr1.cc",
			"available": s.asmr != nil,
		},
		{
			"id":        "asmrgay",
			"name":      "基佬中心",
			"available": s.asmrGay != nil,
		},
	}
	writeJSON(w, http.StatusOK, map[string]any{"sources": sources})
}

// gayItemJSON 把 OpenList 条目映射为前端可渲染的条目（与文章字段同名）。
func gayItemJSON(item asmrgay.Item) map[string]any {
	out := map[string]any{
		"source":       "asmrgay",
		"title":        asmrgay.DisplayTitle(item.Name),
		"name":         item.Name,
		"path":         item.Path,
		"is_dir":       item.IsDir,
		"size":         item.Size,
		"published_at": item.Modified,
		"playable":     !item.IsDir && asmrgay.Playable(item.Name),
	}
	if format := asmrgay.MediaFormat(item.Name); format != "" {
		out["format"] = format
	}
	return out
}

// 日期目录只存放 HLS 分片（.woff2 伪装的 TS）或封面，进入后必然是空列表。
var hlsDayDirRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// visibleAsmrGayItems 过滤浏览器/搜索里没有意义的条目：HLS 分片（.woff2
// 伪装的 TS）、封面等非媒体文件与日期分片目录不展示，只保留目录与可播放媒体。
func visibleAsmrGayItems(items []asmrgay.Item) []asmrgay.Item {
	out := make([]asmrgay.Item, 0, len(items))
	for _, item := range items {
		if item.IsDir {
			if !hlsDayDirRe.MatchString(item.Name) {
				out = append(out, item)
			}
			continue
		}
		if asmrgay.Playable(item.Name) {
			out = append(out, item)
		}
	}
	return out
}

func gayItemsJSON(items []asmrgay.Item) []map[string]any {
	items = visibleAsmrGayItems(items)
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		out = append(out, gayItemJSON(item))
	}
	return out
}

// handleAsmrGayList 目录浏览：path 为 OpenList 绝对路径（默认根目录）。
func (s *Server) handleAsmrGayList(w http.ResponseWriter, r *http.Request) {
	if !s.requireAsmrGay(w) {
		return
	}
	path, err := asmrgay.CleanPath(r.URL.Query().Get("path"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	perPage, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
	ctx, cancel := context.WithTimeout(r.Context(), asmrTimeout)
	defer cancel()
	result, err := s.asmrGay.List(ctx, path, page, perPage)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	// 分片目录（全是 .woff2）过滤后可能空心页：自动续拉后续页，最多 4 页，
	// 避免前端拿到空页且无法触发滚动加载。
	for skip := 0; len(visibleAsmrGayItems(result.Items)) == 0 && result.HasNext && skip < 4; skip++ {
		next, lerr := s.asmrGay.List(ctx, path, result.Page+1, perPage)
		if lerr != nil {
			break
		}
		result = next
	}
	items := gayItemsJSON(result.Items)
	message := ""
	if len(items) == 0 && result.Total > 0 {
		message = "该目录只包含 HLS 分片或封面，没有独立播放文件；请返回上一级选择 .m3u8 作品"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"source":   "asmrgay",
		"path":     path,
		"page":     result.Page,
		"total":    result.Total,
		"has_next": result.HasNext,
		"items":    items,
		"message":  message,
	})
}

// handleAsmrGayArticle 解析单个文件的播放直链（目录不可播放）。
func (s *Server) handleAsmrGayArticle(w http.ResponseWriter, r *http.Request) {
	if !s.requireAsmrGay(w) {
		return
	}
	path, err := asmrgay.CleanPath(r.URL.Query().Get("path"))
	if err != nil || path == "/" {
		writeError(w, http.StatusBadRequest, "path parameter required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), asmrTimeout)
	defer cancel()
	item, err := s.asmrGay.Get(ctx, path)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}

	streams := make([]map[string]any, 0, 1)
	message := ""
	playable := false
	if item.IsDir {
		message = "目录不能直接播放，请打开目录选择作品"
	} else if format := asmrgay.MediaFormat(item.Name); format == "" {
		message = "该文件不支持在线播放"
	} else if item.RawURL == "" {
		message = "暂时无法获取播放地址，请稍后重试"
	} else {
		playable = true
		label := strings.ToUpper(strings.TrimPrefix(mediaExt(item.Name), "."))
		streams = append(streams, map[string]any{
			"url":     item.RawURL,
			"referer": "",
			"label":   label,
			"format":  format,
			"size":    item.Size,
			"direct":  true,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"article": map[string]any{
			"source":       "asmrgay",
			"title":        asmrgay.DisplayTitle(item.Name),
			"name":         item.Name,
			"path":         item.Path,
			"published_at": item.Modified,
			"category":     parentDir(item.Path),
		},
		"content_text": "",
		"streams":      streams,
		"playable":     playable,
		"message":      message,
	})
}

func mediaExt(name string) string {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		return name[i:]
	}
	return ""
}

func parentDir(path string) string {
	if i := strings.LastIndexByte(path, '/'); i > 0 {
		return path[:i]
	}
	return "/"
}

// handleAsmrSearchAll 聚合搜索：asmr1.cc（WordPress）与 asmrgay（OpenList）
// 并行检索，按源分组返回，单个源失败不影响另一源。
func (s *Server) handleAsmrSearchAll(w http.ResponseWriter, r *http.Request) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query == "" {
		writeError(w, http.StatusBadRequest, "q parameter required")
		return
	}
	source := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("source")))
	if source == "" {
		source = "all"
	}
	if source != "all" && source != "asmr1" && source != "asmrgay" {
		writeError(w, http.StatusBadRequest, "invalid source")
		return
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}

	ctx, cancel := context.WithTimeout(r.Context(), asmrTimeout)
	defer cancel()

	type group struct {
		Source string `json:"source"`
		Name   string `json:"name"`
		Items  any    `json:"items"`
		Total  int    `json:"total"`
		Error  string `json:"error,omitempty"`
	}

	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		groups []group
	)
	add := func(g group) {
		mu.Lock()
		groups = append(groups, g)
		mu.Unlock()
	}

	if source == "all" || source == "asmr1" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s.asmr == nil {
				add(group{Source: "asmr1", Name: "asmr1.cc", Error: "asmr1 client unavailable"})
				return
			}
			feed, err := s.asmr.Feed(ctx, asmr.FeedQuery{Page: page, Search: query})
			if err != nil {
				add(group{Source: "asmr1", Name: "asmr1.cc", Error: err.Error()})
				return
			}
			add(group{Source: "asmr1", Name: "asmr1.cc", Items: feed.Items, Total: feed.Total})
		}()
	}
	if source == "all" || source == "asmrgay" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if s.asmrGay == nil {
				add(group{Source: "asmrgay", Name: "基佬中心", Error: "asmrgay client unavailable"})
				return
			}
			result, err := s.asmrGay.Search(ctx, query, page, asmrSearchPerSource)
			if err != nil {
				add(group{Source: "asmrgay", Name: "基佬中心", Error: err.Error()})
				return
			}
			add(group{Source: "asmrgay", Name: "基佬中心", Items: gayItemsJSON(result.Items), Total: result.Total})
		}()
	}
	wg.Wait()

	sort.SliceStable(groups, func(i, j int) bool { return groups[i].Source < groups[j].Source })
	writeJSON(w, http.StatusOK, map[string]any{"query": query, "groups": groups})
}
