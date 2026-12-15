// Package main implements a local HTTP server that exposes the javdb pkg
// capabilities as a REST API for Flutter frontend consumption.
package main

import (
	"flag"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"videoviewer/pkg/goserver"
)

func main() {
	addr := flag.String("addr", ":18888", "HTTP listen address")
	apiBase := flag.String("api-base", goserver.DefaultConfig().APIBase, "JavDB API base URL")
	token := flag.String("token", os.Getenv("JAVDB_TOKEN"), "App JWT token (or set JAVDB_TOKEN)")
	cookie := flag.String("cookie", os.Getenv("JAVDB_COOKIE"), "Web session cookie (or set JAVDB_COOKIE)")
	dlDir := flag.String("dl-dir", os.Getenv("JAVDB_DL_DIR"), "Download directory (or set JAVDB_DL_DIR)")
	proxy := flag.String("proxy", os.Getenv("HTTP_PROXY"), "HTTP/SOCKS5 proxy URL (e.g., http://127.0.0.1:7890 or socks5://127.0.0.1:7891)")
	aacgEntryDefault := os.Getenv("AACG_ENTRY_URL")
	if aacgEntryDefault == "" {
		aacgEntryDefault = goserver.DefaultConfig().AACGEntryURL
	}
	aacgEntry := flag.String("aacg-entry", aacgEntryDefault, "AACG entry URL (or set AACG_ENTRY_URL)")
	parent := flag.Uint64("parent", 0, "Parent process PID; exit when it dies (Windows launcher sets this)")
	toolsDir := flag.String("tools-dir", os.Getenv("VIDEOVIEWER_TOOLS_DIR"), "Directory with alass/ffmpeg/ffprobe (default: executable directory; its tools/ subdirectory is also searched)")
	alassPath := flag.String("alass", os.Getenv("ALASS_BIN"), "Path to alass executable (default: beside server or PATH)")
	ffmpegPath := flag.String("ffmpeg", os.Getenv("FFMPEG_BIN"), "Path to ffmpeg executable")
	ffprobePath := flag.String("ffprobe", os.Getenv("FFPROBE_BIN"), "Path to ffprobe executable")
	whisperPath := flag.String("whisper", os.Getenv("WHISPER_BIN"), "Path to whisper.cpp executable (optional)")
	whisperModel := flag.String("whisper-model", os.Getenv("WHISPER_MODEL"), "Path to whisper.cpp model (optional)")
	flag.Parse()

	if *toolsDir == "" {
		if exe, err := os.Executable(); err == nil {
			*toolsDir = filepath.Dir(exe)
		}
	}

	// 父进程看门狗：桌面端主应用退出后同步退出，避免 server 残留。
	watchParent(*parent)

	cfg := goserver.Config{
		Addr:         *addr,
		APIBase:      *apiBase,
		Token:        *token,
		Cookie:       *cookie,
		DownloadDir:  *dlDir,
		Proxy:        *proxy,
		AACGEntryURL: *aacgEntry,
		ToolsDir:     *toolsDir,
		AlassPath:    *alassPath,
		FFmpegPath:   *ffmpegPath,
		FFprobePath:  *ffprobePath,
		WhisperPath:  *whisperPath,
		WhisperModel: *whisperModel,
	}

	srv, err := goserver.New(cfg)
	if err != nil {
		log.Fatalf("create server: %v", err)
	}

	// Graceful shutdown on SIGINT/SIGTERM
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	if err := srv.Start(); err != nil {
		log.Fatalf("start server: %v", err)
	}

	log.Printf("API base: %s", *apiBase)
	if *token != "" {
		log.Printf("App token: configured")
	}
	if *proxy != "" {
		log.Printf("Proxy: %s", *proxy)
	}

	// Wait for shutdown signal
	<-sigCh
	log.Println("shutting down...")

	if err := srv.Stop(); err != nil {
		log.Printf("shutdown error: %v", err)
	}
	log.Println("server stopped")
}
