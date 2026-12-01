package asmr

// Category 是 WordPress 分类（本站仅「助眠视频分类 / 助眠音频分类」）。
type Category struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Slug  string `json:"slug"`
	Count int    `json:"count"`
}

// Tag 是 WordPress 标签，本站用作创作者/演员名。
type Tag struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Slug  string `json:"slug"`
	Count int    `json:"count"`
}

// Article 是信息流条目与文章元信息。
type Article struct {
	ID          int    `json:"id"`
	Title       string `json:"title"`
	URL         string `json:"url"`
	Slug        string `json:"slug"`
	CoverURL    string `json:"cover_url"`
	PublishedAt string `json:"published_at"`
	Excerpt     string `json:"excerpt"`
	Category    string `json:"category"`
	Tags        []Tag  `json:"tags"`
}

// TagPage 是标签分页（按作品数降序）。
type TagPage struct {
	Items   []Tag `json:"items"`
	Page    int   `json:"page"`
	MaxPage int   `json:"max_page"`
	Total   int   `json:"total"`
	HasNext bool  `json:"has_next"`
}

// FeedPage 是文章分页。
type FeedPage struct {
	Items   []Article `json:"items"`
	Page    int       `json:"page"`
	MaxPage int       `json:"max_page"`
	Total   int       `json:"total"`
	HasNext bool      `json:"has_next"`
}

// Stream 是已解析出的可播放 MP4 源（asmr 站点仅开放最高清晰度）。
type Stream struct {
	URL     string `json:"url"`
	Referer string `json:"referer"`
	Label   string `json:"label"`
	Format  string `json:"format"`
	Size    int64  `json:"size"`
	Height  int    `json:"height"`
}

// ArticleDetail 是文章详情：无内嵌播放器（音频分类）时 Playable=false 并带说明。
type ArticleDetail struct {
	Article     Article  `json:"article"`
	ContentText string   `json:"content_text"`
	Streams     []Stream `json:"streams"`
	Playable    bool     `json:"playable"`
	Message     string   `json:"message"`
}

// Home 是专区首屏：分类 + 高频标签。
type Home struct {
	Categories []Category `json:"categories"`
	Tags       []Tag      `json:"tags"`
}

// --- WordPress REST wire types ---

type wpRendered struct {
	Rendered string `json:"rendered"`
}

type wpPostSummary struct {
	ID            int        `json:"id"`
	Date          string     `json:"date"`
	Slug          string     `json:"slug"`
	Link          string     `json:"link"`
	Title         wpRendered `json:"title"`
	Excerpt       wpRendered `json:"excerpt"`
	FeaturedMedia int        `json:"featured_media"`
	Categories    []int      `json:"categories"`
	Tags          []int      `json:"tags"`
	Yoast         *wpYoast   `json:"yoast_head_json"`
}

type wpPost struct {
	wpPostSummary
	Content wpRendered `json:"content"`
}

type wpYoast struct {
	OgImage []struct {
		URL string `json:"url"`
	} `json:"og_image"`
}

type wpTag struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Slug  string `json:"slug"`
	Count int    `json:"count"`
}

type wpCategory struct {
	ID    int    `json:"id"`
	Name  string `json:"name"`
	Slug  string `json:"slug"`
	Count int    `json:"count"`
}
