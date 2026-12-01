// Package subsync aligns external subtitles with a video's audio track using
// alass and a locally extracted FLAC sample. It has no dependency on the HTTP
// server so the timing math, cache and queue can be tested in isolation.
package subsync

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Cue is one subtitle entry, in milliseconds.
type Cue struct {
	StartMs int64  `json:"start_ms"`
	EndMs   int64  `json:"end_ms"`
	Text    string `json:"text"`
}

// SubtitleMeta identifies the subtitle a set of cues came from.
type SubtitleMeta struct {
	Source string
	Name   string
	Lang   string
}

var srtTimeRe = regexp.MustCompile(`(\d{1,2}):(\d{2}):(\d{2})[,.](\d{1,3})\s*-->\s*(\d{1,2}):(\d{2}):(\d{2})[,.](\d{1,3})`)
var htmlTagRe = regexp.MustCompile(`<[^>]+>`)

// ParseSRT mirrors the Flutter parser: CRLF/CR normalization, comma or dot
// milliseconds, 1-3 digit millisecond padding, HTML tag stripping, empty text
// and non-positive ranges dropped, then sorted by start time.
func ParseSRT(raw string) []Cue {
	norm := strings.ReplaceAll(raw, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	var cues []Cue
	for _, block := range strings.Split(norm, "\n\n") {
		m := srtTimeRe.FindStringSubmatch(block)
		if m == nil {
			continue
		}
		start := srtDuration(m[1], m[2], m[3], m[4])
		end := srtDuration(m[5], m[6], m[7], m[8])
		loc := srtTimeRe.FindStringIndex(block)
		if loc == nil {
			continue
		}
		text := ""
		for _, line := range strings.Split(block[loc[1]:], "\n") {
			line = strings.TrimSpace(htmlTagRe.ReplaceAllString(line, ""))
			if line == "" {
				continue
			}
			if text != "" {
				text += "\n"
			}
			text += line
		}
		if text == "" || end <= start {
			continue
		}
		cues = append(cues, Cue{StartMs: start, EndMs: end, Text: text})
	}
	sort.SliceStable(cues, func(i, j int) bool { return cues[i].StartMs < cues[j].StartMs })
	return cues
}

func srtDuration(h, m, s, ms string) int64 {
	hh, _ := strconv.ParseInt(h, 10, 64)
	mm, _ := strconv.ParseInt(m, 10, 64)
	ss, _ := strconv.ParseInt(s, 10, 64)
	for len(ms) < 3 {
		ms += "0"
	}
	millis, _ := strconv.ParseInt(ms[:3], 10, 64)
	return ((hh*60+mm)*60+ss)*1000 + millis
}

func srtTimestamp(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	h := ms / 3_600_000
	ms %= 3_600_000
	m := ms / 60_000
	ms %= 60_000
	s := ms / 1000
	ms %= 1000
	return fmt.Sprintf("%02d:%02d:%02d,%03d", h, m, s, ms)
}

// RenderSRT serializes cues for alass. The cues are sorted by start time so
// alass sees a monotonic reference even if the client sent them out of order.
func RenderSRT(cues []Cue) string {
	sorted := append([]Cue(nil), cues...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].StartMs < sorted[j].StartMs })
	var b strings.Builder
	n := 0
	for _, c := range sorted {
		if c.EndMs <= c.StartMs {
			continue
		}
		n++
		fmt.Fprintf(&b, "%d\n%s --> %s\n%s\n\n", n, srtTimestamp(c.StartMs), srtTimestamp(c.EndMs), c.Text)
	}
	return b.String()
}

// TimingKey must stay byte-for-byte compatible with
// SubtitleService.timingKey in the Flutter client:
//
//	code|playbackSource|source/name/cueCount/firstStart/lastEnd
func TimingKey(code, playbackSource string, meta SubtitleMeta, cues []Cue) string {
	if len(cues) == 0 {
		return ""
	}
	first := cues[0].StartMs
	last := cues[len(cues)-1].EndMs
	return fmt.Sprintf("%s|%s|%s/%s/%d/%d/%d",
		code, playbackSource, meta.Source, meta.Name, len(cues), first, last)
}

// CuesWithin returns cues whose start lies inside [0, windowMs). A small tail
// is kept because alass matches blocks, not individual cue endpoints.
func CuesWithin(cues []Cue, windowMs int64) []Cue {
	if windowMs <= 0 {
		return append([]Cue(nil), cues...)
	}
	out := make([]Cue, 0, len(cues))
	for _, c := range cues {
		if c.StartMs >= windowMs {
			continue
		}
		cc := c
		if cc.EndMs > windowMs {
			cc.EndMs = windowMs
		}
		out = append(out, cc)
	}
	return out
}
