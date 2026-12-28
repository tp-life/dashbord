package books

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// BooksAdapter syncs the 书架 (local books) module:
//   - book:       metadata + small cover + status / tags / rating. ID = UUIDv5(file sha256). Fields merge
//     independently (per-field HLC like the collect adapter) and tags merge as a set, so editing the
//     status on one device and the rating on another offline keeps both.
//   - annotation: highlight / bookmark (whole-entity LWW, conflict copy kept in the conflict center).
//   - progress:   one row per (book, device); only its own device writes it, so LWW never collides.
//   - day:        per-device daily reading counters (same single-writer property).
//
// Excluded: file content (encrypted blob channel blobs/books/<sha256>, internal/modules/books),
// book_files (machine-local presence and watched-folder paths) and books_local settings.
type BooksAdapter struct {
	st *Store
}

func NewBooksAdapter(st *Store) *BooksAdapter { return &BooksAdapter{st: st} }

func (a *BooksAdapter) Module() string { return SyncModBooks }

// bookFields are the independently merged book fields ("status" also carries finished_at).
var bookFields = []string{"file_sha256", "format", "file_name", "size", "title", "author", "language", "publisher", "pages", "cover", "status", "rating", "origin_device", "added_at"}

// bookQuietFields are filled automatically (import, first open); a concurrent difference is resolved
// by HLC without a conflict-center entry (e.g. the same file imported offline on two devices).
var bookQuietFields = map[string]bool{"file_sha256": true, "format": true, "file_name": true, "size": true, "pages": true, "cover": true, "origin_device": true, "added_at": true}

func bookFieldMap(p BookSync) map[string]json.RawMessage {
	raw, _ := json.Marshal(p)
	m := map[string]json.RawMessage{}
	_ = json.Unmarshal(raw, &m)
	return m
}

func bookFieldHashes(p BookSync) map[string]string {
	m := bookFieldMap(p)
	out := map[string]string{}
	for _, f := range bookFields {
		var v any = m[f]
		if f == "status" {
			v = []any{m["status"], m["finished_at"]}
		}
		out[f], _ = syncer.CanonicalHash(v)
	}
	return out
}

func copyBookField(dst, src map[string]json.RawMessage, f string) {
	dst[f] = src[f]
	if f == "status" {
		if v, ok := src["finished_at"]; ok {
			dst["finished_at"] = v
		} else {
			delete(dst, "finished_at")
		}
	}
}

func normalizeBookSync(p *BookSync) {
	// Round-trip through the store's canonical form (trims, clips, sorts tags, truncates times).
	b := BookSyncFrom(Book{
		FileSHA256: p.FileSHA256, Format: p.Format, FileName: p.FileName, Size: p.Size, Title: p.Title, Author: p.Author,
		Language: p.Language, Publisher: p.Publisher, Pages: p.Pages, Cover: p.Cover, Status: p.Status, Tags: p.Tags,
		Rating: p.Rating, OriginDevice: p.OriginDevice, AddedAt: p.AddedAt, FinishedAt: p.FinishedAt,
	})
	*p = b
}

func (a *BooksAdapter) bookFieldHLCs(id string, p BookSync) map[string]string {
	cur := bookFieldHashes(p)
	out := map[string]string{}
	prev, _ := a.st.wb.GetSyncState(SyncModBooks, "book", id)
	for _, f := range bookFields {
		out["h:"+f] = cur[f]
		if prev == nil || prev.FieldHLCs["h:"+f] != cur[f] {
			out[f] = ""
			continue
		}
		if v := prev.FieldHLCs[f]; v != "" {
			out[f] = v
		} else {
			out[f] = prev.BaseHLC
		}
	}
	out["set:tags"] = joinSet(p.Tags)
	return out
}

