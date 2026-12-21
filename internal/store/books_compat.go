package store

import (
	"errors"
	"math"

	modbooks "github.com/tp-life/dashbord/modules/books"
)

const (
	BookStatusWant     = modbooks.BookStatusWant
	BookStatusReading  = modbooks.BookStatusReading
	BookStatusFinished = modbooks.BookStatusFinished
	BookAnnHighlight   = modbooks.BookAnnHighlight
	BookAnnBookmark    = modbooks.BookAnnBookmark
	BooksLocalKey      = modbooks.BooksLocalKey
	bookExactMax       = 4000
	bookContextMax     = 48
	bookNoteMax        = 20000
)

var (
	BookColors = modbooks.BookColors
	BookStyles = modbooks.BookStyles
)

func pick(v string, allowed []string) string {
	for _, a := range allowed {
		if v == a {
			return v
		}
	}
	return allowed[0]
}

func roundPct(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 1 {
		v = 1
	}
	return math.Round(v*10000) / 10000
}

type (
	Book                = modbooks.Book
	BookAnnotation      = modbooks.BookAnnotation
	BookProgress        = modbooks.BookProgress
	BookReadingDay      = modbooks.BookReadingDay
	BookFile            = modbooks.BookFile
	BooksLocalSettings  = modbooks.BooksLocalSettings
	BookFilter          = modbooks.BookFilter
	BookPatch           = modbooks.BookPatch
	BookAnnotationPatch = modbooks.BookAnnotationPatch
	BookDayTotal        = modbooks.BookDayTotal
)

func BookIDForSHA(sha string) string            { return modbooks.BookIDForSHA(sha) }
func BookProgressID(bookID, devID string) string { return modbooks.BookProgressID(bookID, devID) }
func BookReadingDayID(date, devID, bookID string) string {
	return modbooks.BookReadingDayID(date, devID, bookID)
}

func mapBooksErr(err error) error {
	if errors.Is(err, modbooks.ErrNotFound) {
		return ErrNotFound
	}
	return err
}

