package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

// AssetSourceStorageStat summarizes storage and hygiene metrics for a single storage source.
type AssetSourceStorageStat struct {
	SourceID      string           `json:"source_id"`
	SourceName    string           `json:"source_name"`
	SourceKind    string           `json:"source_kind"`
	Provider      string           `json:"provider"`
	Bucket        string           `json:"bucket"`
	ReadOnly      bool             `json:"read_only"`
	AssetCount    int              `json:"asset_count"`
	TotalBytes    int64            `json:"total_bytes"`
	UntaggedCount int              `json:"untagged_count"`
	MissingSHA256 int              `json:"missing_sha256"`
	RemoteMissing int              `json:"remote_missing"`
	ByKindCount   map[string]int   `json:"by_kind_count"`
	ByKindBytes   map[string]int64 `json:"by_kind_bytes"`
}

// AssetStorageAnalytics aggregates multi-bucket storage statistics and duplicate estimates.
type AssetStorageAnalytics struct {
	TotalAssets        int                      `json:"total_assets"`
	TotalBytes         int64                    `json:"total_bytes"`
	TotalUntagged      int                      `json:"total_untagged"`
	TotalMissingSHA256 int                      `json:"total_missing_sha256"`
	TotalRemoteMissing int                      `json:"total_remote_missing"`
	DuplicateGroups    int                      `json:"duplicate_groups"`
	ReclaimableBytes   int64                    `json:"reclaimable_bytes"`
	ByKindCount        map[string]int           `json:"by_kind_count"`
	ByKindBytes        map[string]int64         `json:"by_kind_bytes"`
	Sources            []AssetSourceStorageStat `json:"sources"`
}

// AssetDuplicateGroup groups non-trashed assets sharing an identical SHA-256 digest.
type AssetDuplicateGroup struct {
	SHA256           string  `json:"sha256"`
	Count            int     `json:"count"`
	SizeBytes        int64   `json:"size_bytes"`
	ReclaimableBytes int64   `json:"reclaimable_bytes"`
	CrossSource      bool    `json:"cross_source"`
	Items            []Asset `json:"items"`
}

