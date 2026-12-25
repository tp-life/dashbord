package assets

import (
	"database/sql"
	"errors"
	"strings"
	"unicode"

	"github.com/tp-life/workbench/crypto"
	wbstore "github.com/tp-life/workbench/store"
)

// SyncModAssets is the canonical sync module ID for assets.
const SyncModAssets = "assets"

// TypeAssetsChanged is the live event type emitted when assets change.
const TypeAssetsChanged = "assets.changed"

// ErrNotFound is returned when a requested asset entity does not exist.
var ErrNotFound = errors.New("not found")

type rowScanner interface {
	Scan(dest ...any) error
}

// Store owns the assets module's SQLite persistence over the host kernel's *wbstore.Store.
type Store struct {
	wb *wbstore.Store
}

// NewStore creates an assets Store bound to wb.
func NewStore(wb *wbstore.Store) *Store {
	return &Store{wb: wb}
}

// Workbench returns the underlying kernel store.
func (s *Store) Workbench() *wbstore.Store { return s.wb }

func (s *Store) db() *sql.DB { return s.wb.DB() }

func (s *Store) cacheDB() *sql.DB { return s.wb.CacheDB() }

func (s *Store) cipher() *crypto.Cipher { return s.wb.Cipher() }

func (s *Store) recordSyncChange(entityType, entityID string, deleted bool) {
	_ = s.wb.RecordSyncChange(SyncModAssets, entityType, entityID, deleted)
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func likeArg(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(q) + "%"
}

func placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat("?,", n-1) + "?"
}

// normalizeTagName applies the canonical tag naming rule: trim, full-width ASCII to half-width,
// lowercase and collapsed spaces. Matches collect/notes NormalizeTagName for deterministic UUIDv5.
func normalizeTagName(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	space := true
	for _, r := range strings.TrimSpace(name) {
		switch {
		case r == '\u3000' || unicode.IsSpace(r):
			if !space {
				b.WriteByte(' ')
				space = true
			}
		case r >= 0xFF01 && r <= 0xFF5E:
			b.WriteRune(unicode.ToLower(r - 0xFEE0))
			space = false
		default:
			b.WriteRune(unicode.ToLower(r))
			space = false
		}
	}
	return strings.TrimRight(b.String(), " ")
}
