package notes

import (
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"dashbord/internal/httpx"
	"dashbord/internal/store"
)

// Cleaning up attachments nothing refers to any more.
//
// Files are never deleted right away: they move to notes-assets/.unused and stay there for
// quarantineDays. Opening one through its old address, or finding a reference to it before it
// expires, brings it back.
//
// Multi-device sync policy (AGENTS.md 1.1-3 — explicitly excluded): attachments, and therefore the
// quarantine, exist only on this machine.

const (
	quarantineDays = 30
	// Recent uploads may belong to text that has not been saved yet.
	cleanupMinAge = 24 * time.Hour
)

// assetMu keeps cleanup, restore and uploads of the same file apart.
var assetMu sync.Mutex

func (m *Module) quarantineDir() string { return filepath.Join(m.assetsDir, ".unused") }

// touchAsset marks an existing file as just uploaded; false when it does not exist.
func touchAsset(p string) bool {
	assetMu.Lock()
	defer assetMu.Unlock()
	now := time.Now()
	return os.Chtimes(p, now, now) == nil
}

// openAsset opens a stored attachment, bringing it back from the quarantine when needed.
func (m *Module) openAsset(name string) (*os.File, error) {
	f, err := os.Open(filepath.Join(m.assetsDir, name))
	if err == nil || !errors.Is(err, os.ErrNotExist) {
		return f, err
	}
	if !m.restoreAsset(name) {
		return nil, err
	}
	return os.Open(filepath.Join(m.assetsDir, name))
}

func (m *Module) readAsset(name string) ([]byte, error) {
	b, err := os.ReadFile(filepath.Join(m.assetsDir, name))
	if errors.Is(err, os.ErrNotExist) && m.restoreAsset(name) {
		return os.ReadFile(filepath.Join(m.assetsDir, name))
	}
	return b, err
}

func (m *Module) restoreAsset(name string) bool {
	assetMu.Lock()
	defer assetMu.Unlock()
	p := filepath.Join(m.assetsDir, name)
	if os.Rename(filepath.Join(m.quarantineDir(), name), p) != nil {
		return false
	}
	now := time.Now()
	_ = os.Chtimes(p, now, now)
	return true
}

// ---------------------------------------------------------------- encrypted notes

// recordSealedAssets remembers the attachment names and diagram IDs in plain for its ciphertext,
// so cleanup can tell they are in use while the note is locked.
func (m *Module) recordSealedAssets(sealed []byte, plain string) {
	if len(sealed) > 0 {
		names := store.NoteAssetNameRe.FindAllString(plain, -1)
		for _, did := range extractDiagramIDs(plain) {
			names = append(names, "diagram:"+did)
		}
		_ = m.st.RecordSealedAssets(sealed, names)
	}
}

// indexSealedNote records the attachments of a note and its revisions that can be opened with key.
func (m *Module) indexSealedNote(id string, key []byte) {
	texts, err := m.st.ListSealedNoteTexts(id)
	if err != nil {
		return
	}
	aad := noteAAD(id)
	if l, err := m.st.GetNoteLock(id); err == nil && l != nil {
		aad = lockAAD(id, l)
	}
	for _, t := range texts {
		if t.Known {
			continue
		}
		plain, err := unseal(key, t.Sealed, aad)
		if err != nil {
			plain, err = unseal(key, t.Sealed, noteAAD(id))
		}
		if err == nil {
			m.recordSealedAssets(t.Sealed, string(plain))
		}
	}
}

// ---------------------------------------------------------------- scan

type assetFile struct {
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
}

// blockedNote is an encrypted note whose attachments are unknown until it is unlocked once.
type blockedNote struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// RevisionsOnly: the note itself is known, only older revisions are not.
	RevisionsOnly bool `json:"revisions_only"`
}

type cleanupReport struct {
	Unused         []assetFile   `json:"unused"`
	UnusedBytes    int64         `json:"unused_bytes"`
	UnusedDiagrams int           `json:"unused_diagrams,omitempty"`
	Total          int           `json:"total"`
	TotalBytes     int64         `json:"total_bytes"`
	Quarantined    []assetFile   `json:"quarantined"`
	Blocked        []blockedNote `json:"blocked"`
	KeepDays       int           `json:"keep_days"`
}

