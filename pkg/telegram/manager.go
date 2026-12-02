package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gotd/contrib/middleware/floodwait"
	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/dcs"
	"github.com/gotd/td/tg"
	"golang.org/x/sync/singleflight"
)

const (
	defaultChunkCache = 64 << 20
	loginTTL          = 10 * time.Minute
)

// Config 是落盘的 Telegram 登录配置；api_hash 等同于账号凭证，文件权限 0600。
type Config struct {
	APIID       int    `json:"api_id"`
	APIHash     string `json:"api_hash"`
	Phone       string `json:"phone,omitempty"`
	BotUsername string `json:"bot_username,omitempty"`
	// Proxy 是连接 Telegram DC 的 HTTP/SOCKS5 代理；仅保存在 0600 配置文件中。
	Proxy string `json:"proxy,omitempty"`
}

// UserInfo 是账号摘要，不包含手机号与 api_hash。
type UserInfo struct {
	ID        int64  `json:"id"`
	FirstName string `json:"first_name,omitempty"`
	LastName  string `json:"last_name,omitempty"`
	Username  string `json:"username,omitempty"`
}

// Status 返回给前端的状态。
type Status struct {
	Configured      bool      `json:"configured"`
	LoggedIn        bool      `json:"logged_in"`
	Running         bool      `json:"running"`
	Stage           string    `json:"stage,omitempty"`
	User            *UserInfo `json:"user,omitempty"`
	BotUsername     string    `json:"bot_username,omitempty"`
	ProxyConfigured bool      `json:"proxy_configured,omitempty"`
	Error           string    `json:"error,omitempty"`
}

// Channel 是已加入频道/超级群组的摘要。
type Channel struct {
	ID       int64  `json:"id"`
	Title    string `json:"title"`
	Username string `json:"username,omitempty"`
	Kind     string `json:"kind,omitempty"`
}

// Media 是频道消息里的一条可播放媒体。
type Media struct {
	MessageID int    `json:"message_id"`
	Kind      string `json:"kind"`
	Title     string `json:"title,omitempty"`
	FileName  string `json:"file_name,omitempty"`
	MimeType  string `json:"mime_type,omitempty"`
	Size      int64  `json:"size,omitempty"`
	Duration  int    `json:"duration,omitempty"`
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
	Date      int    `json:"date,omitempty"`
	Caption   string `json:"caption,omitempty"`
	StreamURL string `json:"stream_url,omitempty"`
	ThumbURL  string `json:"thumb_url,omitempty"`
}

// SearchResult 是极搜 inline 结果的应用内形态。
type SearchResult struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	URL         string `json:"url,omitempty"`
	FileName    string `json:"file_name,omitempty"`
	MimeType    string `json:"mime_type,omitempty"`
	Size        int64  `json:"size,omitempty"`
	Duration    int    `json:"duration,omitempty"`
	StreamURL   string `json:"stream_url,omitempty"`
	ThumbURL    string `json:"thumb_url,omitempty"`
}

type Manager struct {
	baseDir string

	loginMu sync.Mutex // 串行化登录/登出/client 生命周期
	mu      sync.Mutex // 保护下面的状态
	cfg     Config
	client  *telegram.Client
	cancel  context.CancelFunc
	done    chan struct{}
	running bool
	login   bool // 已连接、正在等待验证码/2FA
	auth    bool // 已完成登录
	self    *UserInfo
	stage   string
	phone   string
	hash    string
	loginAt time.Time
	runErr  error

	channels     map[int64]*tg.Channel
	channelOrder []int64
	channelsAt   time.Time

	mediaMu    sync.Mutex
	mediaPages map[mediaPageKey]mediaPageEntry

	tokens *tokenStore
	chunks *chunkCache
	sf     singleflight.Group

	inlineMu sync.Mutex
	inline   map[string]inlineEntry
	bot      *tg.User
	botAt    time.Time

	peerMu sync.Mutex
	peers  map[string]peerEntry
}