// migrateBooks preserves the exact legacy flagship SQLite DDL so SchemaVersion = 27
// and internal/store/testdata/schema_fingerprint.txt remain completely unchanged.
func (s *Store) migrateBooks() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS books (
	id            TEXT PRIMARY KEY,
	file_sha256   TEXT NOT NULL DEFAULT '',
	format        TEXT NOT NULL DEFAULT '',
	file_name     TEXT NOT NULL DEFAULT '',
	size          INTEGER NOT NULL DEFAULT 0,
	title         TEXT NOT NULL DEFAULT '',
	author        TEXT NOT NULL DEFAULT '',
	language      TEXT NOT NULL DEFAULT '',
	publisher     TEXT NOT NULL DEFAULT '',
	pages         INTEGER NOT NULL DEFAULT 0,
	cover         TEXT NOT NULL DEFAULT '',
	status        TEXT NOT NULL DEFAULT 'want',
	tags          TEXT NOT NULL DEFAULT '[]',
	rating        INTEGER NOT NULL DEFAULT 0,
	origin_device TEXT NOT NULL DEFAULT '',
	added_at      DATETIME NOT NULL,
	finished_at   DATETIME,
	updated_at    DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_books_sha ON books(file_sha256);

CREATE TABLE IF NOT EXISTS book_annotations (
	id          TEXT PRIMARY KEY,
	book_id     TEXT NOT NULL,
	kind        TEXT NOT NULL DEFAULT 'highlight',
	style       TEXT NOT NULL DEFAULT 'highlight',
	color       TEXT NOT NULL DEFAULT 'yellow',
	locator     TEXT NOT NULL DEFAULT '',
	pos         REAL NOT NULL DEFAULT 0,
	exact       TEXT NOT NULL DEFAULT '',
	prefix      TEXT NOT NULL DEFAULT '',
	suffix      TEXT NOT NULL DEFAULT '',
	note        TEXT NOT NULL DEFAULT '',
	chapter     TEXT NOT NULL DEFAULT '',
	page_label  TEXT NOT NULL DEFAULT '',
	created_at  DATETIME NOT NULL,
	updated_at  DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_book_annotations_book ON book_annotations(book_id, pos);

CREATE TABLE IF NOT EXISTS book_progress (
	id          TEXT PRIMARY KEY,
	book_id     TEXT NOT NULL,
	device_id   TEXT NOT NULL,
	device_name TEXT NOT NULL DEFAULT '',
	locator     TEXT NOT NULL DEFAULT '',
	percent     REAL NOT NULL DEFAULT 0,
	chapter     TEXT NOT NULL DEFAULT '',
	updated_at  DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_book_progress_book ON book_progress(book_id);

CREATE TABLE IF NOT EXISTS book_reading_days (
	id          TEXT PRIMARY KEY,
	date        TEXT NOT NULL,
	device_id   TEXT NOT NULL,
	book_id     TEXT NOT NULL,
	seconds     INTEGER NOT NULL DEFAULT 0,
	pages       INTEGER NOT NULL DEFAULT 0,
	updated_at  DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_book_reading_days_date ON book_reading_days(date);

-- Machine-local file state (excluded from sync: local presence, upload state and local paths).
CREATE TABLE IF NOT EXISTS book_files (
	sha256      TEXT PRIMARY KEY,
	local       INTEGER NOT NULL DEFAULT 0,
	remote      INTEGER NOT NULL DEFAULT 0,
	local_path  TEXT NOT NULL DEFAULT '',
	source      TEXT NOT NULL DEFAULT '',
	updated_at  DATETIME NOT NULL
);
`)
	return err
}

// BooksStore returns a standalone *modbooks.Store bound to the flagship Workbench store.
func (s *Store) BooksStore() *modbooks.Store {
	wb, err := s.WorkbenchStore()
	if err != nil {
		panic("BooksStore: " + err.Error())
	}
	bs := modbooks.NewStore(wb)
	bs.OnDeleteBookChat = func(subject string) {
		_ = s.DeleteReadingChat(subject)
	}
	return bs
}

// ---------- Thin compatibility forwarders to modules/books ----------

func (s *Store) ListBooks(f BookFilter) ([]Book, error) {
	return s.BooksStore().ListBooks(f)
}
func (s *Store) GetBook(id string) (*Book, error) {
	b, err := s.BooksStore().GetBook(id)
	return b, mapBooksErr(err)
}
func (s *Store) ImportBook(in Book) (*Book, bool, error) {
	return s.BooksStore().ImportBook(in)
}
func (s *Store) UpdateBook(id string, p BookPatch) (*Book, error) {
	b, err := s.BooksStore().UpdateBook(id, p)
	return b, mapBooksErr(err)
}
func (s *Store) DeleteBook(id string) error {
	return mapBooksErr(s.BooksStore().DeleteBook(id))
}
func (s *Store) RegisterBookFile(sha, source, localPath string) error {
	return s.BooksStore().RegisterBookFile(sha, source, localPath)
}
func (s *Store) GetBookFile(sha string) (*BookFile, error) {
	f, err := s.BooksStore().GetBookFile(sha)
	return f, mapBooksErr(err)
}
func (s *Store) SaveBookProgress(bookID, deviceID, deviceName, locator string, percent float64, chapter string) (*BookProgress, error) {
	return s.BooksStore().SaveBookProgress(bookID, deviceID, deviceName, locator, percent, chapter)
}
func (s *Store) ListBookAnnotations(bookID string) ([]BookAnnotation, error) {
	return s.BooksStore().ListBookAnnotations(bookID)
}
func (s *Store) CreateBookAnnotation(a BookAnnotation) (*BookAnnotation, error) {
	return s.BooksStore().CreateBookAnnotation(a)
}
func (s *Store) UpdateBookAnnotation(id string, p BookAnnotationPatch) (*BookAnnotation, error) {
	a, err := s.BooksStore().UpdateBookAnnotation(id, p)
	return a, mapBooksErr(err)
}
func (s *Store) DeleteBookAnnotation(id string) error {
	return mapBooksErr(s.BooksStore().DeleteBookAnnotation(id))
}
func (s *Store) AddBookReading(date, deviceID, bookID string, seconds, pages int) error {
	return s.BooksStore().AddBookReading(date, deviceID, bookID, seconds, pages)
}
func (s *Store) ListBookReadingTotals(since string) ([]BookDayTotal, error) {
	return s.BooksStore().ListBookReadingTotals(since)
}
