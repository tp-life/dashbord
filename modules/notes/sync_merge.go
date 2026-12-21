package notes

import (
	"strings"
	"time"
	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
	"github.com/tp-life/dashbord/pkg/workbench/syncer"
)

// Field-level merge of concurrent note edits.
//
// A note is split into independent groups: reordering, tagging, pinning or trashing a page on one
// device never competes with writing in it on another. Only two edits of the text itself still
// produce a conflict copy.
//
// The baseline in sync_state.FieldHLCs holds, per group, the hash of the last version known to both
// sides ("h:<field>") and the HLC of the edit that produced it ("<field>"), plus the tag set
// ("set:tags"). After a merge that still has to be pushed the baseline is the remote record, so a
// later remote record in the same round is compared with what the peer really had.

const noteTagField = "tags"

var noteFields = []string{"body", "title", "icon", "pinned", "place", "ai_exclude", "trash"}

func noteFieldHashes(p notePayload) map[string]string {
	h := func(v any) string { s, _ := syncer.CanonicalHash(v); return s }
	return map[string]string{
		"body": noteBodyHash(p), "title": h(p.Title), "icon": h(p.Icon), "pinned": h(p.Pinned),
		"place": h([]any{p.ParentID, p.SortOrder}), "ai_exclude": h(p.AIExclude),
		"trash": h([]any{p.DeletedAt, p.TrashBatch, p.TrashDevice}), noteTagField: h(joinSet(p.Tags)),
	}
}

func copyNoteField(dst *notePayload, src notePayload, f string) {
	switch f {
	case "body":
		dst.Content, dst.LockIter, dst.LockSalt, dst.LockData, dst.LockAAD = src.Content, src.LockIter, src.LockSalt, src.LockData, src.LockAAD
	case "title":
		dst.Title = src.Title
	case "icon":
		dst.Icon = src.Icon
	case "pinned":
		dst.Pinned = src.Pinned
	case "place":
		dst.ParentID, dst.SortOrder = src.ParentID, src.SortOrder
	case "ai_exclude":
		dst.AIExclude = src.AIExclude
	case "trash":
		dst.DeletedAt, dst.TrashBatch, dst.TrashDevice = src.DeletedAt, src.TrashBatch, src.TrashDevice
	}
}

func noteFieldBase(p notePayload, hlc func(field, hash string) string) map[string]string {
	out := map[string]string{"body_hash": noteBodyHash(p), "set:tags": joinSet(p.Tags)}
	for f, h := range noteFieldHashes(p) {
		out["h:"+f] = h
		out[f] = hlc(f, h)
	}
	return out
}

// exportNoteFields is the baseline sent with a local version; a changed field has no HLC of its own
// yet and takes the one of the record.
func exportNoteFields(p notePayload, prev *wbstore.SyncState) map[string]string {
	return noteFieldBase(p, func(f, h string) string {
		if prev == nil || prev.FieldHLCs["h:"+f] != h {
			return ""
		}
		return baseFieldHLC(prev, f)
	})
}

// remoteNoteFields is the baseline after accepting a remote record.
func remoteNoteFields(rec syncer.ChangeRecord, p notePayload) map[string]string {
	return noteFieldBase(p, func(f, _ string) string { return recFieldHLC(rec, f) })
}

func baseFieldHLC(base *wbstore.SyncState, f string) string {
	if v := base.FieldHLCs[f]; v != "" {
		return v
	}
	return base.BaseHLC
}

func recFieldHLC(rec syncer.ChangeRecord, f string) string {
	if v := rec.FieldHLCs[f]; v != "" {
		return v
	}
	return rec.HLC
}

func hasNoteFieldBase(base *wbstore.SyncState) bool {
	return base != nil && !base.Deleted && base.BaseHLC != "" && base.FieldHLCs["h:title"] != ""
}

type noteMerge struct {
	merged    notePayload
	bodyClash bool // both sides changed the text: the caller keeps the loser as a conflict copy
	clash     bool // both sides changed the same metadata field
	keptLocal bool // in such a clash, the local value won
}

