package rss

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/httpx"

	"github.com/go-chi/chi/v5"

	notescontract "dashbord/modules/notes/contract"
	"dashbord/modules/rss/contract"
)

// markdown renders an article version (original when missing) as Markdown.
func (m *Module) markdown(ctx context.Context, id, version string) (*ArticleMarkdown, error) {
	v, err := m.Article(ctx, id)
	if err != nil {
		return nil, err
	}
	if version == "" {
		version = "original"
	}
	ver, err := m.version(ctx, v, version)
	if err != nil {
		return nil, err
	}
	if ver.Missing {
		version = "original"
		ver = versionView{Title: v.Title, Body: v.Body}
	}
	title := strings.TrimSpace(ver.Title)
	if title == "" {
		title = "无标题文章"
	}
	if v.MediaKind == "video" && v.VideoID != "" {
		if sumMD := m.videoSummaryMarkdown(v.RSSArticle); sumMD != "" {
			return &ArticleMarkdown{ID: v.ID, Title: title, URL: v.URL, FeedTitle: v.FeedTitle, Version: version, Markdown: sumMD}, nil
		}
	}
	return &ArticleMarkdown{ID: v.ID, Title: title, URL: v.URL, FeedTitle: v.FeedTitle, Version: version, Markdown: articleMarkdown(v.RSSArticle, ver.Body)}, nil
}

func (m *Module) mountNotes(r chi.Router) {
	r.Get("/rss/articles/{id}/markdown", m.handleMarkdown)
	r.Post("/rss/articles/{id}/to-note", m.handleToNote)
}

func (m *Module) handleMarkdown(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	md, err := m.markdown(ctx, chi.URLParam(r, "id"), r.URL.Query().Get("version"))
	if err != nil {
		writeMarkdownErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, md)
}

func (m *Module) handleToNote(w http.ResponseWriter, r *http.Request) {
	if !notescontract.CreateV1.Available(m.Broker) {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("笔记模块不可用"))
		return
	}
	var in struct {
		ParentID string `json:"parent_id"`
		Version  string `json:"version"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("请求格式错误"))
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	md, err := m.markdown(ctx, chi.URLParam(r, "id"), in.Version)
	if err != nil {
		writeMarkdownErr(w, err)
		return
	}
	n, err := notescontract.CreateV1.Invoke(ctx, m.Broker, contract.ModuleID, notescontract.CreateReq{
		ParentID: in.ParentID,
		Title:    md.Title,
		Markdown: md.Markdown,
	})
	if err != nil {
		status := http.StatusBadRequest
		if broker.IsUnavailable(err) {
			status = http.StatusServiceUnavailable
		}
		httpx.WriteErr(w, status, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, CreatedNote{ID: n.ID, Title: n.Title, Content: n.Content})
}

func writeMarkdownErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errUnknownVersion):
		httpx.WriteErr(w, http.StatusBadRequest, err)
	case errors.Is(err, ErrNotFound):
		writeStoreErr(w, err)
	default:
		httpx.WriteErr(w, http.StatusBadGateway, err)
	}
}
