// Package goserver provides an embeddable HTTP server for the videoviewer app.
// It exposes pkg/javdb and pkg/av capabilities as a REST API for Flutter frontend.
//
// This package is designed to be used in two ways:
//   - As a standalone executable via cmd/javdbserver
//   - Embedded in Flutter app via gomobile (Android) or subprocess (Windows)
package goserver

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"videoviewer/pkg/aacg"
	"videoviewer/pkg/asmr"
	"videoviewer/pkg/asmrgay"
	"videoviewer/pkg/av"
	"videoviewer/pkg/av/browser"
	"videoviewer/pkg/javdb"
	"videoviewer/pkg/subs"
	"videoviewer/pkg/subsync"
	"videoviewer/pkg/telegram"
)

// Config holds the server configuration.
type Config struct {
	// Addr is the HTTP listen address (e.g., "127.0.0.1:18888")
	Addr string
	// APIBase is the JavDB API base URL
	APIBase string
	// Token is the JavDB App JWT token
	Token string
	// Cookie is the JavDB web session cookie
	Cookie string
	// DownloadDir is the directory for downloaded files
	DownloadDir string
	// Proxy is the HTTP/SOCKS5 proxy URL (e.g., "http://127.0.0.1:7890" or "socks5://127.0.0.1:7891")
	Proxy string
	// AACGEntryURL is the AACG section entry URL (starting point of mirror discovery).
	AACGEntryURL string
	// ToolsDir is a directory containing the native subtitle-alignment helpers
	// (libalass.so/libffmpeg.so/libffprobe.so on Android). Empty disables it.
	ToolsDir string
	// Explicit helper paths. Empty falls back to environment, ToolsDir, PATH.
	AlassPath    string
	FFmpegPath   string
	FFprobePath  string
	WhisperPath  string
	WhisperModel string
}

// DefaultConfig returns a Config with sensible defaults.
func DefaultConfig() Config {
	return Config{
		Addr:         "127.0.0.1:18888",
		APIBase:      javdb.DefaultAPIBase,
		AACGEntryURL: aacg.DefaultEntryURL,
	}
}

