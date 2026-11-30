// Package av 提供一套统一的影视资源接口，支持搜索、播放（解析可播放流）与下载。
//
// 设计参考并整合了两个开源项目的核心能力：
//   - NASSAV (https://github.com/Satoing/NASSAV)：多数据源下载器，从站点 HTML 中提取 m3u8 并下载转码。
//   - missav-bot (https://github.com/Syngnat/missav-bot)：MissAV 爬虫，提供最新/搜索/演员/详情列表能力。
//
// 核心抽象：
//
//	Source —— 单个数据源（missav / jable / hohoj / javgg / sextb ...），实现 Search/Latest/Detail/Resolve。
//	Client —— 聚合多个 Source，按优先级调度，对外提供 Search/Latest/Detail/Play/Download。
//
// javgg 片源（javgg.go）：
//
//   - 站点不受 Cloudflare 质询；同一番号的普通版与 LTX 无码版是两篇独立文章
//     （slug 后缀 -reduce-mosaic-ltx），Probe 据此归纳 kind="ltx" / "normal" 变体。
//   - 文章页嵌入 abjav.xyz 播放器：POST /api/stream（带 embed 页 Referer）换取带 token
//     的 HLS 主播放列表，返回多清晰度流（Stream.Format="hls"）；token 绑定请求出口 IP。
//   - LTX 文章的流标记 LTX/Uncensored=true；媒体 CDN（*.97bf1.com）已加入
//     goserver/avMediaHostSuffixes，Web 端可经 /api/hls 中继播放。
//
// sextb 片源（sextb.go）：
//
//   - 搜索走站内 POST /ajax/search；播放地址经 /ajax/player 返回 XOR 加密的 iframe，
//     再解析第三方托管（streamtape / turboplayers）得到 MP4 直链（Stream.Format="mp4"），
//     下载与 Web 播放均按 MP4 直链处理，需带 embed 页 Referer。
//   - 该站独有的 LTX Decensored 发布（[LTX] [Reducing Mosaic]，slug 后缀 -rm）
//     作为独立变体 kind="ltx"（标签 "LTX 无码"），参与排序时优先于 uncensored。
//   - 站点同样在 Cloudflare 之后：403/503 质询会被映射为 ErrChallenge（HTTP 502），
//     需通过 /api/av/cf-cookie 注入 cf_clearance 后重试；出口 IP 或 UA 变化即失效。
//   - Web 端 MP4 中继只放行固定的托管主机后缀白名单（见 goserver/avMediaHostSuffixes），
//     防止 /api/hls/segment 被当作任意 URL 代理（SSRF）。
//
// 典型用法：
//
//	c := av.NewClient()
//	videos, _ := c.Search(ctx, av.Query{Keyword: "SSIS", Limit: 10})
//	stream, _ := c.Play(ctx, "SSIS-001")            // 拿到最优可播放流
//	res, _ := c.Download(ctx, "SSIS-001", "./out", av.DefaultDownloadOptions())
//
// Cloudflare 绕过（分层策略，参考 EchterAlsFake/unofficial-api-for-missav、Alos21750/UAV-Downloader）：
//
//  1. 搜索优先走 Recombee 后端 API（client-rapi-missav.recombee.com，HMAC-SHA1 签名），
//     该域名不在 missav 的 Cloudflare 之后，直连即可、无需代理与指纹伪装（见 recombee.go）。
//  2. 详情页/播放列表等 HTML 仍受 CF 保护，通过 Options.Requester 注入浏览器 TLS/HTTP2 指纹
//     （子包 browser，基于 bogdanfinn/tls-client）。实测需较新指纹（chrome_150 / firefox_135）
//     才能从数据中心 IP 放行；旧指纹会命中 "Just a moment" 托管质询。
//  3. surrit.com 的 HLS 分片校验接近浏览器会话，同样依赖上述指纹 + 正确 Referer 才能下载。
//  4. 若 IP 信誉过差被硬封，可设置 VL_PROXY 走代理，或用可过质询的住宅网络。
//  5. 手动/自动化注入 cf_clearance（彻底免除反复质询）：在 Options.CFCookies 按 host 填入
//     cf_clearance 及其绑定的 UA，或用 Options.CookieProvider 动态提供（见 cfstore.go 的 CFStore，
//     可 JSON 持久化、作为 webview 抓取回填的落点）。命中主机的请求会自动携带该 Cookie 并锁定其 UA
//     ——cf_clearance 与签发时的 UA、出口 IP 绑定，换网络/换代理后需重新抓取。
package av