// GetAssetStorageAnalytics computes multi-source storage, kind breakdown, untagged & missing counts.
func (s *Store) GetAssetStorageAnalytics() (AssetStorageAnalytics, error) {
	out := AssetStorageAnalytics{
		ByKindCount: map[string]int{AssetKindImage: 0, AssetKindVideo: 0, AssetKindAudio: 0, AssetKindFile: 0},
		ByKindBytes: map[string]int64{AssetKindImage: 0, AssetKindVideo: 0, AssetKindAudio: 0, AssetKindFile: 0},
		Sources:     []AssetSourceStorageStat{},
	}

	sources, err := s.ListAssetSources()
	if err != nil {
		return out, err
	}
	statBySrc := make(map[string]*AssetSourceStorageStat, len(sources))
	for _, src := range sources {
		st := AssetSourceStorageStat{
			SourceID:    src.ID,
			SourceName:  src.Name,
			SourceKind:  src.Kind,
			Provider:    src.Provider,
			Bucket:      src.Bucket,
			ReadOnly:    src.ReadOnly,
			ByKindCount: map[string]int{AssetKindImage: 0, AssetKindVideo: 0, AssetKindAudio: 0, AssetKindFile: 0},
			ByKindBytes: map[string]int64{AssetKindImage: 0, AssetKindVideo: 0, AssetKindAudio: 0, AssetKindFile: 0},
		}
		out.Sources = append(out.Sources, st)
	}
	for i := range out.Sources {
		statBySrc[out.Sources[i].SourceID] = &out.Sources[i]
	}

	// 1. Per-source, per-kind counts & bytes
	rows, err := s.db.Query(`
		SELECT source_id, kind, COUNT(*), COALESCE(SUM(size_bytes), 0),
		       SUM(CASE WHEN sha256 = '' THEN 1 ELSE 0 END)
		FROM assets
		WHERE trashed_at IS NULL
		GROUP BY source_id, kind
	`)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var sid, kind string
		var cnt, missSHA int
		var sz int64
		if err := rows.Scan(&sid, &kind, &cnt, &sz, &missSHA); err != nil {
			_ = rows.Close()
			return out, err
		}
		out.TotalAssets += cnt
		out.TotalBytes += sz
		out.TotalMissingSHA256 += missSHA
		out.ByKindCount[kind] += cnt
		out.ByKindBytes[kind] += sz
		if st := statBySrc[sid]; st != nil {
			st.AssetCount += cnt
			st.TotalBytes += sz
			st.MissingSHA256 += missSHA
			st.ByKindCount[kind] += cnt
			st.ByKindBytes[kind] += sz
		}
	}
	_ = rows.Close()

	// 2. Untagged counts per source
	uRows, err := s.db.Query(`
		SELECT a.source_id, COUNT(*)
		FROM assets a
		WHERE a.trashed_at IS NULL
		  AND NOT EXISTS (SELECT 1 FROM asset_item_tags t WHERE t.asset_id = a.id)
		GROUP BY a.source_id
	`)
	if err == nil {
		for uRows.Next() {
			var sid string
			var cnt int
			if uRows.Scan(&sid, &cnt) == nil {
				out.TotalUntagged += cnt
				if st := statBySrc[sid]; st != nil {
					st.UntaggedCount = cnt
				}
			}
		}
		_ = uRows.Close()
	}

	// 3. Remote-missing counts per source (from local-only asset_local_status)
	mRows, err := s.db.Query(`
		SELECT a.source_id, COUNT(*)
		FROM assets a
		JOIN asset_local_status ls ON ls.asset_id = a.id
		WHERE a.trashed_at IS NULL AND ls.remote_missing = 1
		GROUP BY a.source_id
	`)
	if err == nil {
		for mRows.Next() {
			var sid string
			var cnt int
			if mRows.Scan(&sid, &cnt) == nil {
				out.TotalRemoteMissing += cnt
				if st := statBySrc[sid]; st != nil {
					st.RemoteMissing = cnt
				}
			}
		}
		_ = mRows.Close()
	}

	// 4. Duplicate groups & reclaimable bytes estimate
	dRows, err := s.db.Query(`
		SELECT COUNT(*), COALESCE(SUM(size_bytes), 0), MAX(size_bytes)
		FROM assets
		WHERE trashed_at IS NULL AND sha256 != ''
		GROUP BY sha256
		HAVING COUNT(*) > 1
	`)
	if err == nil {
		for dRows.Next() {
			var cnt int
			var sumBytes, maxBytes int64
			if dRows.Scan(&cnt, &sumBytes, &maxBytes) == nil {
				out.DuplicateGroups++
				if sumBytes > maxBytes {
					out.ReclaimableBytes += sumBytes - maxBytes
				}
			}
		}
		_ = dRows.Close()
	}

	return out, nil
}

// ListAssetDuplicates returns duplicate groups (same non-empty SHA-256 across non-trashed assets).
func (s *Store) ListAssetDuplicates() ([]AssetDuplicateGroup, error) {
	rows, err := s.db.Query(`
		SELECT sha256
		FROM assets
		WHERE trashed_at IS NULL AND sha256 != ''
		GROUP BY sha256
		HAVING COUNT(*) > 1
		ORDER BY SUM(size_bytes) DESC, COUNT(*) DESC
		LIMIT 200
	`)
	if err != nil {
		return nil, err
	}
	var hashes []string
	for rows.Next() {
		var h string
		if rows.Scan(&h) == nil {
			hashes = append(hashes, h)
		}
	}
	_ = rows.Close()

	groups := make([]AssetDuplicateGroup, 0, len(hashes))
	for _, h := range hashes {
		iRows, err := s.db.Query(`
			SELECT `+assetSelectCols+`
			FROM assets
			WHERE trashed_at IS NULL AND sha256 = ?
			ORDER BY created_at ASC
		`, h)
		if err != nil {
			return nil, err
		}
		var items []Asset
		for iRows.Next() {
			a, err := s.scanAssetRow(iRows)
			if err != nil {
				_ = iRows.Close()
				return nil, err
			}
			items = append(items, a)
		}
		_ = iRows.Close()
		if len(items) < 2 {
			continue
		}
		// Hydrate tag_ids for each item after closing iRows.
		srcSet := map[string]bool{}
		var totalBytes, maxBytes int64
		for i := range items {
			if full, err := s.GetAsset(items[i].ID); err == nil {
				items[i] = full
			}
			srcSet[items[i].SourceID] = true
			totalBytes += items[i].SizeBytes
			if items[i].SizeBytes > maxBytes {
				maxBytes = items[i].SizeBytes
			}
		}
		reclaim := totalBytes - maxBytes
		if reclaim < 0 {
			reclaim = 0
		}
		groups = append(groups, AssetDuplicateGroup{
			SHA256:           h,
			Count:            len(items),
			SizeBytes:        maxBytes,
			ReclaimableBytes: reclaim,
			CrossSource:      len(srcSet) > 1,
			Items:            items,
		})
	}
	return groups, nil
}

