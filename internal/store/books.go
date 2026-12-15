package store

// 阅读 · 本地书架 (books) store layer.
//
// Multi-device sync (AGENTS.md 1.1-2): own sync module "books". Synced entity types:
//   - book:       books row (metadata, small cover, status, tags, rating). ID = UUIDv5(file sha256), so
//                 the same file imported offline on two devices converges to one book.
//   - annotation: book_annotations row (highlight / bookmark with portable locator + text quote).
//   - progress:   book_progress row, one per (book, device): ID = UUIDv5(book, device) so devices never
//                 overwrite each other's position.
//   - day:        book_reading_days row, one per (date, device, book): per-device counters sum up.
//
// NOT synced (machine-local, see comments at each table): book_files (local/remote presence and the
// path of files indexed from a watched folder), books_local settings (watched folder path, upload
// switch). File content goes through a separate encrypted blob channel (internal/modules/books).
//
// Every user-initiated write below calls RecordSyncChange(SyncModBooks, ...) with the same entity ID
// the sync adapter exports; the Sync* methods used by the adapter never do.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Book formats, statuses and annotation enums.
const (
	BookFormatEPUB = "epub"
	BookFormatPDF  = "pdf"

	BookStatusWant     = "want"
	BookStatusReading  = "reading"
	BookStatusFinished = "finished"

	BookAnnHighlight = "highlight"
	BookAnnBookmark  = "bookmark"

	// BooksLocalKey stores machine-local preferences (watched folder, upload switch); never synced.
	BooksLocalKey = "books_local"

	bookCoverMax    = 64 << 10 // data URL length cap (≈48 KB image)
	bookLocatorMax  = 8 << 10
	bookNoteMax     = 20000
	bookExactMax    = 4000
	bookContextMax  = 48
	bookTitleMax    = 300
	bookTagsMax     = 20
	bookChapterMax  = 200
	bookDeviceIDMax = 64
)

// BookColors are the accepted highlight colors; the first is the default.
var BookColors = []string{"yellow", "green", "blue", "purple", "red"}

// BookStyles are the accepted highlight styles; the first is the default.
var BookStyles = []string{"highlight", "underline", "squiggly"}

// ErrBookInvalid marks a validation failure (HTTP 400).
var ErrBookInvalid = errors.New("invalid book request")

func bookInvalid(msg string) error { return fmt.Errorf("%w: %s", ErrBookInvalid, msg) }

// BookIDForSHA is the deterministic book ID of a file.
func BookIDForSHA(sha string) string { return SyncDeterministicUUID5("books", "book", sha) }

// BookProgressID is the deterministic progress row ID of one device.
func BookProgressID(bookID, deviceID string) string {
	return SyncDeterministicUUID5("books", "progress", bookID, deviceID)
}

// BookReadingDayID is the deterministic stats row ID of one device, day and book.
func BookReadingDayID(date, deviceID, bookID string) string {
	return SyncDeterministicUUID5("books", "day", date, deviceID, bookID)
}

