package rss

// Inbound pushes: external programs write articles into a push feed (推送源) with a scoped API
// token. The route sits under /api but bypasses the panel session check (core.apiAuthMiddleware
// lets /api/inbound/ through); this handler always requires a token, even when the panel itself
// has no password, so a local script can never write without being explicitly authorised.

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/httpx"

	"github.com/go-chi/chi/v5"
)

// maxInboundBody caps one request (MaxPushBatch items, each body ≤ 1 MiB after rendering).
const maxInboundBody = 8 << 20

type inboundItem struct {
	ExternalID    string     `json:"external_id"`
	Title         string     `json:"title"`
	Content       string     `json:"content"`
	ContentFormat string     `json:"content_format"` // markdown (default) | html | text
	URL           string     `json:"url"`
	Summary       string     `json:"summary"`
	Author        string     `json:"author"`
	Image         string     `json:"image"`
	PublishedAt   *time.Time `json:"published_at"`
}

type inboundReq struct {
	Items []inboundItem `json:"items"`
	// A single item may also be sent at the top level.
	inboundItem
}

func (m *Module) mountInbound(r chi.Router) {
	r.Post("/inbound/v1/feeds/{slug}/items", m.handleInbound)
}

func bearerToken(r *http.Request) string {
	h := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		return strings.TrimSpace(h[7:])
	}
	return ""
}

func (m *Module) handleInbound(w http.ResponseWriter, r *http.Request) {
	slug := chi.URLParam(r, "slug")
	tok := bearerToken(r)
	if tok == "" {
		httpx.WriteErr(w, http.StatusUnauthorized, errors.New("缺少接入令牌（Authorization: Bearer dbt_...）"))
		return
	}
	if m.Tokens == nil {
		httpx.WriteErr(w, http.StatusUnauthorized, errors.New("接入令牌校验未启用"))
		return
	}
	if err := m.Tokens.VerifyAPIToken(tok, "inbound:"+slug); err != nil {
		if errors.Is(err, ErrTokenScope) {
			httpx.WriteErr(w, http.StatusForbidden, fmt.Errorf("令牌无权写入推送源 %q", slug))
			return
		}
		httpx.WriteErr(w, http.StatusUnauthorized, errors.New("接入令牌无效或已撤销"))
		return
	}
	feed, err := m.st.FindRSSFeed(FeedKindPush, PushFeedURL(slug))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			httpx.WriteErr(w, http.StatusNotFound, fmt.Errorf("推送源 %q 不存在，请先在阅读里创建", slug))
			return
		}
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	var in inboundReq
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxInboundBody))
	if err := dec.Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("请求格式错误: %w", err))
		return
	}
	src := in.Items
	if len(src) == 0 && (in.ExternalID != "" || in.Title != "") {
		src = []inboundItem{in.inboundItem}
	}
	if len(src) == 0 {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("items 不能为空"))
		return
	}
	items := make([]PushItem, 0, len(src))
	for i, it := range src {
		p, err := toPushItem(it)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("第 %d 条：%w", i+1, err))
			return
		}
		items = append(items, p)
	}
	res, err := m.st.UpsertPushItems(feed.ID, items)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	created := 0
	var newIDs []string
	for _, x := range res {
		if x.Created {
			created++
			newIDs = append(newIDs, x.ID)
		}
	}
	m.applyRules(feed.ID, newIDs)
	title := feed.Title
	if title == "" {
		title = slug
	}
	m.changed(fmt.Sprintf("%s 推送了 %d 篇（新增 %d）", title, len(res), created))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"results": res})
}

// toPushItem renders and sanitizes one inbound item.
func toPushItem(it inboundItem) (PushItem, error) {
	var body string
	switch strings.ToLower(strings.TrimSpace(it.ContentFormat)) {
	case "", "markdown", "md":
		body = sanitizeHTML(markdownToHTML(it.Content), nil)
	case "html":
		body = sanitizeHTML(it.Content, baseURL(it.URL))
	case "text", "plain":
		var b strings.Builder
		for _, p := range strings.Split(strings.ReplaceAll(it.Content, "\r\n", "\n"), "\n\n") {
			if p = strings.TrimSpace(p); p != "" {
				b.WriteString("<p>" + strings.ReplaceAll(html.EscapeString(p), "\n", "<br>") + "</p>")
			}
		}
		body = b.String()
	default:
		return PushItem{}, fmt.Errorf("content_format 只支持 markdown、html、text")
	}
	if u := strings.TrimSpace(it.URL); u != "" {
		pu, err := url.Parse(u)
		if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") {
			return PushItem{}, errors.New("url 必须是 http(s) 地址")
		}
	}
	summary := strings.TrimSpace(it.Summary)
	if summary == "" {
		summary = excerpt(body, 200)
	}
	image := strings.TrimSpace(it.Image)
	if image == "" {
		image = firstImage(body)
	}
	return PushItem{
		GUID: it.ExternalID, URL: strings.TrimSpace(it.URL), Title: strings.TrimSpace(it.Title),
		Author: it.Author, PublishedAt: it.PublishedAt, Image: image, Summary: summary, Content: body,
	}, nil
}

func baseURL(u string) *url.URL {
	if p, err := url.Parse(strings.TrimSpace(u)); err == nil && p.Scheme != "" {
		return p
	}
	return nil
}

// handleDeleteArticle removes a pushed article (other articles come back with the next fetch).
func (m *Module) handleDeleteArticle(w http.ResponseWriter, r *http.Request) {
	if err := m.st.DeletePushItem(chi.URLParam(r, "id")); err != nil {
		if errors.Is(err, ErrNotFound) {
			writeStoreErr(w, err)
			return
		}
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("删除推送文章")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}
