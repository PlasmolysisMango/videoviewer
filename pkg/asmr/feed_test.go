package asmr

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func newFeedTestClient(t *testing.T) (*Client, *atomic.Int32) {
	t.Helper()
	var categoryHits atomic.Int32
	mux := http.NewServeMux()

	mux.HandleFunc("/wp-json/wp/v2/categories", func(w http.ResponseWriter, r *http.Request) {
		categoryHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `[
			{"id":1,"name":"助眠视频分类","slug":"zm","count":7292},
			{"id":441,"name":"助眠音频分类","slug":"yp","count":171}
		]`)
	})

	mux.HandleFunc("/wp-json/wp/v2/tags", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("include") {
		case "":
			fmt.Fprint(w, `[
				{"id":57,"name":"圈圈","slug":"qq","count":185},
				{"id":25,"name":"小泠蝶子","slug":"xiaoling","count":163}
			]`)
		default:
			fmt.Fprint(w, `[
				{"id":495,"name":"竹叶-z","slug":"zhuyez","count":42},
				{"id":88,"name":"芝芝","slug":"zhizhi","count":30}
			]`)
		}
	})

	mux.HandleFunc("/wp-json/wp/v2/posts", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if slug := q.Get("slug"); slug != "" {
			if slug != "audio-post" {
				http.NotFound(w, r)
				return
			}
			fmt.Fprint(w, `[{
				"id":123,"date":"2026-11-30T10:00:00","slug":"audio-post",
				"link":"https://www.asmr1.cc/audio-post/",
				"title":{"rendered":"南晚姐姐 &#8211; 音频"},
				"excerpt":{"rendered":"<p>音频摘要</p>"},
				"featured_media":0,"categories":[441],"tags":[495],
				"yoast_head_json":{"og_image":[{"url":"https://www.asmr1.cc/a.webp"}]},
				"content":{"rendered":""}
			}]`)
			return
		}
		if q.Get("page") != "2" || q.Get("per_page") != "20" ||
			q.Get("categories") != "1" || q.Get("tags") != "57" || q.Get("search") != "南晚" {
			http.Error(w, "unexpected query: "+r.URL.RawQuery, http.StatusBadRequest)
			return
		}
		w.Header().Set("X-WP-Total", "42")
		w.Header().Set("X-WP-TotalPages", "3")
		fmt.Fprint(w, `[{
			"id":28327,"date":"2026-12-01T09:07:45","slug":"post-one",
			"link":"https://www.asmr1.cc/post-one/",
			"title":{"rendered":"竹叶-z &amp; 芝芝"},
			"excerpt":{"rendered":"<p>甜耳 <b>吹气</b></p>"},
			"featured_media":11,"categories":[1],"tags":[495,88],
			"yoast_head_json":{"og_image":[{"url":"https://www.asmr1.cc/cover.webp"}]}
		},{
			"id":28326,"date":"2026-11-30T09:07:45","slug":"post-two",
			"link":"https://www.asmr1.cc/post-two/",
			"title":{"rendered":"无封面"},
			"excerpt":{"rendered":""},
			"featured_media":0,"categories":[1],"tags":[]
		}]`)
	})

	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	client, err := New(Options{BaseURL: server.URL})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	return client, &categoryHits
}

func TestFeedFiltersAndEnriches(t *testing.T) {
	client, _ := newFeedTestClient(t)
	page, err := client.Feed(context.Background(), FeedQuery{Page: 2, Category: 1, Tag: 57, Search: "南晚"})
	if err != nil {
		t.Fatalf("feed: %v", err)
	}
	if page.Total != 42 || page.MaxPage != 3 || !page.HasNext || page.Page != 2 {
		t.Fatalf("paging = %+v", page)
	}
	if len(page.Items) != 2 {
		t.Fatalf("items = %d", len(page.Items))
	}
	first := page.Items[0]
	if first.Title != "竹叶-z & 芝芝" {
		t.Fatalf("title = %q", first.Title)
	}
	if first.Excerpt != "甜耳 吹气" {
		t.Fatalf("excerpt = %q", first.Excerpt)
	}
	if first.Category != "助眠视频分类" {
		t.Fatalf("category = %q", first.Category)
	}
	if len(first.Tags) != 2 || first.Tags[0].Name != "竹叶-z" || first.Tags[1].Name != "芝芝" {
		t.Fatalf("tags = %+v", first.Tags)
	}
	if first.CoverURL != "https://www.asmr1.cc/cover.webp" {
		t.Fatalf("cover = %q", first.CoverURL)
	}
	if page.Items[1].CoverURL != "" {
		t.Fatalf("second cover = %q, want empty", page.Items[1].CoverURL)
	}
}

func TestCategoriesCached(t *testing.T) {
	client, hits := newFeedTestClient(t)
	for i := 0; i < 3; i++ {
		if _, err := client.Categories(context.Background()); err != nil {
			t.Fatalf("categories: %v", err)
		}
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("category requests = %d, want 1", got)
	}
}

func TestArticleAudioPostHasNoStream(t *testing.T) {
	client, _ := newFeedTestClient(t)
	detail, err := client.Article(context.Background(), 0, "audio-post")
	if err != nil {
		t.Fatalf("article: %v", err)
	}
	if detail.Playable || len(detail.Streams) != 0 {
		t.Fatalf("playable=%v streams=%d", detail.Playable, len(detail.Streams))
	}
	if detail.Message != audioOnlyMessage {
		t.Fatalf("message = %q", detail.Message)
	}
	if detail.Article.Category != "助眠音频分类" {
		t.Fatalf("category = %q", detail.Article.Category)
	}
	if detail.Article.Title != "南晚姐姐 – 音频" {
		t.Fatalf("title = %q", detail.Article.Title)
	}
	if len(detail.Article.Tags) != 1 || detail.Article.Tags[0].Name != "竹叶-z" {
		t.Fatalf("tags = %+v", detail.Article.Tags)
	}
	if !strings.Contains(detail.Article.CoverURL, "a.webp") {
		t.Fatalf("cover = %q", detail.Article.CoverURL)
	}
}

func TestTagsPaging(t *testing.T) {
	client, _ := newFeedTestClient(t)
	page, err := client.Tags(context.Background(), "", 1, 2)
	if err != nil {
		t.Fatalf("tags: %v", err)
	}
	if len(page.Items) != 2 || page.Items[0].Name != "圈圈" {
		t.Fatalf("tags = %+v", page.Items)
	}
}