// Server holds the javdb client, av client, and configuration.
type Server struct {
	javdb *javdb.Client
	av    *av.Client
	// subs is created lazily on first subtitle request (see subtitlesClient).
	subs *subs.Client
	// dl 是下载队列管理器（异步任务、进度与调度，见 downloads.go）。
	dl  *downloadManager
	cfg Config

	// 字幕自动校准（见 subtitlesync.go）。syncSettingsPath 为设置落盘位置，
	// syncToken 只用于本机 ffmpeg 中继请求，永不下发客户端。
	sync             *subsync.Manager
	syncSettingsPath string
	syncToken        string
	syncLimiter      syncLimiter
	prewarm          *prewarmScheduler

	// username/password 是保存的 JavDB 凭据（来自登录或 session.json），
	// JWT 失效时用于自动重登；与 auth 中间件无关，永不返回给前端。
	username, password string

	// imgClient 转发 Web 前端的图片请求（绕过第三方 CDN 的 CORS 限制）。
	imgClient *http.Client
	// mediaClient 转发 HLS/MP4 媒体（无整体超时，避免慢速代理下整段被截断）。
	mediaClient *http.Client
	httpServer  *http.Server

	// cfStore 持久化 /api/av/cf-cookie 注入的 Cloudflare 凭证（跨重启复用）。
	cfStore *av.CFStore

	mu      sync.Mutex
	running bool

	// syncMu serializes /api/sync/run and /api/sync/rebind.
	syncMu sync.Mutex
	// localToken is the per-install capability token required by native sync
	// and auth-status endpoints (see local_token.go).
	localToken string

	// 主动重登（见 session.go refreshSessionIfExpired）：authMu 保证同一时刻
	// 只有一次登录在途，authTriedAt 限制失败后的重试频率。
	authMu      sync.Mutex
	authTriedAt time.Time

	// AV 探测结果缓存（key="source|code"，见 handleAVProbe）：上游站点
	// 抓取重而探测结果变化慢，详情页反复进出时复用。
	avProbeMu    sync.Mutex
	avProbeCache map[string]avProbeEntry

	// AACG 专栏：镜像发现结果缓存（见 aacg_handlers.go）。
	aacg       *aacg.Client
	aacgMu     sync.Mutex
	aacgTarget aacg.Target
	aacgAt     time.Time

	// aacgKnown 是最近一次成功发现（或跨重启恢复）的镜像列表，发现失败时
	// 作为兜底候选（持久化见 aacg_targets.go）；由 aacgMu 保护。
	aacgKnown []aacg.Target

	// AACG 媒体主机动态注册表：文章响应与已放行 playlist 的内层 URI 注册，
	// HLS 代理据此放行随机轮换的 CDN 域名（TTL 12h、容量 512，零值可用）。
	aacgMediaMu    sync.Mutex
	aacgMediaHosts map[string]time.Time

	// asmr 专区：asmr1.cc 的 WordPress 内容与 abyssplayer 播放源解析（见
	// asmr_handlers.go）；播放走 https://*.sssrr.org/sora 的 MP4 直链。
	asmr *asmr.Client
	// asmrGay 是第二数据源（asmrgay.com/OpenList 文件站，见 asmrgay_handlers.go）。
	asmrGay *asmrgay.Client

	// tg 是 Telegram 用户账号接入（见 telegram_handlers.go）；初始化失败时
	// 为 nil，仅 Telegram 路由返回 503，不影响其他功能。
	tg TelegramService
	// tgJoin 是加入频道的本地风控闸门（60s 冷却 + 每日上限 + flood 阻断）。
	tgJoin   *telegramJoinGate
	tgGateMu sync.Mutex
}

// newUpstreamTransport 构造带代理与连接复用的传输层。HLS 播放器会并发请求
// 多个分片，默认 MaxIdleConnsPerHost=2 会导致频繁重建代理/TLS 连接，在
// 高延迟链路上每个分片都多付一次握手成本。
func newUpstreamTransport(proxy string) *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if proxy != "" {
		if pu, err := url.Parse(proxy); err == nil {
			tr.Proxy = http.ProxyURL(pu)
		}
	}
	tr.MaxIdleConns = 64
	tr.MaxIdleConnsPerHost = 16
	tr.IdleConnTimeout = 90 * time.Second
	return tr
}