func (a *BooksAdapter) bookRecord(id string, p BookSync) syncer.ChangeRecord {
	normalizeBookSync(&p)
	raw, h := marshalAndHash(p)
	return syncer.ChangeRecord{EntityType: "book", EntityID: id, Hash: h, Payload: raw, FieldHLCs: a.bookFieldHLCs(id, p)}
}

func plainRecord(etype, id string, v any) syncer.ChangeRecord {
	raw, h := marshalAndHash(v)
	return syncer.ChangeRecord{EntityType: etype, EntityID: id, Hash: h, Payload: raw}
}

func (a *BooksAdapter) ExportAll(_ context.Context, _ syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	books, border, err := a.st.ListBooksForSync()
	if err != nil {
		return nil, err
	}
	anns, aorder, err := a.st.ListBookAnnotationsForSync()
	if err != nil {
		return nil, err
	}
	prog, porder, err := a.st.ListBookProgressForSync()
	if err != nil {
		return nil, err
	}
	days, dorder, err := a.st.ListBookReadingDaysForSync()
	if err != nil {
		return nil, err
	}
	out := make([]syncer.ChangeRecord, 0, len(border)+len(aorder)+len(porder)+len(dorder))
	for _, id := range border {
		out = append(out, a.bookRecord(id, books[id]))
	}
	for _, id := range aorder {
		out = append(out, plainRecord("annotation", id, anns[id]))
	}
	for _, id := range porder {
		out = append(out, plainRecord("progress", id, prog[id]))
	}
	for _, id := range dorder {
		out = append(out, plainRecord("day", id, days[id]))
	}
	return out, nil
}

func (a *BooksAdapter) ExportEntity(_ context.Context, entityType, entityID string, _ syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	var rec syncer.ChangeRecord
	switch entityType {
	case "book":
		p, err := a.st.GetBookForSync(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rec = a.bookRecord(entityID, *p)
	case "annotation":
		p, err := a.st.GetBookAnnotationForSync(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rec = plainRecord(entityType, entityID, *p)
	case "progress":
		p, err := a.st.GetBookProgressForSync(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rec = plainRecord(entityType, entityID, *p)
	case "day":
		p, err := a.st.GetBookReadingDayForSync(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rec = plainRecord(entityType, entityID, *p)
	default:
		return nil, nil
	}
	return &rec, nil
}

func bookLabel(p *BookSync, id string) string {
	if p != nil && p.Title != "" {
		return "书籍《" + p.Title + "》"
	}
	return "书籍 " + id
}

func (a *BooksAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	switch rec.EntityType {
	case "book":
		return a.applyBook(rec, base, opts)
	case "annotation":
		var p BookAnnotationSync
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		label := func(x BookAnnotationSync) string {
			t := []rune(x.Exact)
			if len(t) > 20 {
				t = append(t[:20], '…')
			}
			return "书籍标注「" + string(t) + "」"
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModBooks, EntityType: rec.EntityType, Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetBookAnnotationForSync(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				raw, h := marshalAndHash(*cur)
				return true, h, raw, label(*cur), nil
			},
			RemoteLabel: func() string { return label(p) },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertBookAnnotation(rec.EntityID, p)
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteBookAnnotation(rec.EntityID) },
		})
	case "progress":
		var p BookProgressSync
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModBooks, EntityType: rec.EntityType, Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetBookProgressForSync(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				raw, h := marshalAndHash(*cur)
				return true, h, raw, "阅读进度（" + cur.DeviceName + "）", nil
			},
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertBookProgress(rec.EntityID, p)
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteBookProgress(rec.EntityID) },
		})
	case "day":
		var p BookReadingDaySync
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModBooks, EntityType: rec.EntityType, Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetBookReadingDayForSync(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				raw, h := marshalAndHash(*cur)
				return true, h, raw, "阅读统计 " + cur.Date, nil
			},
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertBookReadingDay(rec.EntityID, p)
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteBookReadingDay(rec.EntityID) },
		})
	}
	return syncer.ApplyResult{Applied: false}, nil
}

