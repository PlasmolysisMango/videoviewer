package asmrgay

import pathpkg "path"
import "strings"

// MediaFormat 按扩展名判断在线播放形式：hls（.m3u8 播放列表）、mp4（直链
// 视频/容器）、audio（直链音频，播放器按同一直链协议处理）。非媒体文件返回 ""。
//
// 注意：asmr4 等挂载把 HLS 分片伪装成 .woff2，但作品本身仍是 .m3u8。
func MediaFormat(name string) string {
	switch strings.ToLower(pathpkg.Ext(strings.TrimSpace(name))) {
	case ".m3u8":
		return "hls"
	case ".mp4", ".m4v", ".mkv", ".webm", ".mov", ".avi", ".ts":
		return "mp4"
	case ".mp3", ".m4a", ".aac", ".flac", ".wav", ".ogg", ".opus":
		return "audio"
	default:
		return ""
	}
}

// Playable 表示该文件能否直接进入播放器。
func Playable(name string) bool {
	return MediaFormat(name) != ""
}

// DisplayTitle 去掉媒体扩展名，用作条目标题。
func DisplayTitle(name string) string {
	name = strings.TrimSpace(name)
	ext := pathpkg.Ext(name)
	if ext == "" {
		return name
	}
	switch strings.ToLower(ext) {
	case ".m3u8", ".mp4", ".m4v", ".mkv", ".webm", ".mov", ".avi", ".ts",
		".mp3", ".m4a", ".aac", ".flac", ".wav", ".ogg", ".opus":
		return strings.TrimSuffix(name, ext)
	}
	return name
}
