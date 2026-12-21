package collect

import (
	"errors"
	"strings"
	"time"

	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
)

// CollectImportItem is one bookmark of an imported file.
type CollectImportItem struct {
	Kind      string
	Title     string
	URL       string
	Note      string
	Tags      []string // names, created on demand
	CreatedAt time.Time
}

// CollectImportResult counts what an import did (or, for a dry run, would do).
type CollectImportResult struct {
	Total      int `json:"total"`
	Imported   int `json:"imported"`
	Duplicates int `json:"duplicates"` // already collected, or repeated inside the file
	Trashed    int `json:"trashed"`    // in the recycle bin: left there, the user deleted them
	Invalid    int `json:"invalid"`
}

const collectTagsPerImport = 20

// CollectImportItemID is the ID of an imported bookmark: derived from its URL, so two devices importing
// the same file offline converge on one item.
func CollectImportItemID(urlNorm string) string {
	return wbstore.SyncDeterministicUUID5("collect-import", urlNorm)
}

// ImportCollectItems adds bookmarks in one transaction and records one sync change per new item and
// tag. Links already collected are left untouched. dryRun only counts.
func (s *Store) ImportCollectItems(in []CollectImportItem, dryRun bool) (CollectImportResult, error) {
	res := CollectImportResult{Total: len(in)}
	const (
		active = iota + 1
		trashed
	)
	known := map[string]int{} // url_norm or item ID → state
	rows, err := s.db().Query(`SELECT id, kind, url_norm, file_sha256<>'', deleted_at IS NOT NULL FROM collect_items`)
	if err != nil {
		return res, err
	}
	for rows.Next() {
		var id, kind, norm string
		var isFile, del bool
		if err := rows.Scan(&id, &kind, &norm, &isFile, &del); err != nil {
			rows.Close()
			return res, err
		}
		state := active
		if del {
			state = trashed
		}
		known[id] = state
		// Excerpts and files may point at a page without being a bookmark of it.
		if norm != "" && kind != CollectKindText && !isFile && known[norm] != active {
			known[norm] = state
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, err
	}

	var items []CollectItem
	var tags [][]string
	at := map[string]int{} // url_norm → index in items
	now := time.Now().UTC()
	for _, b := range in {
		it := CollectItem{Kind: b.Kind, Title: b.Title, URL: b.URL, Note: clipCollect(b.Note, CollectNoteMaxRunes), Source: "import", CreatedAt: b.CreatedAt.UTC(), UpdatedAt: now}
		if it.Kind == "" {
			it.Kind = CollectKindLink
		}
		if it.URL == "" {
			res.Invalid++
			continue
		}
		if err := validateCollect(&it); err != nil {
			if errors.Is(err, ErrCollectInvalid) {
				res.Invalid++
				continue
			}
			return res, err
		}
		if i, ok := at[it.URLNorm]; ok {
			// The same link in several folders: one item with the tags of all of them.
			tags[i] = append(tags[i], b.Tags...)
			res.Duplicates++
			continue
		}
		it.ID = CollectImportItemID(it.URLNorm)
		if state := known[it.URLNorm]; state != 0 || known[it.ID] != 0 {
			if state == trashed || (state == 0 && known[it.ID] == trashed) {
				res.Trashed++
			} else {
				res.Duplicates++
			}
			continue
		}
		if b.CreatedAt.IsZero() {
			it.CreatedAt = now
		}
		at[it.URLNorm] = len(items)
		items = append(items, it)
		tags = append(tags, append([]string{}, b.Tags...))
	}
	res.Imported = len(items)
	if dryRun || len(items) == 0 {
		return res, nil
	}

	tx, err := s.db().Begin()
	if err != nil {
		return res, err
	}
	defer tx.Rollback()
	var newTags []string
	for i, it := range items {
		if _, err := tx.Exec(`INSERT INTO collect_items (`+collectItemCols+`) VALUES (?,?,?,?,?,'',?,?,'',?,'',0,0,?,?,NULL)`,
			it.ID, it.Kind, it.Title, it.URL, it.URLNorm, it.Note, it.Source, encodeMeta(it.Meta), it.CreatedAt, it.UpdatedAt); err != nil {
			return res, err
		}
		names := make([]string, 0, len(tags[i]))
		for _, n := range tags[i] {
			if n = clipCollect(n, collectTagNameMax); n != "" && len(names) < collectTagsPerImport {
				names = append(names, n)
			}
		}
		ids, created, err := s.ensureTagsTx(tx, names, now)
		if err != nil {
			return res, err
		}
		newTags = append(newTags, created...)
		if err := s.setItemTagsTx(tx, it.ID, ids); err != nil {
			return res, err
		}
		if _, err := tx.Exec(`INSERT INTO collect_fts (item_id, title, content, note, url, source_label, tags) VALUES (?,?,'',?,?,'',?)`,
			it.ID, it.Title, it.Note, it.URL, strings.Join(names, " ")); err != nil {
			return res, err
		}
	}
	if err := tx.Commit(); err != nil {
		return res, err
	}
	for _, id := range newTags {
		s.recordSyncChange("tag", id, false)
	}
	for _, it := range items {
		s.recordSyncChange("item", it.ID, false)
	}
	return res, nil
}