// New creates a new Server with the given configuration.
func New(cfg Config) (*Server, error) {
	// Build javdb client options
	opts := []javdb.Option{
		javdb.WithAPIBase(cfg.APIBase),
		javdb.WithSites("https://javdb.com"),
	}
	if cfg.Token != "" {
		opts = append(opts, javdb.WithAppToken(cfg.Token))
	}
	if cfg.Cookie != "" {
		opts = append(opts, javdb.WithCookie(cfg.Cookie))
	}
	// 配置未显式给凭据时，恢复上次会话的登录态（重启不丢登录），
	// 并带上保存的用户名/密码供 JWT 失效时自动重登。
	var savedUser, savedPass string
	if cfg.Cookie == "" && cfg.Token == "" {
		cookie, appToken, username, password := loadSession()
		if cookie != "" || appToken != "" || username != "" {
			log.Printf("goserver: restoring persisted JavDB session")
			if cookie != "" {
				opts = append(opts, javdb.WithCookie(cookie))
			}
			if appToken != "" {
				opts = append(opts, javdb.WithAppToken(appToken))
			}
			savedUser, savedPass = username, password
		}
	}
	if cfg.Proxy != "" {
		opts = append(opts, javdb.WithProxy(cfg.Proxy))
	}

	javdbClient, err := javdb.New(opts...)
	if err != nil {
		return nil, err
	}

	// Build av client (MissAV/Jable/HohoJ).
	// MissAV/Jable 位于 Cloudflare 之后，标准库 Transport 会被 403 拦截，
	// 因此默认注入 tls-client 浏览器指纹（同 cmd/vl 的做法）；代理一并下沉到 requester。
	avOpts := av.ClientOptions{}
	if r, err := browser.New(browser.Options{
		Profile:        "chrome_150",
		Proxy:          cfg.Proxy,
		Timeout:        25 * time.Second,
		FollowRedirect: true,
	}); err == nil {
		avOpts.HTTP = av.Options{Requester: r}
	} else {
		log.Printf("goserver: browser profile init failed (%v), falling back to std transport", err)
		avOpts.HTTP = av.Options{Proxy: cfg.Proxy}
	}
	// CF 凭证持久化：前端通过 /api/av/cf-cookie 注入的 cf_clearance（与出口 IP+UA 绑定）
	// 写入 dataDir 下的 cf_cookies.json，重启后仍生效。
	cfStore := av.NewCFStore("")
	if dir, derr := storageDir(); derr == nil {
		cfStore = av.NewCFStore(filepath.Join(dir, "cf_cookies.json"))
	} else {
		log.Printf("goserver: cf store fallback to memory: %v", derr)
	}
	avOpts.HTTP.CookieProvider = cfStore.Provider()
	avOpts.JavggBase = os.Getenv("JAVGG_BASE")
	avClient, err := av.NewClient(avOpts)
	if err != nil {
		return nil, err
	}

	// AACG 专栏客户端：镜像自动发现 + 解析，目标缓存见 aacg_handlers.go。
	// 落地镜像同样位于 Cloudflare 之后，且按 TLS 指纹放行：标准库/旧指纹会被
	// 直接重置连接（read: connection reset），浏览器指纹可正常通过，因此与 av
	// 客户端一致注入 tls-client（chrome_150）。重定向仍由 aacg 自身策略处理。
	// 构造失败非致命：仅该专栏返回 503，不影响其余功能。
	aacgEntry := cfg.AACGEntryURL
	if aacgEntry == "" {
		aacgEntry = os.Getenv("AACG_ENTRY_URL")
	}
	aacgOpts := aacg.Options{EntryURL: aacgEntry, Proxy: cfg.Proxy}
	if tr, err := browser.NewTransport(browser.Options{
		Profile: "chrome_150",
		Proxy:   cfg.Proxy,
		// 页面请求仍由 aacg 客户端自身的 20s 超时约束；这里同时承载
		// media 链路（无 http.Client 整体超时），tls-client 的超时若取
		// 25s 会把慢速链路上的长分片整段截断，故给足上限。
		Timeout: 10 * time.Minute,
	}); err == nil {
		aacgOpts.Proxy = ""
		aacgOpts.Transport = tr
	} else {
		log.Printf("goserver: aacg browser profile init failed (%v), falling back to std transport", err)
	}
	aacgClient, err := aacg.New(aacgOpts)
	if err != nil {
		log.Printf("goserver: aacg client init failed: %v", err)
	}

	// ASMR 专区客户端：WordPress REST + abyssplayer 解析。站点无浏览器指纹
	// 要求，标准 Transport 即可（媒体中继复用其无总超时的 client）。
	asmrClient, asmrErr := asmr.New(asmr.Options{Proxy: cfg.Proxy})
	if asmrErr != nil {
		log.Printf("goserver: asmr client init failed: %v", asmrErr)
	}

	// ASMR 第二数据源：asmrgay.com 是 OpenList 文件站，走其 JSON API；
	// 主站不可达时自动切换备用镜像（DefaultBaseURLs）。
	asmrGayClient, asmrGayErr := asmrgay.New(asmrgay.Options{Proxy: cfg.Proxy})
	if asmrGayErr != nil {
		log.Printf("goserver: asmrgay client init failed: %v", asmrGayErr)
	}

	// 图片代理客户端：与主链路一致地走配置的代理。图片有体积上限，保留
	// 整体超时；媒体转发必须另用无整体超时的 client（见 mediaClient）。
	imgTransport := newUpstreamTransport(cfg.Proxy)
	imgClient := &http.Client{Transport: imgTransport, Timeout: 30 * time.Second}
	mediaClient := &http.Client{Transport: newUpstreamTransport(cfg.Proxy)}

	srv := &Server{
		javdb:       javdbClient,
		av:          avClient,
		aacg:        aacgClient,
		aacgKnown:   loadAacgTargets(),
		asmr:        asmrClient,
		asmrGay:     asmrGayClient,
		cfStore:     cfStore,
		cfg:         cfg,
		imgClient:   imgClient,
		mediaClient: mediaClient,
		username:    savedUser,
		password:    savedPass,
	}
	srv.dl = newDownloadManager(srv)
	srv.prewarm = newPrewarmScheduler(srv)
	srv.syncToken = newInternalSyncToken()
	srv.tgJoin = newTelegramJoinGate()
	srv.ensureLocalToken()
	if dir, derr := storageDir(); derr == nil {
		base := filepath.Join(dir, "subsync")
		settingsPath := filepath.Join(base, "settings.json")
		settings := subsync.LoadSettings(settingsPath)
		cache, cerr := subsync.NewCache(filepath.Join(base, "cache"), int64(settings.CacheLimitMB)<<20)
		if cerr != nil {
			log.Printf("goserver: subtitle sync cache init failed: %v", cerr)
		} else {
			engine := subsync.NewCommandEngine(subsync.DiscoverTools(cfg.ToolsDir, subsync.ToolPaths{
				Alass:        cfg.AlassPath,
				FFmpeg:       cfg.FFmpegPath,
				FFprobe:      cfg.FFprobePath,
				Whisper:      cfg.WhisperPath,
				WhisperModel: cfg.WhisperModel,
			}))
			srv.sync = subsync.NewManager(engine, cache, filepath.Join(base, "tmp"), settings)
			srv.syncSettingsPath = settingsPath
		}
	} else {
		log.Printf("goserver: subtitle sync disabled, storage dir: %v", derr)
	}
	if dir, derr := storageDir(); derr == nil {
		if tgm, terr := telegram.New(dir); terr != nil {
			log.Printf("goserver: telegram init failed: %v", terr)
		} else {
			srv.tg = tgm
			tgm.AutoStart()
		}
	} else {
		log.Printf("goserver: telegram disabled, storage dir: %v", derr)
	}
	return srv, nil
}

