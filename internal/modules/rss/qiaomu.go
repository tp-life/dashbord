package rss

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"dashbord/internal/store"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
)

// Qiaomu is a read-only client of the public Qiaomu reader API (https://rss.qiaomu.ai): a curated
// catalogue of sources whose entries may come with a Chinese translation or rewrite.

// QiaomuSource is one channel of the curated catalogue.
type QiaomuSource struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Category    string `json:"category"`
	Description string `json:"description"`
	SiteURL     string `json:"site_url"`
	Entries     int    `json:"entries"`
}

type qiaomuClient struct {
	m  *Module
	mu sync.Mutex
	// sources cache
	cachedAt time.Time
	origin   string
	sources  []QiaomuSource
}

const qiaomuCatalogTTL = 10 * time.Minute

func (q *qiaomuClient) getJSON(ctx context.Context, path string, dest any) error {
	origin := q.m.settings().QiaomuOrigin
	body, _, err := get(ctx, q.m.httpClientFor(ctx, false), origin+path, "", "", "application/json", maxFeedBytes)
	if err != nil {
		return fmt.Errorf("乔木服务: %w", err)
	}
	if err := json.Unmarshal(body, dest); err != nil {
		return fmt.Errorf("乔木服务返回了无法识别的数据: %w", err)
	}
	return nil
}

// Sources returns the curated catalogue (cached for a few minutes).
func (q *qiaomuClient) Sources(ctx context.Context, force bool) ([]QiaomuSource, error) {
	origin := q.m.settings().QiaomuOrigin
	q.mu.Lock()
	if !force && q.origin == origin && time.Since(q.cachedAt) < qiaomuCatalogTTL {
		defer q.mu.Unlock()
		return q.sources, nil
	}
	q.mu.Unlock()
	var body struct {
		Sources []struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			NameZh      string `json:"nameZh"`
			Category    string `json:"category"`
			Description string `json:"description"`
			SiteURL     string `json:"siteUrl"`
			Enabled     *bool  `json:"enabled"`
			EntryCount  int    `json:"entryCount"`
		} `json:"sources"`
	}
	if err := q.getJSON(ctx, "/api/sources", &body); err != nil {
		return nil, err
	}
	out := make([]QiaomuSource, 0, len(body.Sources))
	for _, s := range body.Sources {
		if s.ID == "" || s.Name == "" || (s.Enabled != nil && !*s.Enabled) {
			continue
		}
		name := s.Name
		if s.NameZh != "" {
			name = s.NameZh
		}
		out = append(out, QiaomuSource{ID: s.ID, Name: name, Category: s.Category, Description: s.Description, SiteURL: s.SiteURL, Entries: s.EntryCount})
	}
	q.mu.Lock()
	q.origin, q.cachedAt, q.sources = origin, time.Now(), out
	q.mu.Unlock()
	return out, nil
}

// Source returns one catalogue entry.
func (q *qiaomuClient) Source(ctx context.Context, id string) (*QiaomuSource, error) {
	list, err := q.Sources(ctx, false)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == id {
			return &list[i], nil
		}
	}
	return nil, fmt.Errorf("乔木精选中没有频道 %q", id)
}

type qiaomuEntry struct {
	ID          string          `json:"id"`
	Title       string          `json:"title"`
	TitleZh     string          `json:"titleZh"`
	Link        string          `json:"link"`
	Author      string          `json:"author"`
	Published   string          `json:"published"`
	PublishedTs json.RawMessage `json:"publishedTs"`
	Summary     string          `json:"summary"`
	SummaryZh   string          `json:"summaryZh"`
	Content     string          `json:"content"`
	Image       string          `json:"image"`
	Audio       json.RawMessage `json:"audio"`
}

func (e *qiaomuEntry) article() (store.RSSArticle, bool) {
	if e.ID == "" {
		return store.RSSArticle{}, false
	}
	base, _ := url.Parse(e.Link)
	content := sanitizeHTML(e.Content, base)
	a := store.RSSArticle{
		GUID:    e.ID,
		URL:     absURL(nil, e.Link),
		Title:   strings.TrimSpace(e.Title),
		TitleZh: strings.TrimSpace(e.TitleZh),
		Author:  clip(strings.TrimSpace(e.Author), 100),
		Image:   absURL(nil, e.Image),
		Content: content,
	}
	if a.Title == "" {
		a.Title = "(无标题)"
	}
	switch {
	case e.SummaryZh != "":
		a.Summary = clip(plainText(e.SummaryZh), 200)
	case e.Summary != "":
		a.Summary = clip(plainText(e.Summary), 200)
	default:
		a.Summary = excerpt(content, 200)
	}
	if t := parseQiaomuTime(e.PublishedTs, e.Published); !t.IsZero() {
		a.PublishedAt = &t
	}
	var audio string
	if json.Unmarshal(e.Audio, &audio) != nil {
		var obj struct {
			URL string `json:"url"`
		}
		if json.Unmarshal(e.Audio, &obj) == nil {
			audio = obj.URL
		}
	}
	a.Audio = absURL(nil, audio)
	return a, true
}