func (a *BooksAdapter) loadLocalBook(id string) (*BookSync, json.RawMessage, string, error) {
	p, err := a.st.GetBookForSync(id)
	if errors.Is(err, ErrNotFound) {
		return nil, nil, "", nil
	}
	if err != nil {
		return nil, nil, "", err
	}
	normalizeBookSync(p)
	raw, h := marshalAndHash(*p)
	return p, raw, h, nil
}

func (a *BooksAdapter) remoteBookFieldHLCs(rec syncer.ChangeRecord, p BookSync) map[string]string {
	hashes := bookFieldHashes(p)
	out := map[string]string{}
	for _, f := range bookFields {
		v := rec.FieldHLCs[f]
		if v == "" {
			v = rec.HLC
		}
		out[f] = v
		out["h:"+f] = hashes[f]
	}
	out["set:tags"] = joinSet(p.Tags)
	return out
}

func (a *BooksAdapter) applyBook(rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	var remote BookSync
	if !rec.Deleted {
		if err := json.Unmarshal(rec.Payload, &remote); err != nil {
			return syncer.ApplyResult{}, err
		}
		normalizeBookSync(&remote)
	}
	local, localRaw, localHash, err := a.loadLocalBook(rec.EntityID)
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	dec := syncer.DecideEntity(syncer.DecideInput{
		Rec: rec, Base: base, LocalExists: local != nil, LocalHash: localHash,
		LocalDeviceID: opts.LocalDeviceID, SupportsMerge: true,
	})
	label := bookLabel(local, rec.EntityID)
	if local == nil && !rec.Deleted {
		label = bookLabel(&remote, rec.EntityID)
	}
	switch dec.Kind {
	case syncer.DecisionSkip:
		return syncer.ApplyResult{Applied: false}, nil
	case syncer.DecisionConverge:
		h := rec.Hash
		if rec.Deleted {
			h = "deleted"
		}
		res := syncer.ApplyResult{Applied: true, NewHash: h, NewHLC: dec.BestHLC}
		if !rec.Deleted {
			res.NewFieldHLCs = a.remoteBookFieldHLCs(rec, remote)
		}
		return res, nil
	case syncer.DecisionDeleteLocal:
		if err := a.st.SyncDeleteBook(rec.EntityID); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
	case syncer.DecisionKeepLocal:
		var conf *wbstore.SyncConflict
		if dec.Conflict {
			var remRaw json.RawMessage
			if !rec.Deleted {
				remRaw = rec.Payload
			}
			conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
				Module: SyncModBooks, EntityType: "book", EntityID: rec.EntityID,
				Kind: dec.ConflictKind, Winner: "local", Label: label,
				LocalPayload: localRaw, RemotePayload: remRaw,
				LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
			})
		}
		baseHash := rec.Hash
		if rec.Deleted {
			baseHash = "deleted"
		}
		return syncer.ApplyResult{Applied: false, NeedsPush: true, NewHash: baseHash, NewHLC: rec.HLC, Conflict: conf}, nil
	case syncer.DecisionApplyRemote:
		if err := a.st.SyncUpsertBook(rec.EntityID, remote); err != nil {
			return syncer.ApplyResult{}, err
		}
		var conf *wbstore.SyncConflict
		if dec.Conflict {
			conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
				Module: SyncModBooks, EntityType: "book", EntityID: rec.EntityID,
				Kind: dec.ConflictKind, Winner: "remote", Label: label,
				LocalPayload: localRaw, RemotePayload: rec.Payload,
				LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
			})
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NewFieldHLCs: a.remoteBookFieldHLCs(rec, remote), Conflict: conf, NotifyChange: true}, nil
	case syncer.DecisionMerge:
		return a.mergeBook(rec, remote, *local, localRaw, base, dec, label)
	}
	return syncer.ApplyResult{}, nil
}