// New 创建管理器；配置损坏时不阻塞启动，仅记录日志。
func New(baseDir string) (*Manager, error) {
	if strings.TrimSpace(baseDir) == "" {
		return nil, fmt.Errorf("telegram: data dir required")
	}
	m := &Manager{
		baseDir:    baseDir,
		tokens:     newTokenStore(),
		chunks:     newChunkCache(defaultChunkCache),
		inline:     make(map[string]inlineEntry),
		peers:      make(map[string]peerEntry),
		mediaPages: make(map[mediaPageKey]mediaPageEntry),
	}
	cfg, err := loadConfig(m.configPath())
	if err != nil {
		log.Printf("telegram: load config: %v", err)
	}
	m.cfg = cfg
	return m, nil
}

func (m *Manager) dir() string        { return filepath.Join(m.baseDir, "telegram") }
func (m *Manager) configPath() string { return filepath.Join(m.dir(), "config.json") }
func (m *Manager) sessionPath() string {
	return filepath.Join(m.dir(), "session.json")
}

func loadConfig(path string) (Config, error) {
	var cfg Config
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, err
	}
	if err := json.Unmarshal(b, &cfg); err != nil {
		return Config{}, err
	}
	cfg.BotUsername = normalizeBot(cfg.BotUsername)
	return cfg, nil
}

func (m *Manager) persistConfig() error {
	m.mu.Lock()
	cfg := m.cfg
	m.mu.Unlock()
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(m.configPath(), b, 0o600)
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(perm); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// AutoStart 在服务启动时尝试恢复已有会话；失败只记录错误，不影响其他功能。
func (m *Manager) AutoStart() {
	m.mu.Lock()
	cfg := m.cfg
	m.mu.Unlock()
	if cfg.APIID <= 0 || cfg.APIHash == "" {
		return
	}
	if _, err := os.Stat(m.sessionPath()); err != nil {
		return
	}
	go func() {
		if !m.loginMu.TryLock() {
			return
		}
		defer m.loginMu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		if err := m.startClient(ctx, cfg); err != nil {
			m.setRunErr(err)
			log.Printf("telegram: resume session: %v", err)
			return
		}
		c := m.clientSnapshot()
		if c == nil {
			return
		}
		st, err := c.Auth().Status(ctx)
		if err != nil {
			m.setRunErr(friendlyError(err))
			return
		}
		if st.Authorized {
			m.setAuthorized(st.User)
			_ = os.Chmod(m.sessionPath(), 0o600)
		}
	}()
}

func (m *Manager) startClient(ctx context.Context, cfg Config) error {
	if cfg.APIID <= 0 || cfg.APIHash == "" {
		return ErrNotConfigured
	}
	m.stopClient()
	if err := os.MkdirAll(m.dir(), 0o700); err != nil {
		return err
	}
	waiter := floodwait.NewSimpleWaiter().WithMaxRetries(1).WithMaxWait(20 * time.Second)
	opts := telegram.Options{
		SessionStorage: &session.FileStorage{Path: m.sessionPath()},
		NoUpdates:      true,
		Middlewares:    []telegram.Middleware{waiter},
	}
	if strings.TrimSpace(cfg.Proxy) != "" {
		dial, err := proxyDialFunc(cfg.Proxy)
		if err != nil {
			return err
		}
		opts.Resolver = dcs.Plain(dcs.PlainOptions{Dial: dial})
	}
	c := telegram.NewClient(cfg.APIID, cfg.APIHash, opts)
	runCtx, cancel := context.WithCancel(context.Background())
	ready := make(chan struct{})
	done := make(chan struct{})

	m.mu.Lock()
	m.client = c
	m.cancel = cancel
	m.done = done
	m.login = true
	m.running = true
	m.runErr = nil
	m.mu.Unlock()

	go func() {
		err := c.Run(runCtx, func(cctx context.Context) error {
			close(ready)
			<-cctx.Done()
			return nil
		})
		close(done)
		m.mu.Lock()
		m.running = false
		m.login = false
		if m.client == c {
			m.client = nil
			m.cancel = nil
		}
		if err != nil && !errors.Is(err, context.Canceled) {
			m.runErr = err
		}
		m.mu.Unlock()
	}()

	select {
	case <-ready:
		return nil
	case <-done:
		if err := m.lastRunErr(); err != nil {
			return err
		}
		return fmt.Errorf("telegram: 连接失败")
	case <-ctx.Done():
		cancel()
		return ctx.Err()
	}
}

// stopClient 停止底层连接；调用方需持有 loginMu。
func (m *Manager) stopClient() {
	m.mu.Lock()
	cancel := m.cancel
	done := m.done
	m.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	if done != nil {
		select {
		case <-done:
		case <-time.After(6 * time.Second):
			log.Printf("telegram: client shutdown timed out")
		}
	}
	m.mu.Lock()
	m.cancel = nil
	m.done = nil
	m.client = nil
	m.running = false
	m.login = false
	m.mu.Unlock()
}

// Close 由 HTTP 服务停止时调用。
func (m *Manager) Close() {
	if m.loginMu.TryLock() {
		m.stopClient()
		m.loginMu.Unlock()
	}
}

func (m *Manager) clientSnapshot() *telegram.Client {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.client
}

func (m *Manager) apiClient() (*tg.Client, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.client == nil || !m.auth {
		return nil, ErrNotLoggedIn
	}
	return m.client.API(), nil
}

func (m *Manager) lastRunErr() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.runErr
}

