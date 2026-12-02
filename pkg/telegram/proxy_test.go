package telegram

import (
	"bufio"
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestProxyDialFuncValidation(t *testing.T) {
	if dial, err := proxyDialFunc("  "); err != nil || dial != nil {
		t.Fatalf("empty proxy = %v, %v; want nil, nil", dial, err)
	}
	for _, raw := range []string{"ftp://127.0.0.1:21", "127.0.0.1:1080", "http://", "https://127.0.0.1:443"} {
		if _, err := proxyDialFunc(raw); err == nil {
			t.Fatalf("proxyDialFunc(%q) unexpectedly succeeded", raw)
		}
	}
	for _, raw := range []string{"http://127.0.0.1", "socks5://127.0.0.1", "socks5h://127.0.0.1:1080"} {
		if dial, err := proxyDialFunc(raw); err != nil || dial == nil {
			t.Fatalf("proxyDialFunc(%q) = %v, %v", raw, dial, err)
		}
	}
}

func TestParseProxyURLDefaultPorts(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		addr string
	}{{"http://proxy.local", "proxy.local:80"}, {"socks5://proxy.local", "proxy.local:1080"}} {
		_, addr, err := parseProxyURL(tc.raw)
		if err != nil || addr != tc.addr {
			t.Fatalf("parseProxyURL(%q) = %q, %v; want %q", tc.raw, addr, err, tc.addr)
		}
	}
}

func TestHTTPConnectDialer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	requests := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		br := bufio.NewReader(conn)
		line, _ := br.ReadString('\n')
		var headers strings.Builder
		for {
			h, err := br.ReadString('\n')
			if err != nil {
				return
			}
			headers.WriteString(h)
			if h == "\r\n" {
				break
			}
		}
		requests <- line + headers.String()
		_, _ = io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n")
		_, _ = io.Copy(conn, br)
	}()

	dial, err := proxyDialFunc("http://user:pass@" + ln.Addr().String())
	if err != nil {
		t.Fatalf("proxyDialFunc: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := dial(ctx, "tcp", "149.154.167.51:443")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	payload := []byte("ping")
	if _, err := conn.Write(payload); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(conn, got); err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != string(payload) {
		t.Fatalf("echo = %q", got)
	}

	select {
	case req := <-requests:
		if !strings.HasPrefix(req, "CONNECT 149.154.167.51:443 HTTP/1.1\r\n") {
			t.Fatalf("request line = %q", req)
		}
		if !strings.Contains(req, "Proxy-Authorization: Basic dXNlcjpwYXNz\r\n") {
			t.Fatalf("missing auth header: %q", req)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("proxy did not receive request")
	}
}

func TestHTTPConnectDialerRejection(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		br := bufio.NewReader(conn)
		for {
			line, err := br.ReadString('\n')
			if err != nil || line == "\r\n" {
				break
			}
		}
		_, _ = io.WriteString(conn, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n")
	}()

	dial, err := proxyDialFunc("http://" + ln.Addr().String())
	if err != nil {
		t.Fatalf("proxyDialFunc: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := dial(ctx, "tcp", "example.com:443")
	if err == nil {
		conn.Close()
		t.Fatal("dial unexpectedly succeeded")
	}
	if !strings.Contains(err.Error(), "403") {
		t.Fatalf("error = %v", err)
	}
}
