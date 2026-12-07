package rss

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"dashbord/internal/httpx"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

// NoteSink creates notes (implemented by the notes module; nil disables "save as note").
type NoteSink interface {
	CreateFromMarkdown(parentID, title, md string) (*store.Note, error)
}

// ArticleMarkdown is an article version converted for notes.
type ArticleMarkdown struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	URL       string `json:"url"`
	FeedTitle string `json:"feed_title"`
	Version   string `json:"version"`
	// Markdown is the body with a source line on top.
	Markdown string `json:"markdown"`
}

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
	if m.Notes == nil {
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
	n, err := m.Notes.CreateFromMarkdown(in.ParentID, md.Title, md.Markdown)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, n)
}

func writeMarkdownErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errUnknownVersion):
		httpx.WriteErr(w, http.StatusBadRequest, err)
	case errors.Is(err, store.ErrNotFound):
		writeStoreErr(w, err)
	default:
		httpx.WriteErr(w, http.StatusBadGateway, err)
	}
}
