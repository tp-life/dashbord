package adapters

import (
	"dashbord/internal/store"
	modbooks "github.com/tp-life/dashbord/modules/books"
)

// NewBooksAdapter delegates to standalone modules/books' BooksAdapter.
func NewBooksAdapter(st *store.Store) *modbooks.BooksAdapter {
	return modbooks.NewBooksAdapter(st.BooksStore())
}