func (m *Manager) setRunErr(err error) {
	if err == nil {
		return
	}
	msg := err.Error()
	if len(msg) > 240 {
		msg = msg[:240]
	}
	m.mu.Lock()
	m.runErr = errors.New(msg)
	m.mu.Unlock()
}

func (m *Manager) setAuthorized(u *tg.User) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.auth = true
	m.stage = ""
	m.hash = ""
	m.runErr = nil
	if u != nil {
		info := userInfoFromTG(u)
		m.self = &info
	}
}

func (m *Manager) isAuthorized() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.auth
}

// Status 返回当前登录状态；不泄露 api_hash。
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := Status{
		Configured:      m.cfg.APIID > 0 && m.cfg.APIHash != "",
		LoggedIn:        m.auth,
		Running:         m.running,
		Stage:           m.stage,
		BotUsername:     m.cfg.BotUsername,
		ProxyConfigured: strings.TrimSpace(m.cfg.Proxy) != "",
	}
	if m.self != nil {
		u := *m.self
		st.User = &u
	}
	if !m.auth && m.runErr != nil {
		st.Error = m.runErr.Error()
	}
	return st
}

// SetBotUsername 保存极搜机器人用户名（不需要重启客户端）。
func (m *Manager) SetBotUsername(name string) error {
	name = normalizeBot(name)
	m.mu.Lock()
	m.cfg.BotUsername = name
	m.mu.Unlock()
	if err := m.persistConfig(); err != nil {
		return err
	}
	m.inlineMu.Lock()
	m.bot = nil
	m.botAt = time.Time{}
	m.inline = make(map[string]inlineEntry)
	m.inlineMu.Unlock()
	return nil
}

// SetProxy 保存 Telegram 连接代理；空字符串表示直连。修改在下次建立连接时生效。
func (m *Manager) SetProxy(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw != "" {
		if _, err := proxyDialFunc(raw); err != nil {
			return err
		}
	}
	m.mu.Lock()
	m.cfg.Proxy = raw
	m.mu.Unlock()
	return m.persistConfig()
}

// Configure 更新 api_id/api_hash（登录前填写）；空值表示保持不变。
func (m *Manager) Configure(apiID int, apiHash string) error {
	apiHash = strings.TrimSpace(apiHash)
	if apiID < 0 {
		return fmt.Errorf("telegram: api_id 无效")
	}
	m.mu.Lock()
	if apiID > 0 {
		m.cfg.APIID = apiID
	}
	if apiHash != "" {
		m.cfg.APIHash = apiHash
	}
	m.mu.Unlock()
	return m.persistConfig()
}

