package books

import (
	"context"
	"strings"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/books/contract"
)

// ListHighlights returns the text highlights made in books, newest first.
func (s *Store) ListHighlights(req contract.HighlightsReq) ([]contract.Highlight, error) {
	query := `SELECT n.id, b.id, b.title, n.chapter, n.locator, n.exact, n.note, n.color, n.created_at
		FROM book_annotations n JOIN books b ON b.id=n.book_id WHERE n.kind='highlight' AND n.exact<>''`
	var args []any
	if req.Color != "" {
		query += ` AND n.color=?`
		args = append(args, req.Color)
	}
	if q := strings.TrimSpace(req.Query); q != "" {
		like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q) + "%"
		query += ` AND (n.exact LIKE ? ESCAPE '\' OR n.note LIKE ? ESCAPE '\' OR b.title LIKE ? ESCAPE '\')`
		args = append(args, like, like, like)
	}
	query += ` ORDER BY n.created_at DESC, n.id`
	if req.Limit > 0 {
		query += ` LIMIT ?`
		args = append(args, req.Limit)
	}
	rows, err := s.db().Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []contract.Highlight{}
	for rows.Next() {
		var h contract.Highlight
		if err := rows.Scan(&h.ID, &h.BookID, &h.BookTitle, &h.Chapter, &h.Locator, &h.Exact, &h.Note, &h.Color, &h.CreatedAt); err != nil {
			return nil, err
		}
		h.CreatedAt = h.CreatedAt.UTC()
		out = append(out, h)
	}
	return out, rows.Err()
}

// provideHighlights publishes books.highlights.v1.
func (m *Module) provideHighlights(b *broker.Broker) {
	_ = contract.HighlightsV1.Provide(b, m.ID(), module.CapabilitySpec{
		Title:           "列出书架划线",
		Description:     "按颜色或关键词（划线原文、批注、书名）列出书中的划线，最新在前，供阅读的划线回顾使用",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "读取书架中的划线与批注",
	}, func(_ context.Context, _ broker.Caller, req contract.HighlightsReq) (contract.Highlights, error) {
		list, err := m.st.ListHighlights(req)
		if err != nil {
			return contract.Highlights{}, err
		}
		return contract.Highlights{Highlights: list}, nil
	})
}