// Start starts the HTTP server in a goroutine.
// It returns immediately. Use Stop() to shut down.
func (s *Server) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.running {
		return nil
	}

	// Setup routes using standard library ServeMux (Go 1.22+ pattern matching)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.handleHealth)
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/logout", s.handleLogout)
	// Native-only endpoints: loopback + X-VV-Local-Token, browser origins rejected.
	mux.HandleFunc("GET /api/auth/status", s.nativeToken(s.handleAuthStatus))
	mux.HandleFunc("GET /api/sync/status", s.nativeToken(s.handleSyncStatus))
	mux.HandleFunc("POST /api/sync/run", s.nativeToken(s.handleSyncRun))
	mux.HandleFunc("POST /api/sync/rebind", s.nativeToken(s.handleSyncRebind))
	// 用户态（标记/清单）——与 JavDB 登录账号双向同步
	mux.HandleFunc("GET /api/user/marks", s.handleUserMarksGet)
	mux.HandleFunc("POST /api/user/marks", s.handleUserMarkSet)
	mux.HandleFunc("DELETE /api/user/marks", s.handleUserMarkClear)
	mux.HandleFunc("GET /api/user/lists", s.handleUserListsGet)
	mux.HandleFunc("POST /api/user/lists", s.handleUserListCreate)
	mux.HandleFunc("DELETE /api/user/lists/{id}", s.handleUserListDelete)
	mux.HandleFunc("POST /api/user/lists/{id}/rename", s.handleUserListRename)
	mux.HandleFunc("POST /api/user/lists/{id}/remove-movie", s.handleUserListRemoveMovie)
	// JavDB endpoints - no auth required for browsing
	mux.HandleFunc("GET /api/search", s.handleSearch)
	mux.HandleFunc("GET /api/movie/", s.handleMovie)
	mux.HandleFunc("GET /api/similar/", s.handleSimilar)
	mux.HandleFunc("GET /api/reviews/", s.handleReviews)
	mux.HandleFunc("GET /api/ranking/", s.handleRanking)
	mux.HandleFunc("GET /api/magnets/", s.handleMagnets)
	mux.HandleFunc("GET /api/tags", s.handleTags)
	mux.HandleFunc("GET /api/tags/resolve", s.handleTagsResolve)
	mux.HandleFunc("GET /api/genre", s.handleGenre)
	mux.HandleFunc("POST /api/web-cookie", s.handleWebCookie)
	mux.HandleFunc("GET /api/actor/", s.handleActor)
	mux.HandleFunc("GET /api/actor-movies/", s.handleActorMovies)
	mux.HandleFunc("GET /api/series-movies/", s.handleSeriesMovies)
	mux.HandleFunc("GET /api/lists/search", s.handleListSearch)
	mux.HandleFunc("GET /api/lists/", s.handleListMovies)
	mux.HandleFunc("GET /api/subscriptions", s.handleSubscriptions)
	mux.HandleFunc("POST /api/subscriptions", s.handleSubscriptions)
	mux.HandleFunc("DELETE /api/subscriptions/", s.handleSubscriptionDelete)
	// AV endpoints (MissAV/Jable/HohoJ for playback and download)
	mux.HandleFunc("GET /api/av/sources", s.handleAVSources)
	mux.HandleFunc("GET /api/av/search", s.handleAVSearch)
	mux.HandleFunc("GET /api/av/ltx", s.handleAVLTX)
	mux.HandleFunc("GET /api/av/detail/", s.handleAVDetail)
	mux.HandleFunc("GET /api/av/probe/", s.handleAVProbe)
	mux.HandleFunc("GET /api/av/resolve/", s.handleAVResolve)
	mux.HandleFunc("GET /api/av/play/", s.handleAVPlay)
	mux.HandleFunc("POST /api/av/download/", s.handleAVDownload)
	mux.HandleFunc("POST /api/av/cf-cookie", s.handleAVCFCookie)
	// Download queue endpoints (async tasks with progress & scheduling)
	mux.HandleFunc("POST /api/downloads", s.handleDownloadCreate)
	mux.HandleFunc("GET /api/downloads", s.handleDownloadList)
	mux.HandleFunc("GET /api/downloads/{id}", s.handleDownloadGet)
	mux.HandleFunc("GET /api/downloads/{id}/file", s.handleDownloadFile)
	mux.HandleFunc("DELETE /api/downloads/{id}", s.handleDownloadDelete)
	mux.HandleFunc("POST /api/downloads/{id}/cancel", s.handleDownloadCancel)
	mux.HandleFunc("POST /api/downloads/{id}/pause", s.handleDownloadPause)
	mux.HandleFunc("POST /api/downloads/{id}/resume", s.handleDownloadResume)
	mux.HandleFunc("POST /api/downloads/{id}/retry", s.handleDownloadRetry)
	mux.HandleFunc("POST /api/downloads/config", s.handleDownloadConfig)
	// Subtitle endpoints (pkg/subs: subtitlecat / avsubtitles / scanlover)
	mux.HandleFunc("GET /api/subtitles/search", s.handleSubtitlesSearch)
	mux.HandleFunc("GET /api/subtitles/auto", s.handleSubtitlesAuto)
	mux.HandleFunc("GET /api/subtitles/download", s.handleSubtitlesDownload)
	// Automatic subtitle alignment (alass + ffmpeg) and TOP250 prewarm.
	mux.HandleFunc("GET /api/subtitles/sync/config", s.handleSyncConfigGet)
	mux.HandleFunc("POST /api/subtitles/sync/config", s.handleSyncConfigPost)
	mux.HandleFunc("POST /api/subtitles/sync", s.handleSyncSubmit)
	mux.HandleFunc("GET /api/subtitles/sync/jobs/{id}", s.handleSyncJob)
	mux.HandleFunc("POST /api/subtitles/prewarm/run", s.handlePrewarmRun)
	// Image proxy for Flutter Web (third-party CDNs send no CORS headers)
	mux.HandleFunc("GET /api/img", s.handleImage)
	// HLS relay: rewrite playlist & stream segments so browsers (no Referer control)
	// can play Referer-gated CDNs like surrit
	mux.HandleFunc("GET /api/hls/playlist", s.handleHlsPlaylist)
	// ExoPlayer(media3) 按 URL 末段后缀识别容器类型：须以 .m3u8 结尾才会走 HLS 解析，
	// 否则按渐进媒体解析 m3u8 文本必然 Source error（旧路径保留兼容 Web 端 hls.js）。
	mux.HandleFunc("GET /api/hls/playlist.m3u8", s.handleHlsPlaylist)
	mux.HandleFunc("GET /api/hls/segment", s.handleHlsSegment)
	// Suffix-preserving variant: ffmpeg decides how to probe a segment from its
	// extension, so the relay name is kept in the path.
	mux.HandleFunc("GET /api/hls/segment/{name}", s.handleHlsSegment)
	// AACG 专栏（镜像自动发现，30 分钟目标缓存）
	mux.HandleFunc("GET /api/aacg/home", s.handleAacgHome)
	mux.HandleFunc("GET /api/aacg/categories", s.handleAacgCategories)
	mux.HandleFunc("GET /api/aacg/feed", s.handleAacgFeed)
	mux.HandleFunc("GET /api/aacg/search", s.handleAacgSearch)
	mux.HandleFunc("GET /api/aacg/article", s.handleAacgArticle)
	mux.HandleFunc("GET /api/aacg/image", s.handleAacgImage)
	mux.HandleFunc("GET /api/aacg/probe", s.handleAacgProbe)
	// ASMR 专区（asmr1.cc WordPress 内容 + abyssplayer 直链播放）
	mux.HandleFunc("GET /api/asmr/home", s.handleAsmrHome)
	mux.HandleFunc("GET /api/asmr/tags", s.handleAsmrTags)
	mux.HandleFunc("GET /api/asmr/feed", s.handleAsmrFeed)
	mux.HandleFunc("GET /api/asmr/article", s.handleAsmrArticle)
	// 多源：asmr1.cc + asmrgay（OpenList 文件站），聚合搜索与目录浏览
	mux.HandleFunc("GET /api/asmr/sources", s.handleAsmrSources)
	mux.HandleFunc("GET /api/asmr/search", s.handleAsmrSearchAll)
	mux.HandleFunc("GET /api/asmr/gay/list", s.handleAsmrGayList)
	mux.HandleFunc("GET /api/asmr/gay/article", s.handleAsmrGayArticle)
	// Telegram 用户账号：状态/登录/频道/媒体/极搜 inline 搜索/流式播放。
	// 仅允许本机访问（会话与 api_hash 等同账号凭证）。
	mux.HandleFunc("GET /api/telegram/status", nativeOnly(s.handleTelegramStatus))
	mux.HandleFunc("POST /api/telegram/config", nativeOnly(s.handleTelegramConfig))
	mux.HandleFunc("POST /api/telegram/login/start", nativeOnly(s.handleTelegramLoginStart))
	mux.HandleFunc("POST /api/telegram/login/code", nativeOnly(s.handleTelegramLoginCode))
	mux.HandleFunc("POST /api/telegram/login/password", nativeOnly(s.handleTelegramLoginPassword))
	mux.HandleFunc("POST /api/telegram/session/import", nativeOnly(s.handleTelegramSessionImport))
	mux.HandleFunc("POST /api/telegram/logout", nativeOnly(s.handleTelegramLogout))
	mux.HandleFunc("GET /api/telegram/channels", nativeOnly(s.handleTelegramChannels))
	mux.HandleFunc("GET /api/telegram/channels/{id}/media", nativeOnly(s.handleTelegramMedia))
	mux.HandleFunc("POST /api/telegram/channels/{id}/join", nativeOnly(s.handleTelegramJoin))
	mux.HandleFunc("GET /api/telegram/search", nativeOnly(s.handleTelegramSearch))
	mux.HandleFunc("GET /api/telegram/link", nativeOnly(s.handleTelegramLink))
	mux.HandleFunc("GET /api/telegram/subscriptions", nativeOnly(s.handleTelegramSubscriptions))
	mux.HandleFunc("POST /api/telegram/subscriptions", nativeOnly(s.handleTelegramSubscribe))
	mux.HandleFunc("DELETE /api/telegram/subscriptions/{id}", nativeOnly(s.handleTelegramUnsubscribe))
	mux.HandleFunc("GET /api/telegram/join/quota", nativeOnly(s.handleTelegramJoinQuota))
	mux.HandleFunc("POST /api/telegram/join/config", nativeOnly(s.handleTelegramJoinConfig))
	mux.HandleFunc("GET /api/telegram/stream/{token}/{name}", loopbackOnly(s.handleTelegramStream))
	mux.HandleFunc("GET /api/telegram/thumb/{token}", loopbackOnly(s.handleTelegramThumb))

	// Apply CORS middleware
	handler := cors(mux)

	s.httpServer = &http.Server{
		Addr:         s.cfg.Addr,
		Handler:      handler,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 60 * time.Second, // 加长以适应 Probe 的随机延迟
		IdleTimeout:  60 * time.Second,
	}

	// Start server in goroutine
	go func() {
		log.Printf("JavDB HTTP server listening on %s", s.cfg.Addr)
		if err := s.httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("HTTP server error: %v", err)
		}
	}()

	s.running = true
	s.prewarm.Start()
	return nil
}

