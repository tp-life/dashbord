// Package contract is the books (书架) module's public protocol: capability IDs with their request
// and response types. It is a leaf package (standard library and workbench/broker only), see
// docs/plans/service-registry-architecture.md §0. `.v1` types only ever gain optional fields.
package contract

import (
	"time"

	"github.com/tp-life/workbench/broker"
)

// ModuleID is the books module's ID (it belongs to the rss feature).
const ModuleID = "books"

// Capabilities provided by books (books.list.v1 / export_annotations.v1 still take JSON).
var (
	// HighlightsV1 lists the text highlights made in books, newest first, for the reader's
	// highlight review.
	HighlightsV1 = broker.Cap[HighlightsReq, Highlights]("books.highlights.v1")
)

// HighlightsReq is HighlightsV1's request; zero values match everything. Query matches the
// highlighted text, the note and the book title.
type HighlightsReq struct {
	Color string `json:"color,omitempty"`
	Query string `json:"query,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

// Highlights is HighlightsV1's response.
type Highlights struct {
	Highlights []Highlight `json:"highlights"`
}

// Highlight is one text highlight in a book.
type Highlight struct {
	ID        string    `json:"id"`
	BookID    string    `json:"book_id"`
	BookTitle string    `json:"book_title"`
	Chapter   string    `json:"chapter,omitempty"`
	Locator   string    `json:"locator,omitempty"`
	Exact     string    `json:"exact"`
	Note      string    `json:"note"`
	Color     string    `json:"color"`
	CreatedAt time.Time `json:"created_at"`
}