func normalizeBot(name string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(name), "@"))
}

func userInfoFromTG(u *tg.User) UserInfo {
	info := UserInfo{
		ID:        u.ID,
		FirstName: u.FirstName,
		LastName:  u.LastName,
	}
	if name, ok := u.GetUsername(); ok {
		info.Username = name
	}
	return info
}

func (m *Manager) finishLogin(ctx context.Context, c *telegram.Client) {
	self, err := c.Self(ctx)
	if err != nil {
		if st, serr := c.Auth().Status(ctx); serr == nil && st.Authorized {
			m.setAuthorized(st.User)
		} else {
			m.setRunErr(friendlyError(err))
		}
	} else {
		m.setAuthorized(self)
	}
	_ = os.Chmod(m.sessionPath(), 0o600)
	m.mu.Lock()
	m.loginAt = time.Time{}
	m.mu.Unlock()
}

// LoginStart 发送验证码。成功后 stage=code_sent；若账号已登录则直接完成。
func (m *Manager) LoginStart(ctx context.Context, apiID int, apiHash, phone string) error {
	apiHash = strings.TrimSpace(apiHash)
	phone = strings.TrimSpace(phone)
	if apiID <= 0 || apiHash == "" {
		return ErrNotConfigured
	}
	if phone == "" {
		return fmt.Errorf("telegram: 手机号不能为空")
	}
	m.loginMu.Lock()
	defer m.loginMu.Unlock()

	m.mu.Lock()
	if m.auth {
		m.mu.Unlock()
		return fmt.Errorf("telegram: 已登录，请先退出")
	}
	if m.stage != "" && time.Since(m.loginAt) < 90*time.Second {
		m.mu.Unlock()
		return ErrLoginBusy
	}
	prev := m.cfg
	m.mu.Unlock()

	// 同一凭证且本地已有会话时优先恢复，避免重复 SendCode 触发风控。
	resume := prev.APIID == apiID && prev.APIHash == apiHash
	if resume {
		if _, err := os.Stat(m.sessionPath()); err != nil {
			resume = false
		}
	}

	m.stopClient()

	cfg := Config{APIID: apiID, APIHash: apiHash, Phone: phone, Proxy: prev.Proxy}
	m.mu.Lock()
	cfg.BotUsername = m.cfg.BotUsername
	m.cfg = cfg
	m.stage = ""
	m.phone = ""
	m.hash = ""
	m.loginAt = time.Time{}
	m.auth = false
	m.self = nil
	m.runErr = nil
	m.mu.Unlock()
	if err := m.persistConfig(); err != nil {
		return err
	}
	if err := m.startClient(ctx, cfg); err != nil {
		return err
	}
	c := m.clientSnapshot()
	if c == nil {
		return fmt.Errorf("telegram: 客户端未启动")
	}
	if resume {
		if st, serr := c.Auth().Status(ctx); serr == nil && st.Authorized {
			m.finishLogin(ctx, c)
			return nil
		}
	}
	sent, err := c.Auth().SendCode(ctx, phone, auth.SendCodeOptions{})
	if err != nil {
		m.stopClient()
		return friendlyError(err)
	}
	hash := ""
	switch v := sent.(type) {
	case *tg.AuthSentCode:
		hash = v.PhoneCodeHash
	}
	if hash == "" {
		if st, serr := c.Auth().Status(ctx); serr == nil && st.Authorized {
			m.finishLogin(ctx, c)
			return nil
		}
		m.stopClient()
		return fmt.Errorf("telegram: 未获取到验证码会话")
	}
	m.mu.Lock()
	m.phone = phone
	m.hash = hash
	m.stage = "code_sent"
	m.loginAt = time.Now()
	m.mu.Unlock()
	return nil
}