func (a *BooksAdapter) mergeBook(rec syncer.ChangeRecord, remote, local BookSync, localRaw json.RawMessage, base *wbstore.SyncState, dec syncer.Decision, label string) (syncer.ApplyResult, error) {
	remHashes, locHashes := bookFieldHashes(remote), bookFieldHashes(local)
	newFields := a.remoteBookFieldHLCs(rec, remote)
	merged := bookFieldMap(remote)
	localMap := bookFieldMap(local)
	keptLocal, collided := false, false
	for _, f := range bookFields {
		if locHashes[f] == remHashes[f] {
			continue
		}
		locFHLC := dec.LocalHLC
		if base != nil && !base.LocalDirty {
			if v := base.FieldHLCs[f]; v != "" {
				locFHLC = v
			}
		}
		locChanged := base == nil || base.FieldHLCs["h:"+f] == "" || locHashes[f] != base.FieldHLCs["h:"+f]
		remChanged := base == nil || base.FieldHLCs["h:"+f] == "" || remHashes[f] != base.FieldHLCs["h:"+f]
		if !locChanged && remChanged {
			continue
		}
		if locChanged && !remChanged {
			keptLocal = true
		} else {
			if !bookQuietFields[f] {
				collided = true
			}
			if syncer.CompareHLC(newFields[f], locFHLC) >= 0 {
				continue
			}
			keptLocal = true
		}
		copyBookField(merged, localMap, f)
		newFields["h:"+f] = locHashes[f]
		if syncer.CompareHLC(locFHLC, newFields[f]) > 0 {
			newFields[f] = locFHLC
		}
	}
	var out BookSync
	raw, _ := json.Marshal(merged)
	if err := json.Unmarshal(raw, &out); err != nil {
		return syncer.ApplyResult{}, err
	}
	baseTags, haveTags := "", false
	if base != nil {
		baseTags, haveTags = base.FieldHLCs["set:tags"]
	}
	out.Tags = mergeSet(splitSet(baseTags), haveTags, local.Tags, remote.Tags)
	normalizeBookSync(&out)
	newFields["set:tags"] = joinSet(out.Tags)

	if err := a.st.SyncUpsertBook(rec.EntityID, out); err != nil {
		return syncer.ApplyResult{}, err
	}
	var conf *wbstore.SyncConflict
	if collided {
		winner := "remote"
		if keptLocal {
			winner = "local"
		}
		conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
			Module: SyncModBooks, EntityType: "book", EntityID: rec.EntityID,
			Kind: "field_conflict", Winner: winner, Label: label,
			LocalPayload: localRaw, RemotePayload: rec.Payload,
			LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
		})
	}
	mergedHash, _ := syncer.CanonicalHash(out)
	needsPush := mergedHash != rec.Hash
	newHash := mergedHash
	if needsPush {
		newHash = rec.Hash
	}
	return syncer.ApplyResult{
		Applied: true, NeedsPush: needsPush, NewHash: newHash, NewHLC: dec.BestHLC,
		NewFieldHLCs: newFields, Conflict: conf, NotifyChange: true,
	}, nil
}

func (a *BooksAdapter) upsert(etype, id string, payload json.RawMessage) error {
	switch etype {
	case "book":
		var p BookSync
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		return a.st.SyncUpsertBook(id, p)
	case "annotation":
		var p BookAnnotationSync
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		return a.st.SyncUpsertBookAnnotation(id, p)
	case "progress":
		var p BookProgressSync
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		return a.st.SyncUpsertBookProgress(id, p)
	case "day":
		var p BookReadingDaySync
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		return a.st.SyncUpsertBookReadingDay(id, p)
	}
	return nil
}

func (a *BooksAdapter) remove(etype, id string) error {
	switch etype {
	case "book":
		return a.st.SyncDeleteBook(id)
	case "annotation":
		return a.st.SyncDeleteBookAnnotation(id)
	case "progress":
		return a.st.SyncDeleteBookProgress(id)
	case "day":
		return a.st.SyncDeleteBookReadingDay(id)
	}
	return nil
}

