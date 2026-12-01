package asmr

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// abyssplayer 播放器协议（逆向自 player.abyssplayer.com 的 core.bundle.js）：
//   - 页面内 const datas = "<base64>"，解出 {user_id, slug, md5_id, media}；
//   - media 为 AES-256-CTR 密文，密钥/计数器是 MD5("user_id:slug:md5_id") 的
//     hex 字符串（32 字节 ASCII），计数器取其前 16 字节；
//   - 解出 sources/domains；播放地址 = https://<含 sub 的域名>/sora/<size>/<token>，
//     token = base64(base64(AES-256-CTR(path)))，path =
//     /mp4/<md5_id>/<res_id>/<size>?v=<slug>，密钥/计数器是 MD5(数字串各字符的
//     数值字节) 的 hex 字符串；
//   - 站点只为最高清晰度开 /sora（播放器取 res_id 最大的源），其余清晰度 404。

var (
	playerURLRe   = regexp.MustCompile(`(?:https?:)?//[A-Za-z0-9.-]+\.abyssplayer\.com/[A-Za-z0-9]+`)
	datasRe       = regexp.MustCompile(`const\s+datas\s*=\s*"([^"]*)"`)
	labelHeightRe = regexp.MustCompile(`(\d+)`)
)

type datasPayload struct {
	Slug   string `json:"slug"`
	MD5ID  scalar `json:"md5_id"`
	UserID scalar `json:"user_id"`
	Media  string `json:"media"`
}

type mediaPayload struct {
	MP4 *struct {
		Sources []mediaSource `json:"sources"`
		Domains []string      `json:"domains"`
	} `json:"mp4"`
}

type mediaSource struct {
	Label  string `json:"label"`
	ResID  int    `json:"res_id"`
	Size   int64  `json:"size"`
	Codec  string `json:"codec"`
	Status *bool  `json:"status"`
	Sub    string `json:"sub"`
	URL    string `json:"url"`
}

// scalar 兼容 WordPress/播放器里数字或字符串形式的 id。
type scalar string

func (s *scalar) UnmarshalJSON(b []byte) error {
	var str string
	if err := json.Unmarshal(b, &str); err == nil {
		*s = scalar(str)
		return nil
	}
	var num json.Number
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&num); err == nil {
		*s = scalar(num.String())
		return nil
	}
	*s = scalar(strings.TrimSpace(string(b)))
	return nil
}

// PlayerURLFromContent 提取文章正文中的 abyssplayer 嵌入地址。
func PlayerURLFromContent(content string) string {
	match := playerURLRe.FindString(content)
	if match == "" {
		return ""
	}
	if strings.HasPrefix(match, "//") {
		return "https:" + match
	}
	return match
}

// ResolveStreams 解析播放器页面，返回最高清晰度的可播放 MP4 源。
func (c *Client) ResolveStreams(ctx context.Context, playerURL string) ([]Stream, error) {
	pu, err := url.Parse(playerURL)
	if err != nil || !hostSuffix(pu.Hostname(), "abyssplayer.com") {
		return nil, fmt.Errorf("asmr: player host not allowed: %s", playerURL)
	}
	if streams, ok := c.cachedStreams(playerURL); ok {
		return streams, nil
	}

	body, _, err := c.get(ctx, playerURL, maxPlayerBytes)
	if err != nil {
		return nil, err
	}
	streams, err := parsePlayerPage(body, playerURL)
	if err != nil {
		return nil, err
	}
	c.cacheStreams(playerURL, streams)
	return streams, nil
}