func parseQiaomuTime(ts json.RawMessage, s string) time.Time {
	raw := strings.Trim(string(ts), `"`)
	if ms, err := strconv.ParseInt(raw, 10, 64); err == nil && ms > 0 {
		return time.UnixMilli(ms).UTC()
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC()
	}
	return time.Time{}
}

// Entries returns the latest entries of a source.
func (q *qiaomuClient) Entries(ctx context.Context, sourceID string, limit int) ([]store.RSSArticle, error) {
	var body struct {
		Entries []qiaomuEntry `json:"entries"`
	}
	if err := q.getJSON(ctx, fmt.Sprintf("/api/sources/%s/entries?limit=%d", url.PathEscape(sourceID), limit), &body); err != nil {
		return nil, err
	}
	out := make([]store.RSSArticle, 0, len(body.Entries))
	for i := range body.Entries {
		if a, ok := body.Entries[i].article(); ok {
			out = append(out, a)
		}
	}
	return out, nil
}

// Entry returns one entry with its full content.
func (q *qiaomuClient) Entry(ctx context.Context, id string) (*store.RSSArticle, error) {
	var body struct {
		Entry qiaomuEntry `json:"entry"`
	}
	if err := q.getJSON(ctx, "/api/entry/"+url.PathEscape(id), &body); err != nil {
		return nil, err
	}
	a, ok := body.Entry.article()
	if !ok {
		return nil, errors.New("乔木服务没有返回这篇文章")
	}
	return &a, nil
}

// errNoVersion means the requested reading version does not exist for the entry.
var errNoVersion = errors.New("这篇文章没有该版本")

// Rewrite returns the Qiaomu rewrite of an entry as HTML.
func (q *qiaomuClient) Rewrite(ctx context.Context, id string) (title, body string, err error) {
	var r struct {
		Rewrite *struct {
			Title    string `json:"title"`
			Body     string `json:"body"`
			BodyHTML string `json:"bodyHtml"`
		} `json:"rewrite"`
	}
	if err := q.getJSON(ctx, "/api/entry/"+url.PathEscape(id)+"/rewrite", &r); err != nil {
		if strings.Contains(err.Error(), "HTTP 404") || strings.Contains(err.Error(), "HTTP 410") {
			return "", "", errNoVersion
		}
		return "", "", err
	}
	if r.Rewrite == nil || (r.Rewrite.Body == "" && r.Rewrite.BodyHTML == "") {
		return "", "", errNoVersion
	}
	h := r.Rewrite.BodyHTML
	if h == "" {
		h = markdownToHTML(r.Rewrite.Body)
	}
	return r.Rewrite.Title, sanitizeHTML(h, nil), nil
}

// Translation returns the paragraph translation of an entry as HTML.
func (q *qiaomuClient) Translation(ctx context.Context, id string) (string, error) {
	var r struct {
		Translation *struct {
			Content []struct {
				Target string `json:"target"`
			} `json:"content"`
		} `json:"translation"`
	}
	if err := q.getJSON(ctx, "/api/entry/"+url.PathEscape(id)+"/translation", &r); err != nil {
		if strings.Contains(err.Error(), "HTTP 404") || strings.Contains(err.Error(), "HTTP 410") {
			return "", errNoVersion
		}
		return "", err
	}
	if r.Translation == nil {
		return "", errNoVersion
	}
	var b strings.Builder
	for _, p := range r.Translation.Content {
		if t := strings.TrimSpace(p.Target); t != "" {
			b.WriteString(markdownToHTML(t))
		}
	}
	if b.Len() == 0 {
		return "", errNoVersion
	}
	return sanitizeHTML(b.String(), nil), nil
}

var md = goldmark.New(goldmark.WithExtensions(extension.GFM))

func markdownToHTML(src string) string {
	var buf bytes.Buffer
	if err := md.Convert([]byte(src), &buf); err != nil {
		return "<p>" + src + "</p>"
	}
	return buf.String()
}