// ApplyConflictPayload re-applies a version picked in the conflict center (a user action: it is
// recorded in the outbox so other devices follow).
func (a *BooksAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, _ syncer.ApplyOpts) error {
	if deleted {
		if err := a.remove(entityType, entityID); err != nil {
			return err
		}
	} else if err := a.upsert(entityType, entityID, payload); err != nil {
		return err
	}
	a.st.recordSyncChange(entityType, entityID, deleted)
	return nil
}

func (a *BooksAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, _ syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	keep := map[string]map[string]bool{
		"book": {}, "annotation": {}, "progress": {}, "day": {},
	}
	for _, rec := range records {
		if !rec.Deleted {
			if m, ok := keep[rec.EntityType]; ok {
				m[rec.EntityID] = true
			}
		}
	}
	if _, ids, err := a.st.ListBookAnnotationsForSync(); err == nil {
		for _, id := range ids {
			if !keep["annotation"][id] {
				_ = a.st.SyncDeleteBookAnnotation(id)
			}
		}
	}
	if _, ids, err := a.st.ListBookProgressForSync(); err == nil {
		for _, id := range ids {
			if !keep["progress"][id] {
				_ = a.st.SyncDeleteBookProgress(id)
			}
		}
	}
	if _, ids, err := a.st.ListBookReadingDaysForSync(); err == nil {
		for _, id := range ids {
			if !keep["day"][id] {
				_ = a.st.SyncDeleteBookReadingDay(id)
			}
		}
	}
	if _, ids, err := a.st.ListBooksForSync(); err == nil {
		for _, id := range ids {
			if !keep["book"][id] {
				_ = a.st.SyncDeleteBook(id)
			}
		}
	}
	for _, pass := range []string{"book", "annotation", "progress", "day"} {
		for _, rec := range records {
			if rec.Deleted || rec.EntityType != pass {
				continue
			}
			if err := a.upsert(rec.EntityType, rec.EntityID, rec.Payload); err != nil {
				res.Skipped++
				res.Warnings = append(res.Warnings, rec.EntityType+"/"+rec.EntityID+": "+err.Error())
				continue
			}
			res.Restored++
		}
	}
	return res, nil
}

func marshalAndHash(v any) (json.RawMessage, string) {
	raw, _ := json.Marshal(v)
	h, _ := syncer.CanonicalHash(v)
	return raw, h
}

func joinSet(ids []string) string {
	c := append([]string(nil), ids...)
	sort.Strings(c)
	return strings.Join(c, ",")
}

func splitSet(s string) []string {
	if s == "" {
		return []string{}
	}
	return strings.Split(s, ",")
}

func uniqSorted(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, v := range in {
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

func mergeSet(baseSet []string, haveBase bool, local, remote []string) []string {
	loc := make(map[string]bool, len(local))
	for _, v := range local {
		loc[v] = true
	}
	rem := make(map[string]bool, len(remote))
	for _, v := range remote {
		rem[v] = true
	}
	if !haveBase {
		var u []string
		for v := range loc {
			u = append(u, v)
		}
		for v := range rem {
			if !loc[v] {
				u = append(u, v)
			}
		}
		return uniqSorted(u)
	}
	base := make(map[string]bool, len(baseSet))
	for _, v := range baseSet {
		base[v] = true
	}
	out := make(map[string]bool)
	for v := range base {
		if loc[v] && rem[v] {
			out[v] = true
		}
	}
	for v := range loc {
		if !base[v] {
			out[v] = true
		}
	}
	for v := range rem {
		if !base[v] {
			out[v] = true
		}
	}
	res := make([]string, 0, len(out))
	for v := range out {
		res = append(res, v)
	}
	return uniqSorted(res)
}
