// 在宿主总线发布书籍书签与划线等读取能力，数据由本模块自行核验。
package books

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/tp-life/workbench/broker"
)

// RegisterCapabilities 接收宿主能力总线，无返回值。独立模式没有总线时跳过，注册错误由宿主清单核对。
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}
	man := m.Manifest()
	// 导师引用单独登记。已有定位与自测能力不能自动获得向模型提供文字的权限。
	_ = tutorPassage.Provide(b, m.ID(), man.MustCapability(tutorPassage.ID), m.readTutorPassage)
	_ = readingMark.Provide(b, m.ID(), man.MustCapability(readingMark.ID), m.readingMarks)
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
