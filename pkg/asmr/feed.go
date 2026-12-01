package asmr

import (
	"context"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const categoriesTTL = 30 * time.Minute

var htmlTagRe = regexp.MustCompile(`<[^>]*>`)

// Categories 返回有内容的分类（带 30 分钟缓存）。
func (c *Client) Categories(ctx context.Context) ([]Category, error) {
	c.mu.Lock()
	if len(c.cats) > 0 && time.Since(c.catsAt) < categoriesTTL {
		cats := append([]Category(nil), c.cats...)
		c.mu.Unlock()
		return cats, nil
	}
	c.mu.Unlock()

	q := url.Values{}
	q.Set("per_page", "100")
	q.Set("orderby", "count")
	q.Set("order", "desc")
	q.Set("_fields", "id,name,slug,count")
	var raw []wpCategory
	if _, err := c.getJSON(ctx, c.base+"/wp-json/wp/v2/categories?"+q.Encode(), &raw); err != nil {
		return nil, err
	}
	cats := make([]Category, 0, len(raw))
	for _, item := range raw {
		if item.Count <= 0 {
			continue
		}
		cats = append(cats, Category{ID: item.ID, Name: html.UnescapeString(item.Name), Slug: item.Slug, Count: item.Count})
	}

	c.mu.Lock()
	c.cats = cats
	c.catsAt = time.Now()
	c.mu.Unlock()
	return append([]Category(nil), cats...), nil
}

// Tags 返回按作品数降序的标签分页；query 非空时按名称搜索。
func (c *Client) Tags(ctx context.Context, query string, page, perPage int) (TagPage, error) {
	if page < 1 {
		page = 1
	}
	if perPage <= 0 || perPage > 100 {
		perPage = 30
	}
	q := url.Values{}
	q.Set("per_page", strconv.Itoa(perPage))
	q.Set("page", strconv.Itoa(page))
	q.Set("orderby", "count")
	q.Set("order", "desc")
	q.Set("_fields", "id,name,slug,count")
	if query = strings.TrimSpace(query); query != "" {
		q.Set("search", query)
	}
	var raw []wpTag
	header, err := c.getJSON(ctx, c.base+"/wp-json/wp/v2/tags?"+q.Encode(), &raw)
	if err != nil {
		return TagPage{}, err
	}
	res := TagPage{Page: page, Items: make([]Tag, 0, len(raw))}
	for _, item := range raw {
		if item.Count <= 0 {
			continue
		}
		res.Items = append(res.Items, Tag{ID: item.ID, Name: html.UnescapeString(item.Name), Slug: item.Slug, Count: item.Count})
	}
	res.Total, res.MaxPage = pageTotals(header)
	res.HasNext = res.MaxPage > page
	return res, nil
}

// Home 返回专区首屏：分类与高频标签（首页即用，不做额外分页）。
func (c *Client) Home(ctx context.Context) (Home, error) {
	cats, err := c.Categories(ctx)
	if err != nil {
		return Home{}, err
	}
	tags, err := c.Tags(ctx, "", 1, 30)
	if err != nil {
		return Home{}, err
	}
	return Home{Categories: cats, Tags: tags.Items}, nil
}

// FeedQuery 描述信息流筛选条件。
type FeedQuery struct {
	Page     int
	Category int
	Tag      int
	Search   string
}

// Feed 返回文章分页（封面取 Yoast og:image，标签名由 id 批量回填）。
func (c *Client) Feed(ctx context.Context, query FeedQuery) (FeedPage, error) {
	page := query.Page
	if page < 1 {
		page = 1
	}
	q := url.Values{}
	q.Set("per_page", strconv.Itoa(feedPageSize))
	q.Set("page", strconv.Itoa(page))
	q.Set("orderby", "date")
	q.Set("order", "desc")
	q.Set("_fields", "id,date,slug,link,title,excerpt,featured_media,categories,tags,yoast_head_json")
	if query.Category > 0 {
		q.Set("categories", strconv.Itoa(query.Category))
	}
	if query.Tag > 0 {
		q.Set("tags", strconv.Itoa(query.Tag))
	}
	if search := strings.TrimSpace(query.Search); search != "" {
		q.Set("search", search)
	}
	var raw []wpPostSummary
	header, err := c.getJSON(ctx, c.base+"/wp-json/wp/v2/posts?"+q.Encode(), &raw)
	if err != nil {
		return FeedPage{}, err
	}

	cats, _ := c.Categories(ctx)
	catNames := make(map[int]string, len(cats))
	for _, cat := range cats {
		catNames[cat.ID] = cat.Name
	}

	ids := make([]int, 0, len(raw)*2)
	for _, post := range raw {
		ids = append(ids, post.Tags...)
	}
	tagNames, err := c.tagNames(ctx, ids)
	if err != nil {
		tagNames = map[int]Tag{}
	}

	items := make([]Article, 0, len(raw))
	for _, post := range raw {
		article := Article{
			ID:          post.ID,
			Title:       cleanText(post.Title.Rendered),
			URL:         post.Link,
			Slug:        post.Slug,
			CoverURL:    coverOf(post),
			PublishedAt: post.Date,
			Excerpt:     cleanText(post.Excerpt.Rendered),
			Tags:        make([]Tag, 0, len(post.Tags)),
		}
		for _, id := range post.Tags {
			if tag, ok := tagNames[id]; ok {
				article.Tags = append(article.Tags, tag)
			}
		}
		if len(post.Categories) > 0 {
			article.Category = catNames[post.Categories[0]]
		}
		items = append(items, article)
	}

	res := FeedPage{Page: page, Items: items}
	res.Total, res.MaxPage = pageTotals(header)
	res.HasNext = res.MaxPage > page
	return res, nil
}

// tagNames 批量回填标签名（WordPress include 上限 100/次）。
func (c *Client) tagNames(ctx context.Context, ids []int) (map[int]Tag, error) {
	result := make(map[int]Tag, len(ids))
	seen := make(map[int]struct{}, len(ids))
	unique := make([]int, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	for start := 0; start < len(unique); start += 100 {
		end := start + 100
		if end > len(unique) {
			end = len(unique)
		}
		chunk := unique[start:end]
		q := url.Values{}
		q.Set("include", intsCSV(chunk))
		q.Set("per_page", "100")
		q.Set("_fields", "id,name,slug,count")
		q.Set("orderby", "include")
		var raw []wpTag
		if _, err := c.getJSON(ctx, c.base+"/wp-json/wp/v2/tags?"+q.Encode(), &raw); err != nil {
			return result, err
		}
		for _, item := range raw {
			result[item.ID] = Tag{ID: item.ID, Name: html.UnescapeString(item.Name), Slug: item.Slug, Count: item.Count}
		}
	}
	return result, nil
}

func pageTotals(header http.Header) (total, maxPage int) {
	if header == nil {
		return 0, 0
	}
	total, _ = strconv.Atoi(header.Get("X-WP-Total"))
	maxPage, _ = strconv.Atoi(header.Get("X-WP-TotalPages"))
	return total, maxPage
}

func intsCSV(items []int) string {
	var b strings.Builder
	for i, item := range items {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Itoa(item))
	}
	return b.String()
}

func coverOf(post wpPostSummary) string {
	if post.Yoast != nil {
		for _, image := range post.Yoast.OgImage {
			if strings.TrimSpace(image.URL) != "" {
				return image.URL
			}
		}
	}
	return ""
}

func cleanText(raw string) string {
	text := htmlTagRe.ReplaceAllString(raw, " ")
	text = html.UnescapeString(text)
	return strings.Join(strings.Fields(text), " ")
}