// Book is one shelf entry. The sync payload is BookSync; File and Progress are machine-local joins.
type Book struct {
	ID           string     `json:"id"`
	FileSHA256   string     `json:"file_sha256"`
	Format       string     `json:"format"`
	FileName     string     `json:"file_name"`
	Size         int64      `json:"size"`
	Title        string     `json:"title"`
	Author       string     `json:"author"`
	Language     string     `json:"language"`
	Publisher    string     `json:"publisher"`
	Pages        int        `json:"pages"`
	Cover        string     `json:"cover,omitempty"`
	Status       string     `json:"status"`
	Tags         []string   `json:"tags"`
	Rating       int        `json:"rating"`
	OriginDevice string     `json:"origin_device"`
	AddedAt      time.Time  `json:"added_at"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
	UpdatedAt    time.Time  `json:"updated_at"`

	File     *BookFile      `json:"file,omitempty"`
	Progress []BookProgress `json:"progress,omitempty"`
	Counts   *BookCounts    `json:"counts,omitempty"`
}

// BookCounts summarizes a book's annotations for the shelf.
type BookCounts struct {
	Highlights int `json:"highlights"`
	Notes      int `json:"notes"`
	Bookmarks  int `json:"bookmarks"`
}

// BookFile is the machine-local file state (never synced).
type BookFile struct {
	SHA256    string `json:"sha256"`
	Local     bool   `json:"local"`
	Remote    bool   `json:"remote"`
	LocalPath string `json:"local_path,omitempty"` // set for files indexed in place from a watched folder
	Source    string `json:"source"`               // upload | watch | collect | url | pull
}

// BookProgress is one device's reading position.
type BookProgress struct {
	ID         string    `json:"id"`
	BookID     string    `json:"book_id"`
	DeviceID   string    `json:"device_id"`
	DeviceName string    `json:"device_name"`
	Locator    string    `json:"locator"`
	Percent    float64   `json:"percent"`
	Chapter    string    `json:"chapter"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// BookAnnotation is a highlight (optionally with a note) or a bookmark.
type BookAnnotation struct {
	ID        string    `json:"id"`
	BookID    string    `json:"book_id"`
	Kind      string    `json:"kind"`
	Style     string    `json:"style"`
	Color     string    `json:"color"`
	Locator   string    `json:"locator"`
	Pos       float64   `json:"pos"`
	Exact     string    `json:"exact"`
	Prefix    string    `json:"prefix"`
	Suffix    string    `json:"suffix"`
	Note      string    `json:"note"`
	Chapter   string    `json:"chapter"`
	PageLabel string    `json:"page_label"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// BookReadingDay is one device's reading time for one book on one local date (YYYY-MM-DD).
type BookReadingDay struct {
	ID        string    `json:"id"`
	Date      string    `json:"date"`
	DeviceID  string    `json:"device_id"`
	BookID    string    `json:"book_id"`
	Seconds   int       `json:"seconds"`
	Pages     int       `json:"pages"`
	UpdatedAt time.Time `json:"updated_at"`
}

// BooksLocalSettings are machine-local preferences.
type BooksLocalSettings struct {
	// UploadFiles uploads book files (encrypted) to the sync bucket; downloads are always manual.
	UploadFiles bool `json:"upload_files"`
	// WatchDir is a local library folder scanned for EPUB / PDF files (indexed in place).
	WatchDir string `json:"watch_dir"`
	// MaxUploadMB skips larger files (0 = no limit).
	MaxUploadMB int `json:"max_upload_mb"`
}

// DefaultBooksLocalSettings uploads files by default (the user chose S3 sync with manual download).
func DefaultBooksLocalSettings() BooksLocalSettings {
	return BooksLocalSettings{UploadFiles: true, MaxUploadMB: 200}
}

// GetBooksLocalSettings reads machine-local preferences.
func (s *Store) GetBooksLocalSettings() BooksLocalSettings {
	c := DefaultBooksLocalSettings()
	_, _ = s.GetAppSettingJSON(BooksLocalKey, &c)
	if c.MaxUploadMB < 0 {
		c.MaxUploadMB = 0
	}
	c.WatchDir = strings.TrimSpace(c.WatchDir)
	return c
}

// SaveBooksLocalSettings persists machine-local preferences (no outbox: excluded from sync).
func (s *Store) SaveBooksLocalSettings(c BooksLocalSettings) (BooksLocalSettings, error) {
	if c.MaxUploadMB < 0 {
		c.MaxUploadMB = 0
	}
	c.WatchDir = strings.TrimSpace(c.WatchDir)
	return c, s.SaveAppSettingJSON(BooksLocalKey, c)
}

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

// ---------------------------------------------------------------- normalization

func normalizeBookTags(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, t := range in {
		t = clipRunes(strings.TrimSpace(t), 32)
		if t == "" || seen[strings.ToLower(t)] {
			continue
		}
		seen[strings.ToLower(t)] = true
		out = append(out, t)
		if len(out) >= bookTagsMax {
			break
		}
	}
	sort.Strings(out)
	return out
}

func validBookStatus(s string) string {
	switch s {
	case BookStatusWant, BookStatusReading, BookStatusFinished:
		return s
	}
	return BookStatusWant
}

func pick(v string, allowed []string) string {
	for _, a := range allowed {
		if a == v {
			return v
		}
	}
	return allowed[0]
}

// roundPct keeps 4 decimals so both devices serialize identical bytes.
func roundPct(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 1 {
		v = 1
	}
	return math.Round(v*10000) / 10000
}

func normalizeBook(b *Book) {
	b.Format = strings.ToLower(strings.TrimSpace(b.Format))
	if b.Format != BookFormatPDF {
		b.Format = BookFormatEPUB
	}
	b.Title = clipRunes(b.Title, bookTitleMax)
	b.Author = clipRunes(b.Author, bookTitleMax)
	b.Publisher = clipRunes(b.Publisher, bookTitleMax)
	b.Language = clipRunes(b.Language, 32)
	b.FileName = clipRunes(b.FileName, 255)
	if len(b.Cover) > bookCoverMax || (b.Cover != "" && !strings.HasPrefix(b.Cover, "data:image/")) {
		b.Cover = ""
	}
	b.Status = validBookStatus(b.Status)
	b.Tags = normalizeBookTags(b.Tags)
	if b.Rating < 0 || b.Rating > 5 {
		b.Rating = 0
	}
	if b.Pages < 0 {
		b.Pages = 0
	}
	if b.Title == "" {
		b.Title = strings.TrimSuffix(strings.TrimSuffix(b.FileName, ".epub"), ".pdf")
	}
	if b.Title == "" {
		b.Title = "未命名书籍"
	}
	b.AddedAt = b.AddedAt.UTC().Truncate(time.Second)
	if b.FinishedAt != nil {
		if b.FinishedAt.IsZero() {
			b.FinishedAt = nil
		} else {
			t := b.FinishedAt.UTC().Truncate(time.Second)
			b.FinishedAt = &t
		}
	}
}

func normalizeAnnotation(a *BookAnnotation) error {
	a.Kind = pick(a.Kind, []string{BookAnnHighlight, BookAnnBookmark})
	a.Style = pick(a.Style, BookStyles)
	a.Color = pick(a.Color, BookColors)
	if len(a.Locator) > bookLocatorMax {
		return bookInvalid("位置信息过长")
	}
	a.Pos = roundPct(a.Pos)
	a.Exact = clipRunes(a.Exact, bookExactMax)
	if len([]rune(a.Prefix)) > bookContextMax {
		a.Prefix = lastRunes(a.Prefix, bookContextMax)
	}
	if len([]rune(a.Suffix)) > bookContextMax {
		a.Suffix = string([]rune(a.Suffix)[:bookContextMax])
	}
	if len([]rune(a.Note)) > bookNoteMax {
		return bookInvalid("笔记过长")
	}
	a.Note = strings.TrimRight(a.Note, " \n\t")
	a.Chapter = clipRunes(a.Chapter, bookChapterMax)
	a.PageLabel = clipRunes(a.PageLabel, 32)
	if a.Kind == BookAnnHighlight && a.Exact == "" && a.Locator == "" {
		return bookInvalid("划线缺少文字或位置")
	}
	if a.Kind == BookAnnBookmark && a.Locator == "" {
		return bookInvalid("书签缺少位置")
	}
	return nil
}

// ---------------------------------------------------------------- books

const bookCols = `id, file_sha256, format, file_name, size, title, author, language, publisher, pages, cover, status, tags, rating, origin_device, added_at, finished_at, updated_at`

func scanBook(r rowScanner) (Book, error) {
	var b Book
	var tags string
	var fin sql.NullTime
	err := r.Scan(&b.ID, &b.FileSHA256, &b.Format, &b.FileName, &b.Size, &b.Title, &b.Author, &b.Language, &b.Publisher,
		&b.Pages, &b.Cover, &b.Status, &tags, &b.Rating, &b.OriginDevice, &b.AddedAt, &fin, &b.UpdatedAt)
	if err != nil {
		return b, err
	}
	_ = json.Unmarshal([]byte(tags), &b.Tags)
	if b.Tags == nil {
		b.Tags = []string{}
	}
	if fin.Valid {
		t := fin.Time.UTC()
		b.FinishedAt = &t
	}
	b.AddedAt = b.AddedAt.UTC()
	b.UpdatedAt = b.UpdatedAt.UTC()
	return b, nil
}

func (s *Store) writeBook(b Book) error {
	tags, _ := json.Marshal(b.Tags)
	var fin any
	if b.FinishedAt != nil {
		fin = b.FinishedAt.UTC()
	}
	_, err := s.db.Exec(`INSERT INTO books (`+bookCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET file_sha256=excluded.file_sha256, format=excluded.format, file_name=excluded.file_name,
			size=excluded.size, title=excluded.title, author=excluded.author, language=excluded.language, publisher=excluded.publisher,
			pages=excluded.pages, cover=excluded.cover, status=excluded.status, tags=excluded.tags, rating=excluded.rating,
			origin_device=excluded.origin_device, added_at=excluded.added_at, finished_at=excluded.finished_at, updated_at=excluded.updated_at`,
		b.ID, b.FileSHA256, b.Format, b.FileName, b.Size, b.Title, b.Author, b.Language, b.Publisher, b.Pages, b.Cover,
		b.Status, string(tags), b.Rating, b.OriginDevice, b.AddedAt.UTC(), fin, b.UpdatedAt.UTC())
	return err
}

func (s *Store) getBookRaw(id string) (*Book, error) {
	b, err := scanBook(s.db.QueryRow(`SELECT `+bookCols+` FROM books WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// GetBook returns one book with its local file state, every device's progress and annotation counts.
func (s *Store) GetBook(id string) (*Book, error) {
	b, err := s.getBookRaw(id)
	if err != nil {
		return nil, err
	}
	s.fillBooks([]*Book{b})
	return b, nil
}

// BookFilter narrows ListBooks.
type BookFilter struct {
	Status string
	Query  string
	Tag    string
}

// ListBooks returns shelf entries, most recently read / added first.
func (s *Store) ListBooks(f BookFilter) ([]Book, error) {
	where, args := []string{"1=1"}, []any{}
	if f.Status != "" {
		where = append(where, "status=?")
		args = append(args, f.Status)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		where = append(where, "(title LIKE ? OR author LIKE ? OR file_name LIKE ?)")
		like := "%" + q + "%"
		args = append(args, like, like, like)
	}
	rows, err := s.db.Query(`SELECT `+bookCols+` FROM books WHERE `+strings.Join(where, " AND ")+` ORDER BY added_at DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Book
	for rows.Next() {
		b, err := scanBook(rows)
		if err != nil {
			return nil, err
		}
		if f.Tag != "" && !containsStr(b.Tags, f.Tag) {
			continue
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ptrs := make([]*Book, len(out))
	for i := range out {
		ptrs[i] = &out[i]
	}
	s.fillBooks(ptrs)
	// Most recently opened first (any device), then newest added.
	last := func(b Book) time.Time {
		t := b.AddedAt
		for _, p := range b.Progress {
			if p.UpdatedAt.After(t) {
				t = p.UpdatedAt
			}
		}
		return t
	}
	sort.SliceStable(out, func(i, j int) bool { return last(out[i]).After(last(out[j])) })
	return out, nil
}

func containsStr(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func (s *Store) fillBooks(books []*Book) {
	if len(books) == 0 {
		return
	}
	files := map[string]*BookFile{}
	if fs, err := s.ListBookFiles(); err == nil {
		for i := range fs {
			files[fs[i].SHA256] = &fs[i]
		}
	}
	progress := map[string][]BookProgress{}
	if rows, err := s.db.Query(`SELECT id, book_id, device_id, device_name, locator, percent, chapter, updated_at FROM book_progress ORDER BY updated_at DESC`); err == nil {
		for rows.Next() {
			var p BookProgress
			if rows.Scan(&p.ID, &p.BookID, &p.DeviceID, &p.DeviceName, &p.Locator, &p.Percent, &p.Chapter, &p.UpdatedAt) == nil {
				p.UpdatedAt = p.UpdatedAt.UTC()
				progress[p.BookID] = append(progress[p.BookID], p)
			}
		}
		rows.Close()
	}
	counts := map[string]*BookCounts{}
	if rows, err := s.db.Query(`SELECT book_id, kind, note != '' FROM book_annotations`); err == nil {
		for rows.Next() {
			var id, kind string
			var hasNote bool
			if rows.Scan(&id, &kind, &hasNote) == nil {
				c := counts[id]
				if c == nil {
					c = &BookCounts{}
					counts[id] = c
				}
				switch {
				case kind == BookAnnBookmark:
					c.Bookmarks++
				case hasNote:
					c.Notes++
					c.Highlights++
				default:
					c.Highlights++
				}
			}
		}
		rows.Close()
	}
	for _, b := range books {
		if f := files[b.FileSHA256]; f != nil {
			b.File = f
		} else {
			b.File = &BookFile{SHA256: b.FileSHA256}
		}
		b.Progress = progress[b.ID]
		if c := counts[b.ID]; c != nil {
			b.Counts = c
		} else {
			b.Counts = &BookCounts{}
		}
	}
}

// ImportBook adds a book for a file this device now has (or returns the existing book for the same
// file). created reports whether a new shelf entry was made.
func (s *Store) ImportBook(b Book) (*Book, bool, error) {
	if !sha256Re.MatchString(b.FileSHA256) {
		return nil, false, bookInvalid("无效的文件哈希")
	}
	b.ID = BookIDForSHA(b.FileSHA256)
	if cur, err := s.GetBook(b.ID); err == nil {
		return cur, false, nil
	}
	now := time.Now().UTC()
	if b.AddedAt.IsZero() {
		b.AddedAt = now
	}
	b.UpdatedAt = now
	if b.Status == "" {
		b.Status = BookStatusWant
	}
	normalizeBook(&b)
	if err := s.writeBook(b); err != nil {
		return nil, false, err
	}
	s.RecordSyncChange(SyncModBooks, "book", b.ID, false)
	out, err := s.GetBook(b.ID)
	return out, true, err
}

// BookPatch is a partial update; nil fields are left alone.
type BookPatch struct {
	Title     *string   `json:"title"`
	Author    *string   `json:"author"`
	Language  *string   `json:"language"`
	Publisher *string   `json:"publisher"`
	Pages     *int      `json:"pages"`
	Cover     *string   `json:"cover"`
	Status    *string   `json:"status"`
	Tags      *[]string `json:"tags"`
	Rating    *int      `json:"rating"`
}

// UpdateBook applies a patch; a no-op patch writes nothing (keeps sync quiet).
func (s *Store) UpdateBook(id string, p BookPatch) (*Book, error) {
	cur, err := s.getBookRaw(id)
	if err != nil {
		return nil, err
	}
	next := *cur
	set := func(dst *string, v *string) {
		if v != nil {
			*dst = strings.TrimSpace(*v)
		}
	}
	set(&next.Title, p.Title)
	set(&next.Author, p.Author)
	set(&next.Language, p.Language)
	set(&next.Publisher, p.Publisher)
	if p.Cover != nil {
		next.Cover = *p.Cover
		if len(next.Cover) > bookCoverMax {
			return nil, bookInvalid("封面图片过大")
		}
	}
	if p.Pages != nil {
		next.Pages = *p.Pages
	}
	if p.Tags != nil {
		next.Tags = *p.Tags
	}
	if p.Rating != nil {
		next.Rating = *p.Rating
	}
	if p.Status != nil {
		next.Status = validBookStatus(*p.Status)
		if next.Status == BookStatusFinished && cur.Status != BookStatusFinished {
			t := time.Now().UTC()
			next.FinishedAt = &t
		} else if next.Status != BookStatusFinished {
			next.FinishedAt = nil
		}
	}
	normalizeBook(&next)
	a, _ := json.Marshal(BookSyncFrom(*cur))
	b, _ := json.Marshal(BookSyncFrom(next))
	if string(a) == string(b) {
		return s.GetBook(id)
	}
	next.UpdatedAt = time.Now().UTC()
	if err := s.writeBook(next); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModBooks, "book", id, false)
	return s.GetBook(id)
}

// DeleteBook removes a book with its annotations and progress (reading stats are kept so totals and
// streaks stay intact). The local file is left for the module's cleanup.
func (s *Store) DeleteBook(id string) error {
	if _, err := s.getBookRaw(id); err != nil {
		return err
	}
	for _, q := range []struct{ table, etype string }{{"book_annotations", "annotation"}, {"book_progress", "progress"}} {
		rows, err := s.db.Query(`SELECT id FROM `+q.table+` WHERE book_id=?`, id)
		if err != nil {
			return err
		}
		var ids []string
		for rows.Next() {
			var x string
			if rows.Scan(&x) == nil {
				ids = append(ids, x)
			}
		}
		rows.Close()
		if _, err := s.db.Exec(`DELETE FROM `+q.table+` WHERE book_id=?`, id); err != nil {
			return err
		}
		for _, x := range ids {
			s.RecordSyncChange(SyncModBooks, q.etype, x, true)
		}
	}
	_ = s.DeleteReadingChat(BookChatSubject(id))
	if _, err := s.db.Exec(`DELETE FROM books WHERE id=?`, id); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModBooks, "book", id, true)
	return nil
}

// ---------------------------------------------------------------- local files

// RegisterBookFile records that this device has (or indexes in place) a file.
func (s *Store) RegisterBookFile(sha, source, localPath string) error {
	_, err := s.db.Exec(`INSERT INTO book_files (sha256, local, remote, local_path, source, updated_at) VALUES (?, 1, 0, ?, ?, ?)
		ON CONFLICT(sha256) DO UPDATE SET local=1,
			local_path=CASE WHEN excluded.local_path != '' THEN excluded.local_path ELSE book_files.local_path END,
			source=CASE WHEN book_files.source='' THEN excluded.source ELSE book_files.source END,
			updated_at=excluded.updated_at`, sha, localPath, source, time.Now().UTC())
	return err
}

// SetBookFileState updates the local / remote flags (nil = unchanged); creates the row if needed.
func (s *Store) SetBookFileState(sha string, local, remote *bool) error {
	_, _ = s.db.Exec(`INSERT OR IGNORE INTO book_files (sha256, updated_at) VALUES (?, ?)`, sha, time.Now().UTC())
	if local != nil {
		if _, err := s.db.Exec(`UPDATE book_files SET local=?, updated_at=? WHERE sha256=?`, boolToInt(*local), time.Now().UTC(), sha); err != nil {
			return err
		}
	}
	if remote != nil {
		if _, err := s.db.Exec(`UPDATE book_files SET remote=?, updated_at=? WHERE sha256=?`, boolToInt(*remote), time.Now().UTC(), sha); err != nil {
			return err
		}
	}
	return nil
}

// ClearBookFilePath forgets an in-place path (the watched file disappeared).
func (s *Store) ClearBookFilePath(sha string) error {
	_, err := s.db.Exec(`UPDATE book_files SET local_path='', local=0, updated_at=? WHERE sha256=?`, time.Now().UTC(), sha)
	return err
}

// GetBookFile returns the machine-local file row.
func (s *Store) GetBookFile(sha string) (*BookFile, error) {
	var f BookFile
	err := s.db.QueryRow(`SELECT sha256, local, remote, local_path, source FROM book_files WHERE sha256=?`, sha).
		Scan(&f.SHA256, &f.Local, &f.Remote, &f.LocalPath, &f.Source)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &f, err
}

// ListBookFiles returns every machine-local file row.
func (s *Store) ListBookFiles() ([]BookFile, error) {
	rows, err := s.db.Query(`SELECT sha256, local, remote, local_path, source FROM book_files`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BookFile
	for rows.Next() {
		var f BookFile
		if err := rows.Scan(&f.SHA256, &f.Local, &f.Remote, &f.LocalPath, &f.Source); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// DeleteBookFileRow forgets a file no book references any more.
func (s *Store) DeleteBookFileRow(sha string) error {
	_, err := s.db.Exec(`DELETE FROM book_files WHERE sha256=?`, sha)
	return err
}

// ReferencedBookFiles is the set of file hashes the shelf references.
func (s *Store) ReferencedBookFiles() map[string]bool {
	out := map[string]bool{}
	rows, err := s.db.Query(`SELECT file_sha256 FROM books`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var sha string
		if rows.Scan(&sha) == nil && sha != "" {
			out[sha] = true
		}
	}
	return out
}

// ---------------------------------------------------------------- progress

// SaveBookProgress stores this device's position (one row per device) and moves a 想读 book to 在读.
func (s *Store) SaveBookProgress(bookID, deviceID, deviceName, locator string, percent float64, chapter string) (*BookProgress, error) {
	if _, err := s.getBookRaw(bookID); err != nil {
		return nil, err
	}
	deviceID = clipRunes(deviceID, bookDeviceIDMax)
	if deviceID == "" {
		return nil, bookInvalid("缺少设备标识")
	}
	if len(locator) > bookLocatorMax {
		return nil, bookInvalid("位置信息过长")
	}
	p := BookProgress{
		ID: BookProgressID(bookID, deviceID), BookID: bookID, DeviceID: deviceID, DeviceName: clipRunes(deviceName, 64),
		Locator: locator, Percent: roundPct(percent), Chapter: clipRunes(chapter, bookChapterMax), UpdatedAt: time.Now().UTC().Truncate(time.Second),
	}
	var curLoc, curChapter string
	var curPct float64
	err := s.db.QueryRow(`SELECT locator, percent, chapter FROM book_progress WHERE id=?`, p.ID).Scan(&curLoc, &curPct, &curChapter)
	if err == nil && curLoc == p.Locator && curPct == p.Percent && curChapter == p.Chapter {
		return &p, nil
	}
	if err := s.writeBookProgress(p); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModBooks, "progress", p.ID, false)
	if b, err := s.getBookRaw(bookID); err == nil && b.Status == BookStatusWant {
		st := BookStatusReading
		_, _ = s.UpdateBook(bookID, BookPatch{Status: &st})
	}
	return &p, nil
}

func (s *Store) writeBookProgress(p BookProgress) error {
	_, err := s.db.Exec(`INSERT INTO book_progress (id, book_id, device_id, device_name, locator, percent, chapter, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET book_id=excluded.book_id, device_id=excluded.device_id, device_name=excluded.device_name,
			locator=excluded.locator, percent=excluded.percent, chapter=excluded.chapter, updated_at=excluded.updated_at`,
		p.ID, p.BookID, p.DeviceID, p.DeviceName, p.Locator, p.Percent, p.Chapter, p.UpdatedAt.UTC())
	return err
}

// ---------------------------------------------------------------- annotations

const annCols = `id, book_id, kind, style, color, locator, pos, exact, prefix, suffix, note, chapter, page_label, created_at, updated_at`

func scanAnnotation(r rowScanner) (BookAnnotation, error) {
	var a BookAnnotation
	err := r.Scan(&a.ID, &a.BookID, &a.Kind, &a.Style, &a.Color, &a.Locator, &a.Pos, &a.Exact, &a.Prefix, &a.Suffix,
		&a.Note, &a.Chapter, &a.PageLabel, &a.CreatedAt, &a.UpdatedAt)
	a.CreatedAt = a.CreatedAt.UTC()
	a.UpdatedAt = a.UpdatedAt.UTC()
	return a, err
}

func (s *Store) writeAnnotation(a BookAnnotation) error {
	_, err := s.db.Exec(`INSERT INTO book_annotations (`+annCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET book_id=excluded.book_id, kind=excluded.kind, style=excluded.style, color=excluded.color,
			locator=excluded.locator, pos=excluded.pos, exact=excluded.exact, prefix=excluded.prefix, suffix=excluded.suffix,
			note=excluded.note, chapter=excluded.chapter, page_label=excluded.page_label, created_at=excluded.created_at,
			updated_at=excluded.updated_at`,
		a.ID, a.BookID, a.Kind, a.Style, a.Color, a.Locator, a.Pos, a.Exact, a.Prefix, a.Suffix, a.Note, a.Chapter, a.PageLabel,
		a.CreatedAt.UTC(), a.UpdatedAt.UTC())
	return err
}

// GetBookAnnotation returns one annotation.
func (s *Store) GetBookAnnotation(id string) (*BookAnnotation, error) {
	a, err := scanAnnotation(s.db.QueryRow(`SELECT `+annCols+` FROM book_annotations WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// ListBookAnnotations returns a book's annotations in reading order.
func (s *Store) ListBookAnnotations(bookID string) ([]BookAnnotation, error) {
	rows, err := s.db.Query(`SELECT `+annCols+` FROM book_annotations WHERE book_id=? ORDER BY pos, created_at`, bookID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BookAnnotation{}
	for rows.Next() {
		a, err := scanAnnotation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// CreateBookAnnotation adds a highlight or bookmark. The book must exist when created locally.
func (s *Store) CreateBookAnnotation(a BookAnnotation) (*BookAnnotation, error) {
	if _, err := s.getBookRaw(a.BookID); err != nil {
		return nil, err
	}
	if err := normalizeAnnotation(&a); err != nil {
		return nil, err
	}
	if a.ID == "" {
		a.ID = uuid.NewString()
	} else if _, err := uuid.Parse(a.ID); err != nil {
		return nil, bookInvalid("无效的标注 ID")
	}
	now := time.Now().UTC().Truncate(time.Second)
	a.CreatedAt, a.UpdatedAt = now, now
	if err := s.writeAnnotation(a); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModBooks, "annotation", a.ID, false)
	return &a, nil
}

// BookAnnotationPatch edits an annotation's color, style or note.
type BookAnnotationPatch struct {
	Color *string `json:"color"`
	Style *string `json:"style"`
	Note  *string `json:"note"`
}

// UpdateBookAnnotation applies a patch.
func (s *Store) UpdateBookAnnotation(id string, p BookAnnotationPatch) (*BookAnnotation, error) {
	cur, err := s.GetBookAnnotation(id)
	if err != nil {
		return nil, err
	}
	next := *cur
	if p.Color != nil {
		next.Color = *p.Color
	}
	if p.Style != nil {
		next.Style = *p.Style
	}
	if p.Note != nil {
		next.Note = *p.Note
	}
	if err := normalizeAnnotation(&next); err != nil {
		return nil, err
	}
	if next.Color == cur.Color && next.Style == cur.Style && next.Note == cur.Note {
		return cur, nil
	}
	next.UpdatedAt = time.Now().UTC().Truncate(time.Second)
	if err := s.writeAnnotation(next); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModBooks, "annotation", id, false)
	return &next, nil
}

// DeleteBookAnnotation removes an annotation.
func (s *Store) DeleteBookAnnotation(id string) error {
	res, err := s.db.Exec(`DELETE FROM book_annotations WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.RecordSyncChange(SyncModBooks, "annotation", id, true)
	return nil
}

// ---------------------------------------------------------------- reading stats

// AddBookReading adds reading time / turned pages to this device's row for date (YYYY-MM-DD).
func (s *Store) AddBookReading(date, deviceID, bookID string, seconds, pages int) error {
	if _, err := time.Parse("2006-01-02", date); err != nil {
		return bookInvalid("日期格式错误")
	}
	if deviceID == "" || bookID == "" {
		return bookInvalid("缺少设备或书籍")
	}
	if seconds < 0 || seconds > 3600 || pages < 0 || pages > 2000 {
		return bookInvalid("阅读计时超出范围")
	}
	if seconds == 0 && pages == 0 {
		return nil
	}
	id := BookReadingDayID(date, deviceID, bookID)
	_, err := s.db.Exec(`INSERT INTO book_reading_days (id, date, device_id, book_id, seconds, pages, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET seconds=book_reading_days.seconds+excluded.seconds, pages=book_reading_days.pages+excluded.pages, updated_at=excluded.updated_at`,
		id, date, deviceID, bookID, seconds, pages, time.Now().UTC())
	if err != nil {
		return err
	}
	s.RecordSyncChange(SyncModBooks, "day", id, false)
	return nil
}

// BookDayTotal is the all-device reading total of one date.
type BookDayTotal struct {
	Date    string   `json:"date"`
	Seconds int      `json:"seconds"`
	Pages   int      `json:"pages"`
	Books   []string `json:"books"`
}

// ListBookReadingTotals returns per-date totals (all devices, all books) from since (inclusive).
func (s *Store) ListBookReadingTotals(since string) ([]BookDayTotal, error) {
	rows, err := s.db.Query(`SELECT date, book_id, SUM(seconds), SUM(pages) FROM book_reading_days WHERE date >= ? GROUP BY date, book_id ORDER BY date`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	idx := map[string]int{}
	var out []BookDayTotal
	for rows.Next() {
		var date, book string
		var sec, pages int
		if err := rows.Scan(&date, &book, &sec, &pages); err != nil {
			return nil, err
		}
		i, ok := idx[date]
		if !ok {
			i = len(out)
			idx[date] = i
			out = append(out, BookDayTotal{Date: date, Books: []string{}})
		}
		out[i].Seconds += sec
		out[i].Pages += pages
		out[i].Books = append(out[i].Books, book)
	}
	return out, rows.Err()
}

// BookReadingSeconds returns a book's all-device total reading time.
func (s *Store) BookReadingSeconds(bookID string) int {
	var n sql.NullInt64
	_ = s.db.QueryRow(`SELECT SUM(seconds) FROM book_reading_days WHERE book_id=?`, bookID).Scan(&n)
	return int(n.Int64)
}

// ---------------------------------------------------------------- sync payloads

// BookSync is the portable book payload (no local file state).
type BookSync struct {
	FileSHA256   string     `json:"file_sha256"`
	Format       string     `json:"format"`
	FileName     string     `json:"file_name"`
	Size         int64      `json:"size"`
	Title        string     `json:"title"`
	Author       string     `json:"author"`
	Language     string     `json:"language"`
	Publisher    string     `json:"publisher"`
	Pages        int        `json:"pages"`
	Cover        string     `json:"cover"`
	Status       string     `json:"status"`
	Tags         []string   `json:"tags"`
	Rating       int        `json:"rating"`
	OriginDevice string     `json:"origin_device"`
	AddedAt      time.Time  `json:"added_at"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
}

// BookSyncFrom converts a book to its canonical payload.
func BookSyncFrom(b Book) BookSync {
	normalizeBook(&b)
	return BookSync{
		FileSHA256: b.FileSHA256, Format: b.Format, FileName: b.FileName, Size: b.Size, Title: b.Title, Author: b.Author,
		Language: b.Language, Publisher: b.Publisher, Pages: b.Pages, Cover: b.Cover, Status: b.Status, Tags: b.Tags,
		Rating: b.Rating, OriginDevice: b.OriginDevice, AddedAt: b.AddedAt, FinishedAt: b.FinishedAt,
	}
}

func (p BookSync) toBook(id string) Book {
	b := Book{
		ID: id, FileSHA256: p.FileSHA256, Format: p.Format, FileName: p.FileName, Size: p.Size, Title: p.Title, Author: p.Author,
		Language: p.Language, Publisher: p.Publisher, Pages: p.Pages, Cover: p.Cover, Status: p.Status, Tags: p.Tags,
		Rating: p.Rating, OriginDevice: p.OriginDevice, AddedAt: p.AddedAt, FinishedAt: p.FinishedAt, UpdatedAt: time.Now().UTC(),
	}
	normalizeBook(&b)
	return b
}

// BookAnnotationSync is the portable annotation payload.
type BookAnnotationSync struct {
	BookID    string    `json:"book_id"`
	Kind      string    `json:"kind"`
	Style     string    `json:"style"`
	Color     string    `json:"color"`
	Locator   string    `json:"locator"`
	Pos       float64   `json:"pos"`
	Exact     string    `json:"exact"`
	Prefix    string    `json:"prefix"`
	Suffix    string    `json:"suffix"`
	Note      string    `json:"note"`
	Chapter   string    `json:"chapter"`
	PageLabel string    `json:"page_label"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// BookAnnotationSyncFrom converts an annotation to its canonical payload.
func BookAnnotationSyncFrom(a BookAnnotation) BookAnnotationSync {
	_ = normalizeAnnotation(&a)
	return BookAnnotationSync{
		BookID: a.BookID, Kind: a.Kind, Style: a.Style, Color: a.Color, Locator: a.Locator, Pos: a.Pos, Exact: a.Exact,
		Prefix: a.Prefix, Suffix: a.Suffix, Note: a.Note, Chapter: a.Chapter, PageLabel: a.PageLabel,
		CreatedAt: a.CreatedAt.UTC().Truncate(time.Second), UpdatedAt: a.UpdatedAt.UTC().Truncate(time.Second),
	}
}

// BookProgressSync is the portable progress payload.
type BookProgressSync struct {
	BookID     string    `json:"book_id"`
	DeviceID   string    `json:"device_id"`
	DeviceName string    `json:"device_name"`
	Locator    string    `json:"locator"`
	Percent    float64   `json:"percent"`
	Chapter    string    `json:"chapter"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// BookReadingDaySync is the portable stats payload.
type BookReadingDaySync struct {
	Date     string `json:"date"`
	DeviceID string `json:"device_id"`
	BookID   string `json:"book_id"`
	Seconds  int    `json:"seconds"`
	Pages    int    `json:"pages"`
}

// ListBooksForSync returns every book payload keyed by ID (and the ID order).
func (s *Store) ListBooksForSync() (map[string]BookSync, []string, error) {
	rows, err := s.db.Query(`SELECT ` + bookCols + ` FROM books ORDER BY id`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	out := map[string]BookSync{}
	var order []string
	for rows.Next() {
		b, err := scanBook(rows)
		if err != nil {
			return nil, nil, err
		}
		out[b.ID] = BookSyncFrom(b)
		order = append(order, b.ID)
	}
	return out, order, rows.Err()
}

// GetBookForSync returns one book payload.
func (s *Store) GetBookForSync(id string) (*BookSync, error) {
	b, err := s.getBookRaw(id)
	if err != nil {
		return nil, err
	}
	p := BookSyncFrom(*b)
	return &p, nil
}

// SyncUpsertBook writes a book from sync / restore (no outbox).
func (s *Store) SyncUpsertBook(id string, p BookSync) error {
	return s.writeBook(p.toBook(id))
}

// SyncDeleteBook removes a book and its children from sync (no outbox; stats are kept).
func (s *Store) SyncDeleteBook(id string) error {
	_, _ = s.db.Exec(`DELETE FROM book_annotations WHERE book_id=?`, id)
	_, _ = s.db.Exec(`DELETE FROM book_progress WHERE book_id=?`, id)
	_ = s.DeleteReadingChat(BookChatSubject(id))
	_, err := s.db.Exec(`DELETE FROM books WHERE id=?`, id)
	return err
}

// ListBookAnnotationsForSync returns every annotation payload keyed by ID (and the ID order).
func (s *Store) ListBookAnnotationsForSync() (map[string]BookAnnotationSync, []string, error) {
	rows, err := s.db.Query(`SELECT ` + annCols + ` FROM book_annotations ORDER BY id`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	out := map[string]BookAnnotationSync{}
	var order []string
	for rows.Next() {
		a, err := scanAnnotation(rows)
		if err != nil {
			return nil, nil, err
		}
		out[a.ID] = BookAnnotationSyncFrom(a)
		order = append(order, a.ID)
	}
	return out, order, rows.Err()
}

// GetBookAnnotationForSync returns one annotation payload.
func (s *Store) GetBookAnnotationForSync(id string) (*BookAnnotationSync, error) {
	a, err := s.GetBookAnnotation(id)
	if err != nil {
		return nil, err
	}
	p := BookAnnotationSyncFrom(*a)
	return &p, nil
}

// SyncUpsertBookAnnotation writes an annotation from sync / restore (no outbox). The book may not be
// here yet (weak reference): the row is kept and shows up once the book arrives.
func (s *Store) SyncUpsertBookAnnotation(id string, p BookAnnotationSync) error {
	a := BookAnnotation{
		ID: id, BookID: p.BookID, Kind: p.Kind, Style: p.Style, Color: p.Color, Locator: p.Locator, Pos: p.Pos,
		Exact: p.Exact, Prefix: p.Prefix, Suffix: p.Suffix, Note: p.Note, Chapter: p.Chapter, PageLabel: p.PageLabel,
		CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
	_ = normalizeAnnotation(&a)
	return s.writeAnnotation(a)
}

// SyncDeleteBookAnnotation removes an annotation from sync (no outbox).
func (s *Store) SyncDeleteBookAnnotation(id string) error {
	_, err := s.db.Exec(`DELETE FROM book_annotations WHERE id=?`, id)
	return err
}

func progressSyncFrom(p BookProgress) BookProgressSync {
	return BookProgressSync{
		BookID: p.BookID, DeviceID: p.DeviceID, DeviceName: p.DeviceName, Locator: p.Locator,
		Percent: roundPct(p.Percent), Chapter: p.Chapter, UpdatedAt: p.UpdatedAt.UTC().Truncate(time.Second),
	}
}

// ListBookProgressForSync returns every progress payload keyed by ID (and the ID order).
func (s *Store) ListBookProgressForSync() (map[string]BookProgressSync, []string, error) {
	rows, err := s.db.Query(`SELECT id, book_id, device_id, device_name, locator, percent, chapter, updated_at FROM book_progress ORDER BY id`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	out := map[string]BookProgressSync{}
	var order []string
	for rows.Next() {
		var p BookProgress
		if err := rows.Scan(&p.ID, &p.BookID, &p.DeviceID, &p.DeviceName, &p.Locator, &p.Percent, &p.Chapter, &p.UpdatedAt); err != nil {
			return nil, nil, err
		}
		out[p.ID] = progressSyncFrom(p)
		order = append(order, p.ID)
	}
	return out, order, rows.Err()
}

// GetBookProgressForSync returns one progress payload.
func (s *Store) GetBookProgressForSync(id string) (*BookProgressSync, error) {
	var p BookProgress
	err := s.db.QueryRow(`SELECT id, book_id, device_id, device_name, locator, percent, chapter, updated_at FROM book_progress WHERE id=?`, id).
		Scan(&p.ID, &p.BookID, &p.DeviceID, &p.DeviceName, &p.Locator, &p.Percent, &p.Chapter, &p.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	out := progressSyncFrom(p)
	return &out, nil
}

// SyncUpsertBookProgress writes a progress row from sync / restore (no outbox).
func (s *Store) SyncUpsertBookProgress(id string, p BookProgressSync) error {
	return s.writeBookProgress(BookProgress{
		ID: id, BookID: p.BookID, DeviceID: p.DeviceID, DeviceName: p.DeviceName, Locator: p.Locator,
		Percent: roundPct(p.Percent), Chapter: p.Chapter, UpdatedAt: p.UpdatedAt,
	})
}

// SyncDeleteBookProgress removes a progress row from sync (no outbox).
func (s *Store) SyncDeleteBookProgress(id string) error {
	_, err := s.db.Exec(`DELETE FROM book_progress WHERE id=?`, id)
	return err
}

// ListBookReadingDaysForSync returns every stats payload keyed by ID (and the ID order).
func (s *Store) ListBookReadingDaysForSync() (map[string]BookReadingDaySync, []string, error) {
	rows, err := s.db.Query(`SELECT id, date, device_id, book_id, seconds, pages FROM book_reading_days ORDER BY id`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	out := map[string]BookReadingDaySync{}
	var order []string
	for rows.Next() {
		var id string
		var p BookReadingDaySync
		if err := rows.Scan(&id, &p.Date, &p.DeviceID, &p.BookID, &p.Seconds, &p.Pages); err != nil {
			return nil, nil, err
		}
		out[id] = p
		order = append(order, id)
	}
	return out, order, rows.Err()
}

// GetBookReadingDayForSync returns one stats payload.
func (s *Store) GetBookReadingDayForSync(id string) (*BookReadingDaySync, error) {
	var p BookReadingDaySync
	err := s.db.QueryRow(`SELECT date, device_id, book_id, seconds, pages FROM book_reading_days WHERE id=?`, id).
		Scan(&p.Date, &p.DeviceID, &p.BookID, &p.Seconds, &p.Pages)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// SyncUpsertBookReadingDay writes a stats row from sync / restore (no outbox).
func (s *Store) SyncUpsertBookReadingDay(id string, p BookReadingDaySync) error {
	_, err := s.db.Exec(`INSERT INTO book_reading_days (id, date, device_id, book_id, seconds, pages, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET date=excluded.date, device_id=excluded.device_id, book_id=excluded.book_id,
			seconds=excluded.seconds, pages=excluded.pages, updated_at=excluded.updated_at`,
		id, p.Date, p.DeviceID, p.BookID, p.Seconds, p.Pages, time.Now().UTC())
	return err
}

// SyncDeleteBookReadingDay removes a stats row from sync (no outbox).
func (s *Store) SyncDeleteBookReadingDay(id string) error {
	_, err := s.db.Exec(`DELETE FROM book_reading_days WHERE id=?`, id)
	return err
}
