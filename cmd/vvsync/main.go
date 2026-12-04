// Command vvsync serves the VideoViewer multi-device sync API. It must run
// behind the entry nginx gateway, which authenticates the portal user and
// injects X-Entry-* identity headers.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"videoviewer/pkg/synccrypto"
	"videoviewer/pkg/syncserver"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:19090", "listen address")
	dataDir := flag.String("data", "/var/lib/vvsync", "user data directory")
	keysDir := flag.String("keys", "/etc/vvsync/keys", "private key directory")
	proxyKeyFile := flag.String("proxy-key-file", "/etc/vvsync/proxy.key", "expected X-Entry-Proxy-Key file")
	flag.Parse()

	keys, err := synccrypto.LoadPrivateKeys(*keysDir)
	if err != nil {
		log.Fatalf("vvsync: load private keys: %v", err)
	}
	_, embeddedKID, err := synccrypto.EmbeddedPublic()
	if err != nil {
		log.Fatalf("vvsync: read embedded public key: %v", err)
	}
	if _, ok := keys[embeddedKID]; !ok {
		log.Fatalf("vvsync: no private key for embedded kid %s in %s", embeddedKID, *keysDir)
	}

	proxyRaw, err := os.ReadFile(*proxyKeyFile)
	if err != nil {
		log.Fatalf("vvsync: read proxy key: %v", err)
	}
	proxyKey := syncserver.TrimProxyKey(proxyRaw)
	if len(proxyKey) == 0 {
		log.Fatal("vvsync: proxy key file is empty")
	}

	store, err := syncserver.NewStore(*dataDir)
	if err != nil {
		log.Fatalf("vvsync: open store: %v", err)
	}
	handler, err := syncserver.New(store, keys, proxyKey)
	if err != nil {
		log.Fatalf("vvsync: %v", err)
	}

	srv := &http.Server{
		Addr:              *addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		log.Printf("vvsync listening on %s (data=%s, keys=%d)", *addr, *dataDir, len(keys))
		errCh <- srv.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		log.Print("vvsync shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Printf("vvsync: shutdown: %v", err)
		}
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("vvsync: serve: %v", err)
		}
	}
}