// mergeNoteFields merges two concurrent versions. The result is the same on both devices.
func mergeNoteFields(rec syncer.ChangeRecord, base *wbstore.SyncState, local, remote notePayload, localHLC string) noteMerge {
	lh, rh := noteFieldHashes(local), noteFieldHashes(remote)
	// The remote edit was made on top of our baseline, so the baseline is the common ancestor.
	direct := rec.BaseHLC == "" || rec.BaseHLC == base.BaseHLC
	// changes reports which side changed f since the versions diverged.
	changes := func(f string) (loc, rem bool) {
		bh := base.FieldHLCs["h:"+f]
		dirty := lh[f] != bh
		if direct {
			return dirty, rh[f] != bh
		}
		// No common ancestor at hand (both sides already pushed): rely on the HLC of each field.
		bv, rv := baseFieldHLC(base, f), recFieldHLC(rec, f)
		if dirty {
			return true, rh[f] != bh && syncer.CompareHLC(rv, bv) > 0
		}
		loc, rem = syncer.CompareHLC(bv, rec.BaseHLC) > 0, syncer.CompareHLC(rv, rec.BaseHLC) > 0
		if loc == rem {
			return true, true
		}
		return loc, rem
	}
	localWins := func(f string) bool {
		v := baseFieldHLC(base, f)
		if lh[f] != base.FieldHLCs["h:"+f] {
			v = localHLC
		}
		return syncer.CompareHLC(v, recFieldHLC(rec, f)) > 0
	}

	out := noteMerge{merged: remote}
	for _, f := range noteFields {
		if lh[f] == rh[f] {
			continue
		}
		loc, rem := changes(f)
		switch {
		case loc && rem && f == "body":
			out.bodyClash = true
		case loc && rem:
			out.clash = true
			if localWins(f) {
				out.keptLocal = true
				copyNoteField(&out.merged, local, f)
			}
		case loc || !rem:
			copyNoteField(&out.merged, local, f)
		}
	}
	if lh[noteTagField] != rh[noteTagField] {
		loc, rem := changes(noteTagField)
		switch {
		case direct:
			out.merged.Tags = mergeSet(splitSet(base.FieldHLCs["set:tags"]), true, local.Tags, remote.Tags)
		case loc && rem:
			out.merged.Tags = mergeSet(nil, false, local.Tags, remote.Tags)
		case loc || !rem:
			out.merged.Tags = local.Tags
		}
		out.merged.Tags = NormalizeNoteTags(out.merged.Tags)
	}
	if local.CreatedAt.Before(out.merged.CreatedAt) && !local.CreatedAt.IsZero() {
		out.merged.CreatedAt = local.CreatedAt
	}
	return out
}

// mergedNoteResult is the sync state after storing merged in place of local and the remote record.
func mergedNoteResult(rec syncer.ChangeRecord, base *wbstore.SyncState, remote notePayload, mergedHash, localHash string, localUnpushed bool, localFields map[string]string) syncer.ApplyResult {
	best := rec.HLC
	if base != nil && syncer.CompareHLC(base.BaseHLC, best) > 0 {
		best = base.BaseHLC
	}
	res := syncer.ApplyResult{Applied: true, NotifyChange: true, NewHash: rec.Hash, NewHLC: best, NewFieldHLCs: remoteNoteFields(rec, remote)}
	switch {
	case mergedHash == rec.Hash:
	case mergedHash == localHash && !localUnpushed:
		// Our pushed version already is the result; the peer reaches it from our record.
		res.NewHash, res.NewFieldHLCs = localHash, localFields
	default:
		res.NeedsPush = true
	}
	return res
}

// mergedNoteTime is updated_at for a merged note. A trashed note that also received an edit is dated
// after its deletion so the trash shows "modified after delete".
func mergedNoteTime(merged notePayload, bodyEdited bool, local, remote time.Time) time.Time {
	at := remote
	if local.After(at) {
		at = local
	}
	if merged.DeletedAt != nil && bodyEdited && !at.After(merged.DeletedAt.Add(3*time.Second)) {
		at = merged.DeletedAt.Add(5 * time.Second)
	}
	return at.UTC()
}

func noteLabel(titles ...string) string {
	for _, t := range titles {
		if strings.TrimSpace(t) != "" {
			return t
		}
	}
	return "无标题"
}