// LoginCode 提交验证码；需要 2FA 时 stage=password_needed。
func (m *Manager) LoginCode(ctx context.Context, code string) error {
	code = strings.TrimSpace(code)
	if code == "" {
		return fmt.Errorf("telegram: 验证码不能为空")
	}
	m.loginMu.Lock()
	defer m.loginMu.Unlock()

	m.mu.Lock()
	stage, phone, hash := m.stage, m.phone, m.hash
	m.mu.Unlock()
	if stage != "code_sent" {
		return ErrLoginStage
	}
	if time.Since(m.loginAt) > loginTTL {
		m.mu.Lock()
		m.stage = ""
		m.mu.Unlock()
		return ErrLoginStage
	}
	c := m.clientSnapshot()
	if c == nil {
		return fmt.Errorf("telegram: 连接已断开，请重新开始登录")
	}
	if _, err := c.Auth().SignIn(ctx, phone, code, hash); err != nil {
		if errors.Is(err, auth.ErrPasswordAuthNeeded) {
			m.mu.Lock()
			m.stage = "password_needed"
			m.mu.Unlock()
			return nil
		}
		return friendlyError(err)
	}
	m.finishLogin(ctx, c)
	return nil
}

// LoginPassword 提交两步验证密码。
func (m *Manager) LoginPassword(ctx context.Context, password string) error {
	m.loginMu.Lock()
	defer m.loginMu.Unlock()

	m.mu.Lock()
	stage := m.stage
	m.mu.Unlock()
	if stage != "password_needed" {
		return ErrLoginStage
	}
	c := m.clientSnapshot()
	if c == nil {
		return fmt.Errorf("telegram: 连接已断开，请重新开始登录")
	}
	if _, err := c.Auth().Password(ctx, password); err != nil {
		return friendlyError(err)
	}
	m.finishLogin(ctx, c)
	return nil
}

const maxImportSessionBytes = 256 << 10

// ImportSession 用外部导出的 session 文件替换本地会话（例如从桌面导入到安卓）。
// 导入前备份旧会话；验证失败时回滚并尽量恢复原会话。
func (m *Manager) ImportSession(ctx context.Context, apiID int, apiHash, phone, botUsername string, sessionData []byte) (Status, error) {
	apiHash = strings.TrimSpace(apiHash)
	if apiID <= 0 || apiHash == "" {
		return Status{}, ErrNotConfigured
	}
	if len(sessionData) == 0 {
		return Status{}, fmt.Errorf("telegram: 会话文件为空")
	}
	if len(sessionData) > maxImportSessionBytes {
		return Status{}, fmt.Errorf("telegram: 会话文件过大")
	}
	m.loginMu.Lock()
	defer m.loginMu.Unlock()

	m.mu.Lock()
	prevCfg := m.cfg
	m.mu.Unlock()
	oldSession, oldErr := os.ReadFile(m.sessionPath())
	hadSession := oldErr == nil

	m.stopClient()

	cfg := Config{
		APIID:       apiID,
		APIHash:     apiHash,
		Phone:       strings.TrimSpace(phone),
		BotUsername: normalizeBot(botUsername),
		Proxy:       prevCfg.Proxy,
	}
	if cfg.Phone == "" {
		cfg.Phone = prevCfg.Phone
	}
	if cfg.BotUsername == "" {
		cfg.BotUsername = prevCfg.BotUsername
	}

	m.mu.Lock()
	m.cfg = cfg
	m.auth = false
	m.self = nil
	m.stage = ""
	m.phone = ""
	m.hash = ""
	m.loginAt = time.Time{}
	m.runErr = nil
	m.mu.Unlock()

	if err := writeFileAtomic(m.sessionPath(), sessionData, 0o600); err != nil {
		m.restoreImportedSession(prevCfg, oldSession, hadSession)
		return Status{}, err
	}
	if err := m.persistConfig(); err != nil {
		m.restoreImportedSession(prevCfg, oldSession, hadSession)
		return Status{}, err
	}

	fail := func(cause error) (Status, error) {
		m.stopClient()
		m.restoreImportedSession(prevCfg, oldSession, hadSession)
		if cause == nil {
			cause = errors.New("会话未授权")
		}
		return Status{}, fmt.Errorf("telegram: 导入失败（会话无效或 api_id/api_hash 不匹配）: %w", cause)
	}

	if err := m.startClient(ctx, cfg); err != nil {
		return fail(err)
	}
	c := m.clientSnapshot()
	if c == nil {
		return fail(errors.New("客户端未启动"))
	}
	st, err := c.Auth().Status(ctx)
	if err != nil || !st.Authorized {
		return fail(err)
	}
	m.setAuthorized(st.User)
	m.clearCaches()
	return m.Status(), nil
}

