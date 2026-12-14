package store

import (
	"math"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Page highlights and video time marks are text excerpts (kind=text) whose meta.highlight holds a
// portable anchor (docs/plans/clipper.md §2.1). It is synced with the rest of meta; every field is
// device-independent (no tab IDs, no local paths).

// Highlight anchor limits.
const (
	highlightExactMax   = 2000
	highlightContextMax = 32
)

// HighlightColors are the accepted highlight colors; the first is the default.
var HighlightColors = []string{"yellow", "green", "blue", "purple"}

// normalizeCollectHighlight rewrites meta.highlight in place to its canonical form so both devices
// serialize the same bytes (二次同步 0 字节): known keys only, clipped text, integer seconds and a
// valid frame hash. A highlight without exact text or a time mark is dropped.
func normalizeCollectHighlight(meta map[string]any) {
	raw, ok := meta["highlight"]
	if !ok {
		return
	}
	h, ok := raw.(map[string]any)
	if !ok {
		delete(meta, "highlight")
		return
	}
	out := map[string]any{}
	if v, _ := h["exact"].(string); strings.TrimSpace(v) != "" {
		out["exact"] = clipRunes(strings.TrimSpace(v), highlightExactMax)
	}
	if v, _ := h["prefix"].(string); v != "" {
		out["prefix"] = lastRunes(v, highlightContextMax)
	}
	if v, _ := h["suffix"].(string); v != "" {
		out["suffix"] = clipRunes(v, highlightContextMax)
	}
	color, _ := h["color"].(string)
	out["color"] = HighlightColors[0]
	for _, c := range HighlightColors {
		if c == color {
			out["color"] = c
		}
	}
	switch v := h["timestamp_s"].(type) {
	case float64:
		if v >= 0 && !math.IsNaN(v) && !math.IsInf(v, 0) {
			out["timestamp_s"] = int64(v)
		}
	case int:
		if v >= 0 {
			out["timestamp_s"] = int64(v)
		}
	case int64:
		if v >= 0 {
			out["timestamp_s"] = v
		}
	}
	if v, _ := h["frame_sha256"].(string); sha256Re.MatchString(strings.ToLower(v)) {
		out["frame_sha256"] = strings.ToLower(v)
	}
	if out["exact"] == nil && out["timestamp_s"] == nil {
		delete(meta, "highlight")
		return
	}
	meta["highlight"] = out
}

// lastRunes keeps the last n runes of s (the context right before a selection).
func lastRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[len(r)-n:])
}

var collectFrameRe = regexp.MustCompile(`"frame_sha256":\s*"([0-9a-f]{64})"`)

// collectItemInlineBlobRefs returns blobs referenced from item content (excerpts embedding a video
// frame as ![](/api/collect/blobs/<sha>)) and from meta.highlight.frame_sha256, so the GC never
// deletes a frame a highlight still points at. Blobs first seen here get a metadata row so a
// device that received the highlight through sync can pull the frame on demand.
func (s *Store) collectItemInlineBlobRefs(out map[string]bool) {
	rows, err := s.db.Query(`SELECT content, meta FROM collect_items WHERE content LIKE '%/api/collect/blobs/%' OR meta LIKE '%frame_sha256%'`)
	if err != nil {
		return
	}
	var found []string
	for rows.Next() {
		var content, meta string
		if rows.Scan(&content, &meta) != nil {
			continue
		}
		for _, m := range CollectBlobURLRe.FindAllStringSubmatch(content, -1) {
			found = append(found, m[1])
		}
		for _, m := range collectFrameRe.FindAllStringSubmatch(meta, -1) {
			found = append(found, m[1])
		}
	}
	_ = rows.Close()
	for _, sha := range found {
		if !out[sha] {
			out[sha] = true
			s.ensureCollectBlobMeta(CollectBlob{SHA256: sha, Name: "image"})
		}
	}
}