// parsePlayerPage 从播放器页面提取 datas、解密媒体元数据并构造播放源。
func parsePlayerPage(body []byte, playerURL string) ([]Stream, error) {
	datasMatch := datasRe.FindSubmatch(body)
	if datasMatch == nil {
		return nil, fmt.Errorf("asmr: datas not found in %s", playerURL)
	}
	rawDatas, err := base64.StdEncoding.DecodeString(string(datasMatch[1]))
	if err != nil {
		return nil, fmt.Errorf("asmr: decode datas: %w", err)
	}

	var datas datasPayload
	if err := json.Unmarshal([]byte(latin1String(rawDatas)), &datas); err != nil {
		return nil, fmt.Errorf("asmr: parse datas: %w", err)
	}
	plain, err := decryptMedia(datas)
	if err != nil {
		return nil, err
	}
	var media mediaPayload
	if err := json.Unmarshal(plain, &media); err != nil {
		return nil, fmt.Errorf("asmr: parse media: %w", err)
	}
	if media.MP4 == nil {
		return nil, fmt.Errorf("asmr: no mp4 in media")
	}

	best := topSource(media.MP4.Sources)
	if best == nil {
		return nil, fmt.Errorf("asmr: no playable source")
	}
	host := bestHost(best, media.MP4.Domains)
	if host == "" {
		return nil, fmt.Errorf("asmr: no media host for %s", best.Label)
	}

	path := fmt.Sprintf("/mp4/%s/%d/%d?v=%s", datas.MD5ID, best.ResID, best.Size, datas.Slug)
	streamURL := fmt.Sprintf("https://%s/sora/%d/%s", host, best.Size, streamToken(best.Size, path))
	return []Stream{{
		URL:     streamURL,
		Referer: playerURL,
		Label:   best.Label,
		Format:  "mp4",
		Size:    best.Size,
		Height:  labelHeight(best.Label),
	}}, nil
}

func decryptMedia(datas datasPayload) ([]byte, error) {
	if datas.Media == "" {
		return nil, fmt.Errorf("asmr: empty media")
	}
	seed := fmt.Sprintf("%s:%s:%s", datas.UserID, datas.Slug, datas.MD5ID)
	sum := md5.Sum([]byte(seed))
	key := []byte(hex.EncodeToString(sum[:]))
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	cipherText := latin1Bytes(datas.Media)
	plain := make([]byte, len(cipherText))
	cipher.NewCTR(block, key[:16]).XORKeyStream(plain, cipherText)
	return plain, nil
}

// streamToken 复刻播放器 _0xfe270e：密钥/计数器 = MD5(数字字符的 0-9 数值字节)。
func streamToken(size int64, path string) string {
	digits := []byte(strconv.FormatInt(size, 10))
	seed := make([]byte, len(digits))
	for i, digit := range digits {
		seed[i] = digit - '0'
	}
	sum := md5.Sum(seed)
	key := []byte(hex.EncodeToString(sum[:]))
	block, err := aes.NewCipher(key)
	if err != nil {
		return ""
	}
	cipherText := make([]byte, len(path))
	cipher.NewCTR(block, key[:16]).XORKeyStream(cipherText, []byte(path))
	inner := strings.TrimRight(base64.StdEncoding.EncodeToString(cipherText), "=")
	return strings.TrimRight(base64.StdEncoding.EncodeToString([]byte(inner)), "=")
}

func topSource(sources []mediaSource) *mediaSource {
	var best *mediaSource
	for i := range sources {
		source := &sources[i]
		if source.Size <= 0 || source.ResID <= 0 || source.ResID >= 5 {
			continue
		}
		if source.Status != nil && !*source.Status {
			continue
		}
		if strings.EqualFold(source.Codec, "h265") {
			continue
		}
		if best == nil || source.ResID > best.ResID {
			best = source
		}
	}
	return best
}

func bestHost(source *mediaSource, domains []string) string {
	if source.Sub != "" {
		for _, domain := range domains {
			if strings.Contains(domain, source.Sub) {
				return domain
			}
		}
	}
	if source.URL != "" {
		if pu, err := url.Parse(source.URL); err == nil {
			return pu.Hostname()
		}
	}
	if len(domains) > 0 {
		return domains[0]
	}
	return ""
}

func labelHeight(label string) int {
	match := labelHeightRe.FindString(label)
	if match == "" {
		return 0
	}
	height, _ := strconv.Atoi(match)
	return height
}

func latin1String(raw []byte) string {
	runes := make([]rune, len(raw))
	for i, b := range raw {
		runes[i] = rune(b)
	}
	return string(runes)
}

func latin1Bytes(text string) []byte {
	out := make([]byte, 0, len(text))
	for _, r := range text {
		out = append(out, byte(r))
	}
	return out
}
