package books

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/tp-life/workbench/broker"
)

// RegisterCapabilities publishes books' shelf query and chapter-grouped annotation Markdown export
// capabilities (`books.list.v1`, `books.export_annotations.v1`) onto CapabilityBroker.
// Note: `books` follows the `rss` (阅读) feature switch in `cmd/dashbord/main.go`.
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}
	man := m.Manifest()
	m.provideHighlights(b)

	_ = b.Provide(
		"books",
		man.MustCapability("books.list.v1"),
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req struct {
				Status string `json:"status,omitempty"`
				Query  string `json:"q,omitempty"`
				Tag    string `json:"tag,omitempty"`
			}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &req); err != nil {
					return nil, err
				}
			}
			books, err := m.st.ListBooks(BookFilter{
				Status: strings.TrimSpace(req.Status),
				Query:  strings.TrimSpace(req.Query),
				Tag:    strings.TrimSpace(req.Tag),
			})
			if err != nil {
				return nil, err
			}
			out := make([]bookView, 0, len(books))
			for i := range books {
				out = append(out, m.view(&books[i]))
			}
			return map[string]any{"books": out}, nil
		},
	)

	_ = b.Provide(
		"books",
		man.MustCapability("books.export_annotations.v1"),
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req struct {
				BookID string   `json:"book_id"`
				Colors []string `json:"colors,omitempty"`
			}
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			id := strings.TrimSpace(req.BookID)
			if id == "" {
				return nil, errors.New("缺少 book_id")
			}
			book, err := m.st.GetBook(id)
			if err != nil {
				return nil, err
			}
			anns, err := m.st.ListBookAnnotations(book.ID)
			if err != nil {
				return nil, err
			}
			md := "# 《" + book.Title + "》读书笔记\n\n" + RenderAnnotationsMarkdown(book, anns, req.Colors)
			return map[string]any{
				"book_id":          book.ID,
				"title":            book.Title,
				"author":           book.Author,
				"annotation_count": len(anns),
				"markdown":         md,
			}, nil
		},
	)
}