// restoreImportedSession 回滚失败的导入：恢复旧会话与配置，并尝试重新连上原会话。
func (m *Manager) restoreImportedSession(prev Config, oldSession []byte, hadSession bool) {
	if hadSession {
		_ = writeFileAtomic(m.sessionPath(), oldSession, 0o600)
	} else {
		_ = os.Remove(m.sessionPath())
	}
	m.mu.Lock()
	m.cfg = prev
	m.auth = false
	m.self = nil
	m.stage = ""
	m.phone = ""
	m.hash = ""
	m.loginAt = time.Time{}
	m.runErr = nil
	m.mu.Unlock()
	_ = m.persistConfig()
	m.clearCaches()
	if !hadSession || prev.APIID <= 0 || prev.APIHash == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	if err := m.startClient(ctx, prev); err != nil {
		return
	}
	if c := m.clientSnapshot(); c != nil {
		if st, err := c.Auth().Status(ctx); err == nil && st.Authorized {
			m.setAuthorized(st.User)
		}
	}
}

func (m *Manager) clearCaches() {
	m.tokens.clear()
	m.chunks.clear()
	m.mu.Lock()
	m.channels = nil
	m.channelOrder = nil
	m.channelsAt = time.Time{}
	m.mu.Unlock()
	m.inlineMu.Lock()
	m.bot = nil
	m.botAt = time.Time{}
	m.inline = make(map[string]inlineEntry)
	m.inlineMu.Unlock()
	m.mediaMu.Lock()
	m.mediaPages = make(map[mediaPageKey]mediaPageEntry)
	m.mediaMu.Unlock()
	m.clearPeers()
}

// Logout 注销服务端会话并清理本地会话文件。
func (m *Manager) Logout(ctx context.Context) error {
	m.loginMu.Lock()
	defer m.loginMu.Unlock()

	c := m.clientSnapshot()
	var logoutErr error
	if c != nil && m.isAuthorized() {
		lctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		if _, err := c.API().AuthLogOut(lctx); err != nil {
			logoutErr = err
		}
		cancel()
	}
	m.stopClient()
	if err := os.Remove(m.sessionPath()); err != nil && !os.IsNotExist(err) {
		log.Printf("telegram: remove session: %v", err)
	}
	m.mu.Lock()
	m.auth = false
	m.self = nil
	m.stage = ""
	m.phone = ""
	m.hash = ""
	m.loginAt = time.Time{}
	m.runErr = nil
	m.channels = nil
	m.channelOrder = nil
	m.channelsAt = time.Time{}
	m.mu.Unlock()
	m.tokens.clear()
	m.chunks.clear()
	m.inlineMu.Lock()
	m.bot = nil
	m.botAt = time.Time{}
	m.inline = make(map[string]inlineEntry)
	m.inlineMu.Unlock()
	m.mediaMu.Lock()
	m.mediaPages = make(map[mediaPageKey]mediaPageEntry)
	m.mediaMu.Unlock()
	m.clearPeers()
	if logoutErr != nil {
		return friendlyError(logoutErr)
	}
	return nil
}
