package goserver

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"videoviewer/pkg/asmr"
)

// ASMR 专区（asmr1.cc）：WordPress REST 提供分类/标签/信息流/正文，
// abyssplayer 嵌入由 pkg/asmr 解析为 *.sssrr.org 的 MP4 直链，播放经
// /api/hls/segment 中继（加密头 Referer 由后端补齐）。

const asmrTimeout = 45 * time.Second

// asmrMediaHostAllowed 仅放行 asmr 视频托管域名（abyssplayer 的分域名 CDN）。
func asmrMediaHostAllowed(host string) bool {
	host = strings.ToLower(strings.TrimSpace(host))
	return host == "sssrr.org" || strings.HasSuffix(host, ".sssrr.org")
}

func (s *Server) requireAsmr(w http.ResponseWriter) bool {
	if s.asmr == nil {
		writeError(w, http.StatusServiceUnavailable, "asmr client unavailable")
		return false
	}
	return true
}

// handleAsmrHome 返回分类与高频标签（专区首屏一次取回）。
func (s *Server) handleAsmrHome(w http.ResponseWriter, r *http.Request) {
	if !s.requireAsmr(w) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), asmrTimeout)
	defer cancel()
	home, err := s.asmr.Home(ctx)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, home)
}

// handleAsmrTags 标签分页（按作品数降序）；q 非空时按名称搜索。
func (s *Server) handleAsmrTags(w http.ResponseWriter, r *http.Request) {
	if !s.requireAsmr(w) {
		return
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	perPage, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
	ctx, cancel := context.WithTimeout(r.Context(), asmrTimeout)
	defer cancel()
	tags, err := s.asmr.Tags(ctx, r.URL.Query().Get("q"), page, perPage)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, tags)
}

// handleAsmrFeed 文章分页：category / tag 为 id，q 为关键词。
func (s *Server) handleAsmrFeed(w http.ResponseWriter, r *http.Request) {
	if !s.requireAsmr(w) {
		return
	}
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	category, _ := strconv.Atoi(q.Get("category"))
	tag, _ := strconv.Atoi(q.Get("tag"))
	ctx, cancel := context.WithTimeout(r.Context(), asmrTimeout)
	defer cancel()
	feed, err := s.asmr.Feed(ctx, asmr.FeedQuery{
		Page:     page,
		Category: category,
		Tag:      tag,
		Search:   q.Get("q"),
	})
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, feed)
}

// handleAsmrArticle 文章详情：返回元信息与已解析的播放源（音频分类无源）。
func (s *Server) handleAsmrArticle(w http.ResponseWriter, r *http.Request) {
	if !s.requireAsmr(w) {
		return
	}
	id, _ := strconv.Atoi(r.URL.Query().Get("id"))
	slug := strings.TrimSpace(r.URL.Query().Get("slug"))
	if id <= 0 && slug == "" {
		writeError(w, http.StatusBadRequest, "id or slug parameter required")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), asmrTimeout)
	defer cancel()
	detail, err := s.asmr.Article(ctx, id, slug)
	if err != nil {
		status := http.StatusBadGateway
		if strings.Contains(err.Error(), "not found") {
			status = http.StatusNotFound
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, detail)
}