func listAssets(dir string) ([]assetFile, error) {
	ents, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return []assetFile{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []assetFile{}
	for _, e := range ents {
		if !e.Type().IsRegular() || !assetNameRe.MatchString(e.Name()) {
			continue
		}
		if fi, err := e.Info(); err == nil {
			out = append(out, assetFile{Name: e.Name(), Size: fi.Size(), ModTime: fi.ModTime().UTC()})
		}
	}
	return out, nil
}

func (m *Module) blockedNotes() ([]blockedNote, error) {
	texts, err := m.st.ListSealedNoteTexts("")
	if err != nil {
		return nil, err
	}
	at := map[string]int{}
	out := []blockedNote{}
	for _, t := range texts {
		if t.Known {
			continue
		}
		i, ok := at[t.NoteID]
		if !ok {
			i = len(out)
			at[t.NoteID] = i
			out = append(out, blockedNote{ID: t.NoteID, Title: t.Title, RevisionsOnly: true})
		}
		if !t.Revision {
			out[i].Title, out[i].RevisionsOnly = t.Title, false
		}
	}
	return out, nil
}

func (m *Module) scanAssets(now time.Time) (*cleanupReport, error) {
	rep := &cleanupReport{Unused: []assetFile{}, KeepDays: quarantineDays}
	var err error
	if rep.Quarantined, err = listAssets(m.quarantineDir()); err != nil {
		return nil, err
	}
	if rep.Blocked, err = m.blockedNotes(); err != nil {
		return nil, err
	}
	// Files first: one added after this point is not considered at all.
	files, err := listAssets(m.assetsDir)
	if err != nil {
		return nil, err
	}
	used, err := m.st.UsedNoteAssets()
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		rep.Total++
		rep.TotalBytes += f.Size
		if !used[f.Name] && now.Sub(f.ModTime) >= cleanupMinAge {
			rep.Unused = append(rep.Unused, f)
			rep.UnusedBytes += f.Size
		}
	}
	sort.Slice(rep.Unused, func(i, j int) bool { return rep.Unused[i].Size > rep.Unused[j].Size })
	if orphans, err := m.st.ListOrphanNoteDiagrams(cleanupMinAge); err == nil {
		rep.UnusedDiagrams = len(orphans)
	}
	return rep, nil
}

// GET /notes/assets-cleanup: what would be cleaned up.
func (m *Module) handleCleanupScan(w http.ResponseWriter, r *http.Request) {
	rep, err := m.scanAssets(time.Now())
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, rep)
}

// POST /notes/assets-cleanup: scan again and move unused files to the quarantine.
func (m *Module) handleCleanup(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	rep, err := m.scanAssets(now)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	if len(rep.Blocked) > 0 {
		httpx.WriteErr(w, http.StatusConflict, errors.New("有加密笔记的附件尚未登记，请先解锁这些笔记再清理"))
		return
	}
	if err := os.MkdirAll(m.quarantineDir(), 0o700); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	moved, bytes := 0, int64(0)
	for _, f := range rep.Unused {
		if m.quarantine(f.Name, now) {
			moved++
			bytes += f.Size
		}
	}
	purgedDiagrams := 0
	if orphans, err := m.st.ListOrphanNoteDiagrams(cleanupMinAge); err == nil {
		for _, d := range orphans {
			if m.st.PurgeNoteDiagram(d.ID) == nil {
				purgedDiagrams++
			}
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"moved": moved, "bytes": bytes, "purged_diagrams": purgedDiagrams, "keep_days": quarantineDays})
}

func (m *Module) quarantine(name string, now time.Time) bool {
	assetMu.Lock()
	defer assetMu.Unlock()
	src := filepath.Join(m.assetsDir, name)
	// Uploaded again since the scan.
	if fi, err := os.Stat(src); err != nil || now.Sub(fi.ModTime()) < cleanupMinAge {
		return false
	}
	dst := filepath.Join(m.quarantineDir(), name)
	if os.Rename(src, dst) != nil {
		return false
	}
	_ = os.Chtimes(dst, now, now) // the retention starts now
	return true
}

// POST /notes/assets-cleanup/restore: bring every quarantined file back.
func (m *Module) handleCleanupRestore(w http.ResponseWriter, r *http.Request) {
	files, err := listAssets(m.quarantineDir())
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	n := 0
	for _, f := range files {
		if m.restoreAsset(f.Name) {
			n++
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"restored": n})
}

// expireQuarantine deletes files whose retention is over, unless something refers to them again
// (for example after restoring a backup).
func (m *Module) expireQuarantine(now time.Time) {
	_ = m.st.PruneSealedAssets()
	files, err := listAssets(m.quarantineDir())
	if err != nil || len(files) == 0 {
		return
	}
	var due []assetFile
	for _, f := range files {
		if now.Sub(f.ModTime) >= quarantineDays*24*time.Hour {
			due = append(due, f)
		}
	}
	if len(due) == 0 {
		return
	}
	if blocked, err := m.blockedNotes(); err != nil || len(blocked) > 0 {
		return // an encrypted note may still need them
	}
	used, err := m.st.UsedNoteAssets()
	if err != nil {
		log.Printf("[notes] 检查未引用附件失败: %v", err)
		return
	}
	for _, f := range due {
		if used[f.Name] {
			m.restoreAsset(f.Name)
			continue
		}
		assetMu.Lock()
		_ = os.Remove(filepath.Join(m.quarantineDir(), f.Name))
		assetMu.Unlock()
	}
}
