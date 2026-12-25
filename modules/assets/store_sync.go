package assets

// Sync-only storage helpers for the 素材中心 (assets) sync module.
//
// RULE (AGENTS.md §1.2.2): NO method in this file may call RecordSyncChange.
// Machine-local tables (asset_local_bindings, asset_local_status) are NEVER exported or overwritten by sync.

import (
	"database/sql"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

// AssetSourceSync is the canonical sync payload for entityType="source".
type AssetSourceSync struct {
	Name            string           `json:"name"`
	Kind            string           `json:"kind"`
	Provider        string           `json:"provider"`
	Endpoint        string           `json:"endpoint"`
	Region          string           `json:"region"`
	Bucket          string           `json:"bucket"`
	AccessKey       string           `json:"access_key"`
	SecretKey       string           `json:"secret_key,omitempty"`
	PathStyle       bool             `json:"path_style"`
	PublicACL       bool             `json:"public_acl"`
	PublicBase      string           `json:"public_base"`
	AllowedPrefixes []string         `json:"allowed_prefixes"`
	UploadPrefix    string           `json:"upload_prefix"`
	ReadOnly        bool             `json:"read_only"`
	CDNPresets      []AssetCDNPreset `json:"cdn_presets"`
	IsDefault       bool             `json:"is_default"`
	SortOrder       int              `json:"sort_order"`
	CreatedAt       time.Time        `json:"created_at"`
}

// AssetItemSync is the canonical sync payload for entityType="asset".
type AssetItemSync struct {
	SourceID          string         `json:"source_id"`
	ObjectKey         string         `json:"object_key"`
	Kind              string         `json:"kind"`
	Title             string         `json:"title"`
	Filename          string         `json:"filename"`
	MimeType          string         `json:"mime_type"`
	SizeBytes         int64          `json:"size_bytes"`
	SHA256            string         `json:"sha256"`
	ETag              string         `json:"etag"`
	RemoteModifiedAt  *time.Time     `json:"remote_modified_at,omitempty"`
	Width             int            `json:"width"`
	Height            int            `json:"height"`
	AspectRatio       string         `json:"aspect_ratio"`
	DurationMs        int64          `json:"duration_ms"`
	FPS               float64        `json:"fps"`
	VideoCodec        string         `json:"video_codec"`
	AudioCodec        string         `json:"audio_codec"`
	Bitrate           int64          `json:"bitrate"`
	DominantColor     string         `json:"dominant_color"`
	MetaStatus        string         `json:"meta_status"`
	Meta              map[string]any `json:"meta"`
	AISummary         string         `json:"ai_summary"`
	AIOCR             string         `json:"ai_ocr"`
	LicenseType       string         `json:"license_type"`
	LicenseSourceURL  string         `json:"license_source_url"`
	LicenseSourceName string         `json:"license_source_name"`
	AttributionText   string         `json:"attribution_text"`
	Note              string         `json:"note"`
	Rating            int            `json:"rating"`
	Favorite          bool           `json:"favorite"`
	Origin            string         `json:"origin"`
	TrashedAt         *time.Time     `json:"trashed_at,omitempty"`
	TagIDs            []string       `json:"tag_ids"`
	CreatedAt         time.Time      `json:"created_at"`
}

// AssetTagGroupSync is the canonical sync payload for entityType="tag_group".
type AssetTagGroupSync struct {
	Name      string    `json:"name"`
	Color     string    `json:"color"`
	SortOrder int       `json:"sort_order"`
	CreatedAt time.Time `json:"created_at"`
}

// AssetTagSync is the canonical sync payload for entityType="tag".
type AssetTagSync struct {
	GroupID   string    `json:"group_id"`
	Name      string    `json:"name"`
	Color     string    `json:"color"`
	SortOrder int       `json:"sort_order"`
	CreatedAt time.Time `json:"created_at"`
}

// AssetCollectionItemSync is one member inside AssetCollectionSync.
type AssetCollectionItemSync struct {
	AssetID   string    `json:"asset_id"`
	SortOrder int       `json:"sort_order"`
	Note      string    `json:"note"`
	AddedAt   time.Time `json:"added_at"`
}

// AssetCollectionSync is the canonical sync payload for entityType="collection".
type AssetCollectionSync struct {
	Name          string                    `json:"name"`
	Description   string                    `json:"description"`
	CoverAssetID  string                    `json:"cover_asset_id"`
	ProjectID     string                    `json:"project_id"`
	ExportProfile map[string]any            `json:"export_profile"`
	Pinned        bool                      `json:"pinned"`
	Archived      bool                      `json:"archived"`
	SortOrder     int                       `json:"sort_order"`
	Items         []AssetCollectionItemSync `json:"items"`
	CreatedAt     time.Time                 `json:"created_at"`
}

// AssetMarkerSync is the canonical sync payload for entityType="marker".
type AssetMarkerSync struct {
	AssetID   string    `json:"asset_id"`
	StartMs   int64     `json:"start_ms"`
	EndMs     int64     `json:"end_ms"`
	Label     string    `json:"label"`
	Color     string    `json:"color"`
	Note      string    `json:"note"`
	CreatedAt time.Time `json:"created_at"`
}

// AssetSavedFilterSync is the canonical sync payload for entityType="saved_filter".
type AssetSavedFilterSync struct {
	Name      string         `json:"name"`
	Icon      string         `json:"icon"`
	Query     map[string]any `json:"query"`
	SortOrder int            `json:"sort_order"`
	CreatedAt time.Time      `json:"created_at"`
}

// AssetIgnoredKeySync is the canonical sync payload for entityType="ignored_key". It has no timestamp, so
// that two devices ignoring the same file offline converge without a conflict.
type AssetIgnoredKeySync struct {
	SourceID  string `json:"source_id"`
	ObjectKey string `json:"object_key"`
}

// ---------- Sources ----------

func (s *Store) toAssetSourceSync(src AssetSource, includeSecrets bool) AssetSourceSync {
	out := AssetSourceSync{
		Name:            src.Name,
		Kind:            src.Kind,
		Provider:        src.Provider,
		Endpoint:        src.Endpoint,
		Region:          src.Region,
		Bucket:          src.Bucket,
		AccessKey:       src.AccessKey,
		PathStyle:       src.PathStyle,
		PublicACL:       src.PublicACL,
		PublicBase:      src.PublicBase,
		AllowedPrefixes: normalizeAllowedPrefixes(src.AllowedPrefixes),
		UploadPrefix:    src.UploadPrefix,
		ReadOnly:        src.ReadOnly,
		CDNPresets:      src.CDNPresets,
		IsDefault:       src.IsDefault,
		SortOrder:       src.SortOrder,
		CreatedAt:       src.CreatedAt.UTC().Truncate(time.Second),
	}
	if out.CDNPresets == nil {
		out.CDNPresets = []AssetCDNPreset{}
	}
	if includeSecrets {
		out.SecretKey = src.SecretKey
	}
	return out
}

func (s *Store) ListAssetSourcesForSync(includeSecrets bool) (map[string]AssetSourceSync, []string, error) {
	rows, err := s.db().Query(`
		SELECT id, name, kind, provider, endpoint, region, bucket, access_key, secret_key_enc,
		       path_style, public_acl, public_base, allowed_prefixes, upload_prefix, read_only,
		       cdn_presets_json, is_default, sort_order, created_at, updated_at
		FROM asset_sources ORDER BY id ASC
	`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	m := map[string]AssetSourceSync{}
	var order []string
	for rows.Next() {
		src, err := s.scanAssetSource(rows, includeSecrets)
		if err != nil {
			return nil, nil, err
		}
		m[src.ID] = s.toAssetSourceSync(src, includeSecrets)
		order = append(order, src.ID)
	}
	return m, order, rows.Err()
}

func (s *Store) GetAssetSourceForSync(id string, includeSecrets bool) (AssetSourceSync, bool, error) {
	row := s.db().QueryRow(`
		SELECT id, name, kind, provider, endpoint, region, bucket, access_key, secret_key_enc,
		       path_style, public_acl, public_base, allowed_prefixes, upload_prefix, read_only,
		       cdn_presets_json, is_default, sort_order, created_at, updated_at
		FROM asset_sources WHERE id=?
	`, id)
	src, err := s.scanAssetSource(row, includeSecrets)
	if err != nil {
		if err == sql.ErrNoRows {
			return AssetSourceSync{}, false, nil
		}
		return AssetSourceSync{}, false, err
	}
	return s.toAssetSourceSync(src, includeSecrets), true, nil
}

// SyncUpsertAssetSource applies a remote source without emitting to outbox.
// When includeSecrets is false, any existing local secret_key_enc is strictly preserved.
func (s *Store) SyncUpsertAssetSource(id string, in AssetSourceSync, includeSecrets bool) error {
	var existingSecretEnc string
	_ = s.db().QueryRow(`SELECT secret_key_enc FROM asset_sources WHERE id=?`, id).Scan(&existingSecretEnc)

	secretEnc := existingSecretEnc
	if includeSecrets {
		if in.SecretKey == "" {
			secretEnc = ""
		} else {
			enc, err := s.cipher().Encrypt(in.SecretKey)
			if err != nil {
				return err
			}
			secretEnc = enc
		}
	}
	prefRaw, _ := json.Marshal(normalizeAllowedPrefixes(in.AllowedPrefixes))
	presets := in.CDNPresets
	if presets == nil {
		presets = []AssetCDNPreset{}
	}
	presetRaw, _ := json.Marshal(presets)
	created := in.CreatedAt.UTC().Truncate(time.Second)
	if created.IsZero() {
		created = time.Now().UTC().Truncate(time.Second)
	}
	now := time.Now().UTC().Truncate(time.Second)

	_, err := s.db().Exec(`
		INSERT INTO asset_sources (
			id, name, kind, provider, endpoint, region, bucket, access_key, secret_key_enc,
			path_style, public_acl, public_base, allowed_prefixes, upload_prefix, read_only,
			cdn_presets_json, is_default, sort_order, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, kind=excluded.kind, provider=excluded.provider, endpoint=excluded.endpoint,
			region=excluded.region, bucket=excluded.bucket, access_key=excluded.access_key, secret_key_enc=excluded.secret_key_enc,
			path_style=excluded.path_style, public_acl=excluded.public_acl, public_base=excluded.public_base,
			allowed_prefixes=excluded.allowed_prefixes, upload_prefix=excluded.upload_prefix, read_only=excluded.read_only,
			cdn_presets_json=excluded.cdn_presets_json, is_default=excluded.is_default, sort_order=excluded.sort_order,
			created_at=excluded.created_at, updated_at=excluded.updated_at
	`, id, in.Name, in.Kind, in.Provider, in.Endpoint, in.Region, in.Bucket, in.AccessKey, secretEnc,
		boolToInt(in.PathStyle), boolToInt(in.PublicACL), in.PublicBase, string(prefRaw), in.UploadPrefix,
		boolToInt(in.ReadOnly), string(presetRaw), boolToInt(in.IsDefault), in.SortOrder, created, now)
	return err
}

func (s *Store) SyncDeleteAssetSource(id string) error {
	_, err := s.db().Exec(`DELETE FROM asset_sources WHERE id=?`, id)
	return err
}

// ---------- Assets ----------

func (s *Store) toAssetItemSync(a Asset, tagIDs []string) AssetItemSync {
	meta := a.Meta
	if meta == nil {
		meta = map[string]any{}
	}
	tags := dedupStrings(tagIDs)
	sort.Strings(tags)
	var remMod, trashed *time.Time
	if a.RemoteModifiedAt != nil {
		t := a.RemoteModifiedAt.UTC().Truncate(time.Second)
		remMod = &t
	}
	if a.TrashedAt != nil {
		t := a.TrashedAt.UTC().Truncate(time.Second)
		trashed = &t
	}
	return AssetItemSync{
		SourceID:          a.SourceID,
		ObjectKey:         a.ObjectKey,
		Kind:              a.Kind,
		Title:             a.Title,
		Filename:          a.Filename,
		MimeType:          a.MimeType,
		SizeBytes:         a.SizeBytes,
		SHA256:            a.SHA256,
		ETag:              a.ETag,
		RemoteModifiedAt:  remMod,
		Width:             a.Width,
		Height:            a.Height,
		AspectRatio:       a.AspectRatio,
		DurationMs:        a.DurationMs,
		FPS:               a.FPS,
		VideoCodec:        a.VideoCodec,
		AudioCodec:        a.AudioCodec,
		Bitrate:           a.Bitrate,
		DominantColor:     a.DominantColor,
		MetaStatus:        a.MetaStatus,
		Meta:              meta,
		AISummary:         a.AISummary,
		AIOCR:             a.AIOCR,
		LicenseType:       a.LicenseType,
		LicenseSourceURL:  a.LicenseSourceURL,
		LicenseSourceName: a.LicenseSourceName,
		AttributionText:   a.AttributionText,
		Note:              a.Note,
		Rating:            a.Rating,
		Favorite:          a.Favorite,
		Origin:            a.Origin,
		TrashedAt:         trashed,
		TagIDs:            tags,
		CreatedAt:         a.CreatedAt.UTC().Truncate(time.Second),
	}
}

func (s *Store) ListAssetsForSync() (map[string]AssetItemSync, []string, error) {
	tagMap := map[string][]string{}
	if tr, err := s.db().Query(`SELECT asset_id, tag_id FROM asset_item_tags ORDER BY asset_id ASC, tag_id ASC`); err == nil {
		for tr.Next() {
			var aid, tid string
			if tr.Scan(&aid, &tid) == nil {
				tagMap[aid] = append(tagMap[aid], tid)
			}
		}
		tr.Close()
	}
	rows, err := s.db().Query(`SELECT ` + assetSelectCols + ` FROM assets ORDER BY id ASC`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	m := map[string]AssetItemSync{}
	var order []string
	for rows.Next() {
		a, err := s.scanAssetRow(rows)
		if err != nil {
			return nil, nil, err
		}
		m[a.ID] = s.toAssetItemSync(a, tagMap[a.ID])
		order = append(order, a.ID)
	}
	return m, order, rows.Err()
}

func (s *Store) GetAssetForSync(id string) (AssetItemSync, bool, error) {
	row := s.db().QueryRow(`SELECT `+assetSelectCols+` FROM assets WHERE id=?`, id)
	a, err := s.scanAssetRow(row)
	if err != nil {
		if err == sql.ErrNoRows {
			return AssetItemSync{}, false, nil
		}
		return AssetItemSync{}, false, err
	}
	var tags []string
	if tr, err := s.db().Query(`SELECT tag_id FROM asset_item_tags WHERE asset_id=? ORDER BY tag_id ASC`, id); err == nil {
		for tr.Next() {
			var tid string
			if tr.Scan(&tid) == nil {
				tags = append(tags, tid)
			}
		}
		tr.Close()
	}
	return s.toAssetItemSync(a, tags), true, nil
}

func (s *Store) SyncUpsertAsset(id string, in AssetItemSync) error {
	meta := in.Meta
	if meta == nil {
		meta = map[string]any{}
	}
	metaBytes, _ := json.Marshal(meta)
	created := in.CreatedAt.UTC().Truncate(time.Second)
	if created.IsZero() {
		created = time.Now().UTC().Truncate(time.Second)
	}
	now := time.Now().UTC().Truncate(time.Second)
	var remMod, trashed any
	if in.RemoteModifiedAt != nil {
		remMod = in.RemoteModifiedAt.UTC().Truncate(time.Second)
	}
	if in.TrashedAt != nil {
		trashed = in.TrashedAt.UTC().Truncate(time.Second)
	}
	if in.MetaStatus == "" {
		in.MetaStatus = AssetMetaPending
	}
	if !validAssetLicense(in.LicenseType) {
		in.LicenseType = AssetLicenseUnknown
	}

	tx, err := s.db().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	_, err = tx.Exec(`
		INSERT INTO assets (`+assetSelectCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			source_id=excluded.source_id, object_key=excluded.object_key, kind=excluded.kind,
			title=excluded.title, filename=excluded.filename, mime_type=excluded.mime_type,
			size_bytes=excluded.size_bytes, sha256=excluded.sha256, etag=excluded.etag,
			remote_modified_at=excluded.remote_modified_at, width=excluded.width, height=excluded.height,
			aspect_ratio=excluded.aspect_ratio, duration_ms=excluded.duration_ms, fps=excluded.fps,
			video_codec=excluded.video_codec, audio_codec=excluded.audio_codec, bitrate=excluded.bitrate,
			dominant_color=excluded.dominant_color, meta_status=excluded.meta_status, meta_json=excluded.meta_json,
			ai_summary=excluded.ai_summary, ai_ocr=excluded.ai_ocr, license_type=excluded.license_type,
			license_source_url=excluded.license_source_url, license_source_name=excluded.license_source_name,
			attribution_text=excluded.attribution_text, note=excluded.note, rating=excluded.rating,
			favorite=excluded.favorite, origin=excluded.origin, trashed_at=excluded.trashed_at,
			created_at=excluded.created_at, updated_at=excluded.updated_at
	`, id, in.SourceID, NormalizeAssetObjectKey(in.ObjectKey), in.Kind, in.Title, in.Filename, in.MimeType, in.SizeBytes,
		in.SHA256, in.ETag, remMod, in.Width, in.Height, in.AspectRatio, in.DurationMs, in.FPS,
		in.VideoCodec, in.AudioCodec, in.Bitrate, in.DominantColor, in.MetaStatus, string(metaBytes),
		in.AISummary, in.AIOCR, in.LicenseType, in.LicenseSourceURL, in.LicenseSourceName,
		in.AttributionText, in.Note, in.Rating, boolToInt(in.Favorite), in.Origin, trashed, created, now)
	if err != nil {
		return err
	}
	_, _ = tx.Exec(`DELETE FROM asset_item_tags WHERE asset_id=?`, id)
	for _, tid := range dedupStrings(in.TagIDs) {
		_, _ = tx.Exec(`INSERT OR IGNORE INTO asset_item_tags (asset_id, tag_id) VALUES (?, ?)`, id, tid)
	}
	if err := upsertAssetFTSTx(tx, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) SyncDeleteAsset(id string) error {
	tx, err := s.db().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, _ = tx.Exec(`DELETE FROM asset_item_tags WHERE asset_id=?`, id)
	_, _ = tx.Exec(`DELETE FROM asset_local_status WHERE asset_id=?`, id)
	_, _ = tx.Exec(`DELETE FROM assets_fts WHERE asset_id=?`, id)
	_, err = tx.Exec(`DELETE FROM assets WHERE id=?`, id)
	if err != nil {
		return err
	}
	return tx.Commit()
}

// ---------- Tag Groups ----------

func (s *Store) ListAssetTagGroupsForSync() (map[string]AssetTagGroupSync, []string, error) {
	rows, err := s.db().Query(`SELECT id, name, color, sort_order, created_at FROM asset_tag_groups ORDER BY id ASC`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	m := map[string]AssetTagGroupSync{}
	var order []string
	for rows.Next() {
		var id string
		var g AssetTagGroupSync
		if err := rows.Scan(&id, &g.Name, &g.Color, &g.SortOrder, &g.CreatedAt); err != nil {
			return nil, nil, err
		}
		g.CreatedAt = g.CreatedAt.UTC().Truncate(time.Second)
		m[id] = g
		order = append(order, id)
	}
	return m, order, rows.Err()
}

func (s *Store) GetAssetTagGroupForSync(id string) (AssetTagGroupSync, bool, error) {
	var g AssetTagGroupSync
	err := s.db().QueryRow(`SELECT name, color, sort_order, created_at FROM asset_tag_groups WHERE id=?`, id).
		Scan(&g.Name, &g.Color, &g.SortOrder, &g.CreatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			return g, false, nil
		}
		return g, false, err
	}
	g.CreatedAt = g.CreatedAt.UTC().Truncate(time.Second)
	return g, true, nil
}

func (s *Store) SyncUpsertAssetTagGroup(id string, g AssetTagGroupSync) error {
	created := g.CreatedAt.UTC().Truncate(time.Second)
	if created.IsZero() {
		created = time.Now().UTC().Truncate(time.Second)
	}
	now := time.Now().UTC().Truncate(time.Second)
	_, err := s.db().Exec(`
		INSERT INTO asset_tag_groups (id, name, color, sort_order, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, color=excluded.color, sort_order=excluded.sort_order, created_at=excluded.created_at, updated_at=excluded.updated_at
	`, id, g.Name, g.Color, g.SortOrder, created, now)
	return err
}

func (s *Store) SyncDeleteAssetTagGroup(id string) error {
	_, err := s.db().Exec(`DELETE FROM asset_tag_groups WHERE id=?`, id)
	return err
}

// ---------- Tags ----------

func (s *Store) ListAssetTagsForSync() (map[string]AssetTagSync, []string, error) {
	rows, err := s.db().Query(`SELECT id, group_id, name, color, sort_order, created_at FROM asset_tags ORDER BY id ASC`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	m := map[string]AssetTagSync{}
	var order []string
	for rows.Next() {
		var id string
		var t AssetTagSync
		if err := rows.Scan(&id, &t.GroupID, &t.Name, &t.Color, &t.SortOrder, &t.CreatedAt); err != nil {
			return nil, nil, err
		}
		t.CreatedAt = t.CreatedAt.UTC().Truncate(time.Second)
		m[id] = t
		order = append(order, id)
	}
	return m, order, rows.Err()
}

func (s *Store) GetAssetTagForSync(id string) (AssetTagSync, bool, error) {
	var t AssetTagSync
	err := s.db().QueryRow(`SELECT group_id, name, color, sort_order, created_at FROM asset_tags WHERE id=?`, id).
		Scan(&t.GroupID, &t.Name, &t.Color, &t.SortOrder, &t.CreatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			return t, false, nil
		}
		return t, false, err
	}
	t.CreatedAt = t.CreatedAt.UTC().Truncate(time.Second)
	return t, true, nil
}

func (s *Store) SyncUpsertAssetTag(id string, t AssetTagSync) error {
	created := t.CreatedAt.UTC().Truncate(time.Second)
	if created.IsZero() {
		created = time.Now().UTC().Truncate(time.Second)
	}
	now := time.Now().UTC().Truncate(time.Second)
	_, err := s.db().Exec(`
		INSERT INTO asset_tags (id, group_id, name, color, sort_order, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET group_id=excluded.group_id, name=excluded.name, color=excluded.color, sort_order=excluded.sort_order, created_at=excluded.created_at, updated_at=excluded.updated_at
	`, id, t.GroupID, t.Name, t.Color, t.SortOrder, created, now)
	return err
}

func (s *Store) SyncDeleteAssetTag(id string) error {
	_, _ = s.db().Exec(`DELETE FROM asset_item_tags WHERE tag_id=?`, id)
	_, err := s.db().Exec(`DELETE FROM asset_tags WHERE id=?`, id)
	return err
}

// ---------- Collections ----------

func (s *Store) listCollectionItemsForSync(collID string) []AssetCollectionItemSync {
	out := []AssetCollectionItemSync{}
	rows, err := s.db().Query(`SELECT asset_id, sort_order, note, added_at FROM asset_collection_items WHERE collection_id=? ORDER BY asset_id ASC`, collID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var it AssetCollectionItemSync
		if rows.Scan(&it.AssetID, &it.SortOrder, &it.Note, &it.AddedAt) == nil {
			it.AddedAt = it.AddedAt.UTC().Truncate(time.Second)
			out = append(out, it)
		}
	}
	return out
}

func (s *Store) ListAssetCollectionsForSync() (map[string]AssetCollectionSync, []string, error) {
	itemMap := map[string][]AssetCollectionItemSync{}
	if ir, err := s.db().Query(`SELECT collection_id, asset_id, sort_order, note, added_at FROM asset_collection_items ORDER BY collection_id ASC, asset_id ASC`); err == nil {
		for ir.Next() {
			var cid string
			var it AssetCollectionItemSync
			if ir.Scan(&cid, &it.AssetID, &it.SortOrder, &it.Note, &it.AddedAt) == nil {
				it.AddedAt = it.AddedAt.UTC().Truncate(time.Second)
				itemMap[cid] = append(itemMap[cid], it)
			}
		}
		ir.Close()
	}
	rows, err := s.db().Query(`
		SELECT id, name, description, cover_asset_id, project_id, export_profile_json, pinned, archived, sort_order, created_at
		FROM asset_collections ORDER BY id ASC
	`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	m := map[string]AssetCollectionSync{}
	var order []string
	for rows.Next() {
		var id, epRaw string
		var pinned, archived int
		var c AssetCollectionSync
		if err := rows.Scan(&id, &c.Name, &c.Description, &c.CoverAssetID, &c.ProjectID, &epRaw, &pinned, &archived, &c.SortOrder, &c.CreatedAt); err != nil {
			return nil, nil, err
		}
		c.Pinned = pinned != 0
		c.Archived = archived != 0
		c.ExportProfile = map[string]any{}
		_ = json.Unmarshal([]byte(epRaw), &c.ExportProfile)
		c.CreatedAt = c.CreatedAt.UTC().Truncate(time.Second)
		c.Items = itemMap[id]
		if c.Items == nil {
			c.Items = []AssetCollectionItemSync{}
		}
		m[id] = c
		order = append(order, id)
	}
	return m, order, rows.Err()
}

func (s *Store) GetAssetCollectionForSync(id string) (AssetCollectionSync, bool, error) {
	var epRaw string
	var pinned, archived int
	var c AssetCollectionSync
	err := s.db().QueryRow(`
		SELECT name, description, cover_asset_id, project_id, export_profile_json, pinned, archived, sort_order, created_at
		FROM asset_collections WHERE id=?
	`, id).Scan(&c.Name, &c.Description, &c.CoverAssetID, &c.ProjectID, &epRaw, &pinned, &archived, &c.SortOrder, &c.CreatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			return c, false, nil
		}
		return c, false, err
	}
	c.Pinned = pinned != 0
	c.Archived = archived != 0
	c.ExportProfile = map[string]any{}
	_ = json.Unmarshal([]byte(epRaw), &c.ExportProfile)
	c.CreatedAt = c.CreatedAt.UTC().Truncate(time.Second)
	c.Items = s.listCollectionItemsForSync(id)
	return c, true, nil
}

func (s *Store) SyncUpsertAssetCollection(id string, c AssetCollectionSync) error {
	ep := c.ExportProfile
	if ep == nil {
		ep = map[string]any{}
	}
	epRaw, _ := json.Marshal(ep)
	created := c.CreatedAt.UTC().Truncate(time.Second)
	if created.IsZero() {
		created = time.Now().UTC().Truncate(time.Second)
	}
	now := time.Now().UTC().Truncate(time.Second)
	tx, err := s.db().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`
		INSERT INTO asset_collections (id, name, description, cover_asset_id, project_id, export_profile_json, pinned, archived, sort_order, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, description=excluded.description, cover_asset_id=excluded.cover_asset_id,
			project_id=excluded.project_id, export_profile_json=excluded.export_profile_json,
			pinned=excluded.pinned, archived=excluded.archived, sort_order=excluded.sort_order,
			created_at=excluded.created_at, updated_at=excluded.updated_at
	`, id, c.Name, c.Description, c.CoverAssetID, c.ProjectID, string(epRaw), boolToInt(c.Pinned), boolToInt(c.Archived), c.SortOrder, created, now)
	if err != nil {
		return err
	}
	_, _ = tx.Exec(`DELETE FROM asset_collection_items WHERE collection_id=?`, id)
	for _, it := range c.Items {
		if strings.TrimSpace(it.AssetID) == "" {
			continue
		}
		added := it.AddedAt.UTC().Truncate(time.Second)
		if added.IsZero() {
			added = now
		}
		_, _ = tx.Exec(`INSERT OR IGNORE INTO asset_collection_items (collection_id, asset_id, sort_order, note, added_at) VALUES (?, ?, ?, ?, ?)`,
			id, it.AssetID, it.SortOrder, it.Note, added)
	}
	return tx.Commit()
}

func (s *Store) SyncDeleteAssetCollection(id string) error {
	_, _ = s.db().Exec(`DELETE FROM asset_collection_items WHERE collection_id=?`, id)
	_, err := s.db().Exec(`DELETE FROM asset_collections WHERE id=?`, id)
	return err
}

// ---------- Markers ----------

func (s *Store) ListAssetMarkersForSync() (map[string]AssetMarkerSync, []string, error) {
	rows, err := s.db().Query(`SELECT id, asset_id, start_ms, end_ms, label, color, note, created_at FROM asset_markers ORDER BY id ASC`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	m := map[string]AssetMarkerSync{}
	var order []string
	for rows.Next() {
		var id string
		var mk AssetMarkerSync
		if err := rows.Scan(&id, &mk.AssetID, &mk.StartMs, &mk.EndMs, &mk.Label, &mk.Color, &mk.Note, &mk.CreatedAt); err != nil {
			return nil, nil, err
		}
		mk.CreatedAt = mk.CreatedAt.UTC().Truncate(time.Second)
		m[id] = mk
		order = append(order, id)
	}
	return m, order, rows.Err()
}

func (s *Store) GetAssetMarkerForSync(id string) (AssetMarkerSync, bool, error) {
	var mk AssetMarkerSync
	err := s.db().QueryRow(`SELECT asset_id, start_ms, end_ms, label, color, note, created_at FROM asset_markers WHERE id=?`, id).
		Scan(&mk.AssetID, &mk.StartMs, &mk.EndMs, &mk.Label, &mk.Color, &mk.Note, &mk.CreatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			return mk, false, nil
		}
		return mk, false, err
	}
	mk.CreatedAt = mk.CreatedAt.UTC().Truncate(time.Second)
	return mk, true, nil
}

func (s *Store) SyncUpsertAssetMarker(id string, mk AssetMarkerSync) error {
	created := mk.CreatedAt.UTC().Truncate(time.Second)
	if created.IsZero() {
		created = time.Now().UTC().Truncate(time.Second)
	}
	now := time.Now().UTC().Truncate(time.Second)
	tx, err := s.db().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`
		INSERT INTO asset_markers (id, asset_id, start_ms, end_ms, label, color, note, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			asset_id=excluded.asset_id, start_ms=excluded.start_ms, end_ms=excluded.end_ms,
			label=excluded.label, color=excluded.color, note=excluded.note,
			created_at=excluded.created_at, updated_at=excluded.updated_at
	`, id, mk.AssetID, mk.StartMs, mk.EndMs, mk.Label, mk.Color, mk.Note, created, now)
	if err != nil {
		return err
	}
	_ = upsertAssetFTSTx(tx, mk.AssetID)
	return tx.Commit()
}

func (s *Store) SyncDeleteAssetMarker(id string) error {
	var assetID string
	_ = s.db().QueryRow(`SELECT asset_id FROM asset_markers WHERE id=?`, id).Scan(&assetID)
	tx, err := s.db().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`DELETE FROM asset_markers WHERE id=?`, id)
	if err != nil {
		return err
	}
	if assetID != "" {
		_ = upsertAssetFTSTx(tx, assetID)
	}
	return tx.Commit()
}

// ---------- Saved Filters ----------

func (s *Store) ListAssetSavedFiltersForSync() (map[string]AssetSavedFilterSync, []string, error) {
	rows, err := s.db().Query(`SELECT id, name, icon, query_json, sort_order, created_at FROM asset_saved_filters ORDER BY id ASC`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	m := map[string]AssetSavedFilterSync{}
	var order []string
	for rows.Next() {
		var id, qRaw string
		var f AssetSavedFilterSync
		if err := rows.Scan(&id, &f.Name, &f.Icon, &qRaw, &f.SortOrder, &f.CreatedAt); err != nil {
			return nil, nil, err
		}
		f.Query = map[string]any{}
		_ = json.Unmarshal([]byte(qRaw), &f.Query)
		f.CreatedAt = f.CreatedAt.UTC().Truncate(time.Second)
		m[id] = f
		order = append(order, id)
	}
	return m, order, rows.Err()
}

func (s *Store) GetAssetSavedFilterForSync(id string) (AssetSavedFilterSync, bool, error) {
	var qRaw string
	var f AssetSavedFilterSync
	err := s.db().QueryRow(`SELECT name, icon, query_json, sort_order, created_at FROM asset_saved_filters WHERE id=?`, id).
		Scan(&f.Name, &f.Icon, &qRaw, &f.SortOrder, &f.CreatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			return f, false, nil
		}
		return f, false, err
	}
	f.Query = map[string]any{}
	_ = json.Unmarshal([]byte(qRaw), &f.Query)
	f.CreatedAt = f.CreatedAt.UTC().Truncate(time.Second)
	return f, true, nil
}

func (s *Store) SyncUpsertAssetSavedFilter(id string, f AssetSavedFilterSync) error {
	q := f.Query
	if q == nil {
		q = map[string]any{}
	}
	qRaw, _ := json.Marshal(q)
	created := f.CreatedAt.UTC().Truncate(time.Second)
	if created.IsZero() {
		created = time.Now().UTC().Truncate(time.Second)
	}
	now := time.Now().UTC().Truncate(time.Second)
	_, err := s.db().Exec(`
		INSERT INTO asset_saved_filters (id, name, icon, query_json, sort_order, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, icon=excluded.icon, query_json=excluded.query_json, sort_order=excluded.sort_order, created_at=excluded.created_at, updated_at=excluded.updated_at
	`, id, f.Name, f.Icon, string(qRaw), f.SortOrder, created, now)
	return err
}

func (s *Store) SyncDeleteAssetSavedFilter(id string) error {
	_, err := s.db().Exec(`DELETE FROM asset_saved_filters WHERE id=?`, id)
	return err
}

// ---------- Ignored Keys ----------

func (s *Store) ListAssetIgnoredKeysForSync() (map[string]AssetIgnoredKeySync, []string, error) {
	rows, err := s.db().Query(`SELECT id, source_id, object_key FROM asset_ignored_keys ORDER BY id ASC`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	m := map[string]AssetIgnoredKeySync{}
	var order []string
	for rows.Next() {
		var id string
		var k AssetIgnoredKeySync
		if err := rows.Scan(&id, &k.SourceID, &k.ObjectKey); err != nil {
			return nil, nil, err
		}
		m[id] = k
		order = append(order, id)
	}
	return m, order, rows.Err()
}

func (s *Store) GetAssetIgnoredKeyForSync(id string) (AssetIgnoredKeySync, bool, error) {
	var k AssetIgnoredKeySync
	err := s.db().QueryRow(`SELECT source_id, object_key FROM asset_ignored_keys WHERE id=?`, id).Scan(&k.SourceID, &k.ObjectKey)
	if err == sql.ErrNoRows {
		return k, false, nil
	}
	return k, err == nil, err
}

func (s *Store) SyncUpsertAssetIgnoredKey(id string, k AssetIgnoredKeySync) error {
	_, err := s.db().Exec(`
		INSERT INTO asset_ignored_keys (id, source_id, object_key, created_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET source_id=excluded.source_id, object_key=excluded.object_key
	`, id, k.SourceID, NormalizeAssetObjectKey(k.ObjectKey), time.Now().UTC().Truncate(time.Second))
	return err
}

func (s *Store) SyncDeleteAssetIgnoredKey(id string) error {
	_, err := s.db().Exec(`DELETE FROM asset_ignored_keys WHERE id=?`, id)
	return err
}

// ---------- Snapshot Restore ----------

// SyncClearAssetsForRestore clears synced asset tables prior to snapshot replay while preserving
// machine-local asset_local_bindings and secret_key_enc backup map (returned to caller).
func (s *Store) SyncClearAssetsForRestore() (map[string]string, error) {
	savedSecrets := map[string]string{}
	if rows, err := s.db().Query(`SELECT id, secret_key_enc FROM asset_sources WHERE secret_key_enc != ''`); err == nil {
		for rows.Next() {
			var id, sec string
			if rows.Scan(&id, &sec) == nil {
				savedSecrets[id] = sec
			}
		}
		rows.Close()
	}
	tx, err := s.db().Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	for _, tbl := range []string{
		"asset_item_tags",
		"asset_collection_items",
		"asset_markers",
		"asset_saved_filters",
		"asset_ignored_keys",
		"asset_collections",
		"assets",
		"asset_tags",
		"asset_tag_groups",
		"asset_sources",
		"assets_fts",
	} {
		if _, err := tx.Exec(`DELETE FROM ` + tbl); err != nil {
			return nil, err
		}
	}
	return savedSecrets, tx.Commit()
}

// SyncRestoreAssetSourceSecret restores a previously preserved encrypted secret when restoring without credentials.
func (s *Store) SyncRestoreAssetSourceSecret(id, secretEnc string) error {
	if secretEnc == "" {
		return nil
	}
	_, err := s.db().Exec(`UPDATE asset_sources SET secret_key_enc=? WHERE id=? AND secret_key_enc=''`, secretEnc, id)
	return err
}
