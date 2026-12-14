package collect

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"dashbord/internal/httpx"
	"dashbord/internal/module"
	"dashbord/internal/store"
)

// handleSynthesizeNote gathers every highlight / excerpt saved for one page (same url_norm) into a
// single reading note (docs/plans/clipper.md §3.2-4): the page item (if collected) as the source
// card, then each highlight as a quote followed by its remark. Video time marks come first in time
// order, other highlights in the order they were made. Each gathered item records a derived link.
func (m *Module) handleSynthesizeNote(w http.ResponseWriter, r *http.Request) {
	if m.Notes == nil {
		writeErr(w, module.ErrModuleDisabled)
		return
	}
	var b struct {
		URL      string `json:"url"`
		ItemID   string `json:"item_id"`
		ParentID string `json:"parent_id"`
	}
	if err := decode(w, r, &b); err != nil {
		writeErr(w, fmt.Errorf("%w: %v", errBadRequest, err))
		return
	}
	pageURL := strings.TrimSpace(b.URL)
	if pageURL == "" && b.ItemID != "" {
		it, err := m.st.GetCollectItem(b.ItemID)
		if err != nil {
			writeErr(w, err)
			return
		}
		pageURL = it.URL
	}
	if pageURL == "" {
		writeErr(w, fmt.Errorf("%w: 需要网页地址或收藏", errBadRequest))
		return
	}
	items, err := m.st.FindCollectByURL(pageURL)
	if err != nil {
		writeErr(w, err)
		return
	}
	title, md, used := SynthesizeMarkdown(items)
	if len(used) == 0 {
		writeErr(w, fmt.Errorf("%w: 这个网页还没有划线或摘抄", errBadRequest))
		return
	}
	n, err := m.Notes.CreateFromMarkdown(b.ParentID, title, md)
	if err != nil {
		writeErr(w, err)
		return
	}
	m.st.RebuildCollectNoteEmbeds(n.ID, n.Content)
	for _, id := range used {
		if err := m.st.AddCollectDerivedNote(id, n.ID); err != nil {
			writeErr(w, err)
			return
		}
	}
	count := len(used)
	if pageItemOf(items) != nil {
		count--
	}
	m.changed("汇总划线为笔记: " + title)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"note": n, "count": count})
}

// pageItemOf returns the whole-page item among items for one URL (the first non-excerpt).
func pageItemOf(items []store.CollectItem) *store.CollectItem {
	for i := range items {
		if items[i].Kind != store.CollectKindText {
			return &items[i]
		}
	}
	return nil
}

// timeMark is the video time mark of an excerpt: meta.highlight (a highlight made while a video
// plays) or meta.video (a time point from the extension's 视频 tab). nil when it has none.
func timeMark(it store.CollectItem) map[string]any {
	for _, k := range []string{"video", "highlight"} {
		if h, ok := it.Meta[k].(map[string]any); ok {
			if _, has := h["timestamp_s"]; has {
				return h
			}
		}
	}
	return nil
}

// highlightTS returns the video time mark of an excerpt in seconds (-1 when none).
func highlightTS(it store.CollectItem) int64 {
	switch v := timeMark(it)["timestamp_s"].(type) {
	case float64:
		if v >= 0 {
			return int64(v)
		}
	case int64:
		return v
	case int:
		return int64(v)
	}
	return -1
}

func highlightFrame(it store.CollectItem) string {
	s, _ := timeMark(it)["frame_sha256"].(string)
	return s
}

// timePrefix is the "[mm:ss] " the extension puts before a time point's text.
var timePrefix = regexp.MustCompile(`^\[\d{1,2}(?::\d{2}){1,2}\]\s*`)

// SynthesizeMarkdown renders the reading note for the items saved under one URL. It returns the
// note title, its Markdown and the IDs of the items it used (page item first, when present).
func SynthesizeMarkdown(items []store.CollectItem) (string, string, []string) {
	page := pageItemOf(items)
	var marks []store.CollectItem
	for _, it := range items {
		if it.Kind == store.CollectKindText {
			marks = append(marks, it)
		}
	}
	if len(marks) == 0 {
		return "", "", nil
	}
	sort.SliceStable(marks, func(i, j int) bool {
		ti, tj := highlightTS(marks[i]), highlightTS(marks[j])
		switch {
		case ti >= 0 && tj >= 0:
			return ti < tj
		case ti >= 0 || tj >= 0:
			return ti >= 0 // time marks first
		}
		return marks[i].CreatedAt.Before(marks[j].CreatedAt)
	})

	srcTitle, srcURL, site := "", marks[0].URL, ""
	if page != nil {
		srcTitle, srcURL = page.Title, page.URL
		site, _ = page.Meta["site"].(string)
	}
	if srcTitle == "" || srcTitle == srcURL {
		srcTitle = marks[0].SourceLabel
	}
	if site == "" {
		site, _ = marks[0].Meta["site"].(string)
	}
	if srcTitle == "" {
		srcTitle = srcURL
	}

	var b strings.Builder
	fmt.Fprintf(&b, "来源：[%s](%s)", escapeMDLink(srcTitle), srcURL)
	if site != "" {
		b.WriteString(" · " + site)
	}
	b.WriteString("\n\n")
	used := []string{}
	if page != nil {
		fmt.Fprintf(&b, "<div data-collect=\"%s\"></div>\n\n", html.EscapeString(page.ID))
		used = append(used, page.ID)
	}
	fmt.Fprintf(&b, "## 重点划线与批注（共 %d 处）\n\n", len(marks))
	for _, it := range marks {
		var quote []string
		if ts := highlightTS(it); ts >= 0 {
			quote = append(quote, fmt.Sprintf("**[%s](%s)**", FormatTimestamp(ts), WithTimestamp(it.URL, ts)))
		}
		body := strings.TrimSpace(it.Content)
		if _, ok := it.Meta["video"].(map[string]any); ok && highlightTS(it) >= 0 {
			body = timePrefix.ReplaceAllString(body, "") // the time is the link above
		}
		if body != "" {
			quote = append(quote, strings.Split(body, "\n")...)
		}
		if sha := highlightFrame(it); sha != "" && !strings.Contains(it.Content, sha) {
			quote = append(quote, "![](/api/collect/blobs/"+sha+")")
		}
		for _, line := range quote {
			b.WriteString(strings.TrimRight("> "+line, " ") + "\n")
		}
		b.WriteString("\n")
		if note := strings.TrimSpace(it.Note); note != "" {
			b.WriteString(note + "\n\n")
		}
		used = append(used, it.ID)
	}
	return "读书笔记 · " + srcTitle, b.String(), used
}

// FormatTimestamp renders seconds as m:ss or h:mm:ss.
func FormatTimestamp(s int64) string {
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// WithTimestamp returns a link that opens raw at second s (YouTube t=754s, Bilibili t=754, others
// a #t=754 media fragment).
func WithTimestamp(raw string, s int64) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	q := u.Query()
	switch {
	case host == "youtu.be" || strings.HasSuffix(host, "youtube.com"):
		q.Set("t", strconv.FormatInt(s, 10)+"s")
	case strings.HasSuffix(host, "bilibili.com"):
		q.Set("t", strconv.FormatInt(s, 10))
	default:
		u.Fragment = "t=" + strconv.FormatInt(s, 10)
		return u.String()
	}
	u.RawQuery = q.Encode()
	return u.String()
}
