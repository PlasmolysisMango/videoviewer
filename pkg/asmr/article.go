package asmr

import (
	"context"
	"fmt"
	"net/url"
	"strings"
)

const articleFields = "id,date,slug,link,title,excerpt,featured_media,categories,tags,yoast_head_json,content"

const (
	audioOnlyMessage  = "音频类内容无内嵌播放源，需通过机器人下载收听"
	noStreamMessage   = "该内容暂无内嵌播放源"
	resolveErrMessage = "片源暂时无法解析，请稍后重试"
)

// Article 返回文章详情；若正文包含 abyssplayer 嵌入则同时解析播放源。
func (c *Client) Article(ctx context.Context, id int, slug string) (*ArticleDetail, error) {
	var post wpPost
	if id > 0 {
		raw := fmt.Sprintf("%s/wp-json/wp/v2/posts/%d?_fields=%s", c.base, id, url.QueryEscape(articleFields))
		if _, err := c.getJSON(ctx, raw, &post); err != nil {
			return nil, err
		}
	} else if slug = strings.TrimSpace(slug); slug != "" {
		raw := fmt.Sprintf("%s/wp-json/wp/v2/posts?slug=%s&per_page=1&_fields=%s",
			c.base, url.QueryEscape(slug), url.QueryEscape(articleFields))
		var posts []wpPost
		if _, err := c.getJSON(ctx, raw, &posts); err != nil {
			return nil, err
		}
		if len(posts) == 0 {
			return nil, fmt.Errorf("asmr: article not found: %s", slug)
		}
		post = posts[0]
	} else {
		return nil, fmt.Errorf("asmr: article id or slug required")
	}

	cats, _ := c.Categories(ctx)
	catNames := make(map[int]string, len(cats))
	for _, cat := range cats {
		catNames[cat.ID] = cat.Name
	}
	tagMap, err := c.tagNames(ctx, post.Tags)
	if err != nil {
		tagMap = map[int]Tag{}
	}

	article := Article{
		ID:          post.ID,
		Title:       cleanText(post.Title.Rendered),
		URL:         post.Link,
		Slug:        post.Slug,
		CoverURL:    coverOf(post.wpPostSummary),
		PublishedAt: post.Date,
		Excerpt:     cleanText(post.Excerpt.Rendered),
		Tags:        make([]Tag, 0, len(post.Tags)),
	}
	for _, tagID := range post.Tags {
		if tag, ok := tagMap[tagID]; ok {
			article.Tags = append(article.Tags, tag)
		}
	}
	for _, catID := range post.Categories {
		if name := catNames[catID]; name != "" {
			if article.Category == "" {
				article.Category = name
			}
			if strings.Contains(name, "音频") {
				article.Category = name
				break
			}
		}
	}
	if article.CoverURL == "" {
		article.CoverURL = c.featuredImage(ctx, post.FeaturedMedia)
	}

	detail := &ArticleDetail{
		Article:     article,
		ContentText: cleanText(post.Content.Rendered),
		Streams:     []Stream{},
	}
	playerURL := EmbedURLFromContent(post.Content.Rendered)
	if playerURL == "" {
		detail.Message = noStreamMessage
		if strings.Contains(article.Category, "音频") {
			detail.Message = audioOnlyMessage
		}
		return detail, nil
	}

	streams, err := c.streamsForEmbed(ctx, playerURL, article.URL)
	if err != nil || len(streams) == 0 {
		detail.Message = resolveErrMessage
		return detail, nil
	}
	detail.Streams = streams
	detail.Playable = true
	return detail, nil
}

func (c *Client) featuredImage(ctx context.Context, mediaID int) string {
	if mediaID <= 0 {
		return ""
	}
	raw := fmt.Sprintf("%s/wp-json/wp/v2/media/%d?_fields=source_url", c.base, mediaID)
	var media struct {
		SourceURL string `json:"source_url"`
	}
	if _, err := c.getJSON(ctx, raw, &media); err != nil {
		return ""
	}
	return strings.TrimSpace(media.SourceURL)
}
