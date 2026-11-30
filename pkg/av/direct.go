package av

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// downloadDirect 把 MP4 直链流式写入 dst：先写 {dst}.part，完成后原子重命名。
// 已有 .part 时用 Range 续传；上游不支持 Range（返回整文件）则从零重写。
// 返回字节数与上游 Content-Type（供调用方识别「其实是 m3u8」的情况）。
func downloadDirect(ctx context.Context, hc *HTTPClient, stream Stream, dst string, opt DownloadOptions) (int64, string, error) {
	opt = opt.withDefaults()
	if dir := filepath.Dir(dst); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return 0, "", err
		}
	}
	partPath := dst + partSuffix

	var offset int64
	if fi, err := os.Stat(partPath); err == nil {
		offset = fi.Size()
	} else if !os.IsNotExist(err) {
		return 0, "", err
	}

	rangeHdr := ""
	if offset > 0 {
		rangeHdr = fmt.Sprintf("bytes=%d-", offset)
	}
	resp, err := hc.OpenStream(ctx, stream.URL, stream.Referer, rangeHdr)
	if err != nil {
		var he *HTTPError
		if offset > 0 && errors.As(err, &he) && he.Status == http.StatusRequestedRangeNotSatisfiable {
			// 断点已到文件尾：直接落成正式文件。
			if rerr := os.Rename(partPath, dst); rerr != nil {
				return 0, "", rerr
			}
			return offset, "", nil
		}
		return 0, "", fmt.Errorf("download direct: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		return 0, "", fmt.Errorf("download direct: unexpected status %d", resp.StatusCode)
	}
	// 请求了 Range 但上游回了整个文件：重头写，避免拼接出损坏文件。
	if offset > 0 && resp.StatusCode != http.StatusPartialContent {
		offset = 0
	}

	flags := os.O_CREATE | os.O_WRONLY
	if offset > 0 {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(partPath, flags, 0o644)
	if err != nil {
		return 0, "", err
	}
	closeWith := func() { _ = f.Sync(); _ = f.Close() }

	total := int64(-1)
	if resp.ContentLength >= 0 {
		total = offset + resp.ContentLength
	}
	done := offset
	lastPct := -1
	report := func() {
		if opt.Progress == nil || total <= 0 {
			return
		}
		pct := int(done * 100 / total)
		if pct == lastPct {
			return
		}
		lastPct = pct
		opt.Progress(pct, 100)
	}
	report()

	limiter := newRateLimiter(opt.SpeedLimitBytesPerSec)
	buf := make([]byte, 256*1024)
	for {
		if cerr := ctx.Err(); cerr != nil {
			closeWith()
			return done, resp.Header.Get("Content-Type"), cerr
		}
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				closeWith()
				return done, resp.Header.Get("Content-Type"), werr
			}
			done += int64(n)
			limiter.add(int64(n))
			limiter.wait(ctx)
			report()
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			closeWith()
			return done, resp.Header.Get("Content-Type"), rerr
		}
	}
	closeWith()
	if err := os.Rename(partPath, dst); err != nil {
		return done, "", err
	}
	if opt.Progress != nil {
		opt.Progress(100, 100)
	}
	return done, resp.Header.Get("Content-Type"), nil
}

// isPlaylistContentType 判断上游响应是否为 HLS 播放列表（用于直链失败时回退 HLS 链路）。
func isPlaylistContentType(ct string) bool {
	ct = strings.ToLower(ct)
	return strings.Contains(ct, "mpegurl")
}

// isHLSURL 判断流地址是否为 HLS 播放列表（按路径后缀，忽略查询串）。
func isHLSURL(raw string) bool {
	if pu, err := url.Parse(raw); err == nil {
		raw = pu.Path
	}
	return strings.HasSuffix(strings.ToLower(raw), ".m3u8")
}