// ListAssetsMissingSHA256 returns non-trashed assets with an empty sha256 for user-triggered backfill.
func (s *Store) ListAssetsMissingSHA256(sourceID string, limit int) ([]Asset, error) {
	if limit <= 0 || limit > 200 {
		limit = 30
	}
	var (
		rows *sql.Rows
		err  error
	)
	if strings.TrimSpace(sourceID) != "" {
		rows, err = s.db.Query(`
			SELECT `+assetSelectCols+`
			FROM assets
			WHERE trashed_at IS NULL AND sha256 = '' AND source_id = ?
			ORDER BY size_bytes ASC, created_at DESC
			LIMIT ?
		`, strings.TrimSpace(sourceID), limit)
	} else {
		rows, err = s.db.Query(`
			SELECT `+assetSelectCols+`
			FROM assets
			WHERE trashed_at IS NULL AND sha256 = ''
			ORDER BY size_bytes ASC, created_at DESC
			LIMIT ?
		`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Asset{}
	for rows.Next() {
		a, err := s.scanAssetRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// MergeDuplicateAssets merges tags, collection memberships, timecode markers, and non-empty metadata
// from removeIDs into keepID, then soft-trashes (or permanently deletes if permanent=true) removeIDs.
// Emits exact sync outbox changes for keepID, moved markers, touched collections, and removed assets.
func (s *Store) MergeDuplicateAssets(keepID string, removeIDs []string, permanent bool) (Asset, []Asset, error) {
	keep, err := s.GetAsset(keepID)
	if err != nil {
		return Asset{}, nil, errors.New("保留的主素材不存在")
	}
	filtered := make([]string, 0, len(removeIDs))
	seen := map[string]bool{keepID: true}
	for _, rid := range removeIDs {
		rid = strings.TrimSpace(rid)
		if rid == "" || seen[rid] {
			continue
		}
		seen[rid] = true
		filtered = append(filtered, rid)
	}
	if len(filtered) == 0 {
		return Asset{}, nil, errors.New("没有需要合并移除的重复项")
	}

	removedAssets := make([]Asset, 0, len(filtered))
	for _, rid := range filtered {
		a, gErr := s.GetAsset(rid)
		if gErr != nil {
			continue
		}
		removedAssets = append(removedAssets, a)
	}
	if len(removedAssets) == 0 {
		return Asset{}, nil, errors.New("待合并的重复素材不存在")
	}

	// Merge scalar metadata (preserve keep's existing values, fill blanks from duplicates).
	note := keep.Note
	attr := keep.AttributionText
	licName := keep.LicenseSourceName
	licURL := keep.LicenseSourceURL
	aiSum := keep.AISummary
	aiOCR := keep.AIOCR
	fav := keep.Favorite
	rating := keep.Rating
	tagSet := map[string]bool{}
	for _, tid := range keep.TagIDs {
		tagSet[tid] = true
	}
	for _, dup := range removedAssets {
		for _, tid := range dup.TagIDs {
			tagSet[tid] = true
		}
		if note == "" && dup.Note != "" {
			note = dup.Note
		}
		if attr == "" && dup.AttributionText != "" {
			attr = dup.AttributionText
		}
		if licName == "" && dup.LicenseSourceName != "" {
			licName = dup.LicenseSourceName
		}
		if licURL == "" && dup.LicenseSourceURL != "" {
			licURL = dup.LicenseSourceURL
		}
		if aiSum == "" && dup.AISummary != "" {
			aiSum = dup.AISummary
		}
		if aiOCR == "" && dup.AIOCR != "" {
			aiOCR = dup.AIOCR
		}
		if dup.Favorite {
			fav = true
		}
		if dup.Rating > rating {
			rating = dup.Rating
		}
	}

	now := time.Now().UTC().Truncate(time.Second)
	tx, err := s.db.Begin()
	if err != nil {
		return Asset{}, nil, err
	}
	defer tx.Rollback()

	// 1. Update keep asset metadata & unioned tags
	_, err = tx.Exec(`
		UPDATE assets
		SET note=?, attribution_text=?, license_source_name=?, license_source_url=?,
		    ai_summary=?, ai_ocr=?, favorite=?, rating=?, updated_at=?
		WHERE id=?
	`, note, attr, licName, licURL, aiSum, aiOCR, boolToInt(fav), rating, now, keepID)
	if err != nil {
		return Asset{}, nil, err
	}
	for tid := range tagSet {
		_, _ = tx.Exec(`INSERT OR IGNORE INTO asset_item_tags (asset_id, tag_id) VALUES (?, ?)`, keepID, tid)
	}

	// 2. Migrate collection memberships & markers from removed assets to keepID
	touchedCollections := map[string]bool{}
	movedMarkers := []string{}
	for _, dup := range removedAssets {
		// Query collections containing dup (read all before mutating!)
		cRows, cErr := tx.Query(`SELECT collection_id, sort_order, note, added_at FROM asset_collection_items WHERE asset_id = ?`, dup.ID)
		type collRef struct {
			cid   string
			order int
			note  string
			added time.Time
		}
		var refs []collRef
		if cErr == nil {
			for cRows.Next() {
				var r collRef
				if cRows.Scan(&r.cid, &r.order, &r.note, &r.added) == nil {
					refs = append(refs, r)
				}
			}
			_ = cRows.Close()
		}
		for _, r := range refs {
			touchedCollections[r.cid] = true
			_, _ = tx.Exec(`INSERT OR IGNORE INTO asset_collection_items (collection_id, asset_id, sort_order, note, added_at) VALUES (?, ?, ?, ?, ?)`,
				r.cid, keepID, r.order, r.note, r.added)
			_, _ = tx.Exec(`DELETE FROM asset_collection_items WHERE collection_id = ? AND asset_id = ?`, r.cid, dup.ID)
			_, _ = tx.Exec(`UPDATE asset_collections SET updated_at = ? WHERE id = ?`, now, r.cid)
		}

		// Query markers belonging to dup
		mRows, mErr := tx.Query(`SELECT id FROM asset_markers WHERE asset_id = ?`, dup.ID)
		var mIDs []string
		if mErr == nil {
			for mRows.Next() {
				var mid string
				if mRows.Scan(&mid) == nil {
					mIDs = append(mIDs, mid)
				}
			}
			_ = mRows.Close()
		}
		for _, mid := range mIDs {
			_, _ = tx.Exec(`UPDATE asset_markers SET asset_id = ?, updated_at = ? WHERE id = ?`, keepID, now, mid)
			movedMarkers = append(movedMarkers, mid)
		}

		// Soft-trash or permanently remove duplicate from index
		if permanent {
			_, _ = tx.Exec(`DELETE FROM asset_item_tags WHERE asset_id = ?`, dup.ID)
			_, _ = tx.Exec(`DELETE FROM asset_local_status WHERE asset_id = ?`, dup.ID)
			_, _ = tx.Exec(`DELETE FROM assets_fts WHERE asset_id = ?`, dup.ID)
			_, _ = tx.Exec(`DELETE FROM assets WHERE id = ?`, dup.ID)
		} else {
			_, _ = tx.Exec(`UPDATE assets SET trashed_at = ?, updated_at = ? WHERE id = ?`, now, now, dup.ID)
		}
	}

	if err := upsertAssetFTSTx(tx, keepID); err != nil {
		return Asset{}, nil, err
	}
	if err := tx.Commit(); err != nil {
		return Asset{}, nil, err
	}

	// Emit exact sync outbox changes (AGENTS.md 1.2-1)
	s.RecordSyncChange(SyncModAssets, "asset", keepID, false)
	for cid := range touchedCollections {
		s.RecordSyncChange(SyncModAssets, "collection", cid, false)
	}
	for _, mid := range movedMarkers {
		s.RecordSyncChange(SyncModAssets, "marker", mid, false)
	}
	for _, dup := range removedAssets {
		s.RecordSyncChange(SyncModAssets, "asset", dup.ID, permanent)
	}

	updatedKeep, err := s.GetAsset(keepID)
	if err != nil {
		return Asset{}, nil, err
	}
	return updatedKeep, removedAssets, nil
}
