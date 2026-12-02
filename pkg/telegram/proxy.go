package telegram

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gotd/td/telegram/dcs"
	"golang.org/x/net/proxy"
)

const proxyHandshakeTimeout = 15 * time.Second

// proxyDialFunc 根据代理地址创建 gotd 使用的 TCP 拨号函数。
// 支持 http（CONNECT 隧道）与 socks5/socks5h。
func proxyDialFunc(raw string) (dcs.DialFunc, error) {
	u, addr, err := parseProxyURL(raw)
	if err != nil || u == nil {
		return nil, err
	}
	switch strings.ToLower(u.Scheme) {
	case "http":
		d := &httpConnectDialer{addr: addr, auth: proxyAuthHeader(u)}
		return d.DialContext, nil
	case "socks5", "socks5h":
		var auth *proxy.Auth
		if u.User != nil {
			auth = &proxy.Auth{User: u.User.Username()}
			if p, ok := u.User.Password(); ok {
				auth.Password = p
			}
		}
		d, err := proxy.SOCKS5("tcp", addr, auth, proxy.Direct)
		if err != nil {
			return nil, fmt.Errorf("telegram: 代理初始化失败: %w", err)
		}
		if cd, ok := d.(proxy.ContextDialer); ok {
			return cd.DialContext, nil
		}
		return func(_ context.Context, network, target string) (net.Conn, error) {
			return d.Dial(network, target)
		}, nil
	default:
		return nil, fmt.Errorf("telegram: 不支持的代理协议 %q", u.Scheme)
	}
}

func parseProxyURL(raw string) (*url.URL, string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, "", fmt.Errorf("telegram: 代理地址无效")
	}
	scheme := strings.ToLower(u.Scheme)
	port := u.Port()
	switch scheme {
	case "http":
		if port == "" {
			port = "80"
		}
	case "socks5", "socks5h":
		if port == "" {
			port = "1080"
		}
	default:
		return nil, "", fmt.Errorf("telegram: 不支持的代理协议 %q", u.Scheme)
	}
	host := u.Hostname()
	if host == "" {
		return nil, "", fmt.Errorf("telegram: 代理地址无效")
	}
	return u, net.JoinHostPort(host, port), nil
}

func proxyAuthHeader(u *url.URL) string {
	if u.User == nil {
		return ""
	}
	user := u.User.Username()
	pass, _ := u.User.Password()
	token := base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
	return "Basic " + token
}

type httpConnectDialer struct {
	addr    string
	auth    string
	forward proxy.Dialer
}

func (d *httpConnectDialer) DialContext(ctx context.Context, network, target string) (net.Conn, error) {
	switch network {
	case "tcp", "tcp4", "tcp6":
	default:
		return nil, fmt.Errorf("telegram: 代理仅支持 TCP")
	}
	forward := d.forward
	if forward == nil {
		forward = proxy.Direct
	}
	conn, err := dialProxy(ctx, forward, d.addr)
	if err != nil {
		return nil, fmt.Errorf("telegram: 连接代理失败: %w", err)
	}
	deadline := time.Now().Add(proxyHandshakeTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	if err := conn.SetDeadline(deadline); err != nil {
		conn.Close()
		return nil, err
	}

	var req strings.Builder
	req.WriteString("CONNECT " + target + " HTTP/1.1\r\n")
	req.WriteString("Host: " + target + "\r\n")
	if d.auth != "" {
		req.WriteString("Proxy-Authorization: " + d.auth + "\r\n")
	}
	req.WriteString("\r\n")
	if _, err := io.WriteString(conn, req.String()); err != nil {
		conn.Close()
		return nil, fmt.Errorf("telegram: 代理握手失败: %w", err)
	}

	br := bufio.NewReader(conn)
	status, err := br.ReadString('\n')
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("telegram: 代理握手失败: %w", err)
	}
	fields := strings.Fields(strings.TrimSpace(status))
	if len(fields) < 2 || !strings.HasPrefix(fields[0], "HTTP/") {
		conn.Close()
		return nil, fmt.Errorf("telegram: 代理响应无效")
	}
	code, err := strconv.Atoi(fields[1])
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("telegram: 代理响应无效")
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			conn.Close()
			return nil, fmt.Errorf("telegram: 代理握手失败: %w", err)
		}
		if line == "\r\n" || line == "\n" {
			break
		}
	}
	if code != 200 {
		conn.Close()
		return nil, fmt.Errorf("telegram: 代理 CONNECT 失败: %s", strings.TrimSpace(status))
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		conn.Close()
		return nil, err
	}
	if br.Buffered() > 0 {
		return &bufferedConn{Conn: conn, r: br}, nil
	}
	return conn, nil
}

func dialProxy(ctx context.Context, d proxy.Dialer, addr string) (net.Conn, error) {
	if cd, ok := d.(proxy.ContextDialer); ok {
		return cd.DialContext(ctx, "tcp", addr)
	}
	type result struct {
		conn net.Conn
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		conn, err := d.Dial("tcp", addr)
		ch <- result{conn: conn, err: err}
	}()
	select {
	case <-ctx.Done():
		go func() {
			if r := <-ch; r.conn != nil {
				r.conn.Close()
			}
		}()
		return nil, ctx.Err()
	case r := <-ch:
		return r.conn, r.err
	}
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	return c.r.Read(p)
}