// Stop gracefully shuts down the HTTP server. It must not hold s.mu while
// stopping workers: prewarm jobs call subtitlesClient, which takes s.mu.
func (s *Server) Stop() error {
	s.mu.Lock()
	if !s.running || s.httpServer == nil {
		s.mu.Unlock()
		return nil
	}
	httpServer := s.httpServer
	s.running = false
	s.mu.Unlock()

	if s.prewarm != nil {
		s.prewarm.Stop()
	}
	// Cancel sync subprocesses before closing the listener: a running ffmpeg
	// reads the local relay and should not outlive the server.
	if s.sync != nil {
		s.sync.Close()
	}
	if s.tg != nil {
		s.tg.Close()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return httpServer.Shutdown(ctx)
}

// IsRunning returns whether the server is currently running.
func (s *Server) IsRunning() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// response helpers

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// CORS middleware for Flutter Web debugging.
func cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusOK)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// auth middleware checks for a valid Bearer token.
func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Skip auth for login endpoint
		if r.URL.Path == "/api/login" {
			next(w, r)
			return
		}
		// Check if client has token (simplified - in production, validate JWT)
		cookie, token := s.javdb.Session()
		if cookie == "" && token == "" {
			writeError(w, http.StatusUnauthorized, "login required")
			return
		}
		next(w, r)
	}
}
