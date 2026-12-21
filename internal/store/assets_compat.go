package store

import (
	"errors"
	"fmt"

	modassets "github.com/tp-life/dashbord/modules/assets"
)

// All Assets domain types and constants are aliased directly from standalone modules/assets.
const (
	AssetKindImage = modassets.AssetKindImage
	AssetKindVideo = modassets.AssetKindVideo
	AssetKindAudio = modassets.AssetKindAudio
	AssetKindFile  = modassets.AssetKindFile

	AssetSourceS3    = modassets.AssetSourceS3
	AssetSourceLocal = modassets.AssetSourceLocal

	AssetMetaPending = modassets.AssetMetaPending
	AssetMetaReady   = modassets.AssetMetaReady
	AssetMetaFailed  = modassets.AssetMetaFailed

	AssetLicenseOwned       = modassets.AssetLicenseOwned
	AssetLicenseCC0         = modassets.AssetLicenseCC0
	AssetLicenseCommercial  = modassets.AssetLicenseCommercial
	AssetLicenseAttribution = modassets.AssetLicenseAttribution
	AssetLicensePersonal    = modassets.AssetLicensePersonal
	AssetLicenseUnknown     = modassets.AssetLicenseUnknown
)

type (
	AssetCDNPreset        = modassets.AssetCDNPreset
	AssetSource           = modassets.AssetSource
	Asset                 = modassets.Asset
	AssetTagGroup         = modassets.AssetTagGroup
	AssetTag              = modassets.AssetTag
	AssetCollection       = modassets.AssetCollection
	AssetCollectionItem   = modassets.AssetCollectionItem
	AssetMarker           = modassets.AssetMarker
	AssetSavedFilter      = modassets.AssetSavedFilter
	AssetLocalBinding     = modassets.AssetLocalBinding
	AssetMediaCache       = modassets.AssetMediaCache
	AssetQuery            = modassets.AssetQuery
	AssetPatch            = modassets.AssetPatch
	AssetCounts           = modassets.AssetCounts
	AssetSourceSync       = modassets.AssetSourceSync
	AssetTagGroupSync     = modassets.AssetTagGroupSync
	AssetTagSync          = modassets.AssetTagSync
	AssetItemSync         = modassets.AssetItemSync
	AssetCollectionItemSync = modassets.AssetCollectionItemSync
	AssetCollectionSync   = modassets.AssetCollectionSync
	AssetMarkerSync       = modassets.AssetMarkerSync
	AssetSavedFilterSync  = modassets.AssetSavedFilterSync
	AssetDuplicateGroup   = modassets.AssetDuplicateGroup
)

func NormalizeAssetObjectKey(k string) string      { return modassets.NormalizeAssetObjectKey(k) }
func ClassifyAspectRatio(w, h int) string          { return modassets.ClassifyAspectRatio(w, h) }
func AssetTagGroupID(name string) string           { return modassets.AssetTagGroupID(name) }
func AssetTagID(name string) string           { return modassets.AssetTagID(name) }

func mapAssetErr(err error) error {
	if errors.Is(err, modassets.ErrNotFound) {
		return ErrNotFound
	}
	return err
}

// migrateAssets preserves the exact legacy flagship SQLite DDL so SchemaVersion = 27
// and internal/store/testdata/schema_fingerprint.txt remain completely unchanged.
func (s *Store) migrateAssets() error {
	ddl := `
CREATE TABLE IF NOT EXISTS asset_sources (
	id                TEXT PRIMARY KEY,
	name              TEXT NOT NULL,
	kind              TEXT NOT NULL,
	provider          TEXT NOT NULL DEFAULT '',
	endpoint          TEXT NOT NULL DEFAULT '',
	region            TEXT NOT NULL DEFAULT '',
	bucket            TEXT NOT NULL DEFAULT '',
	access_key        TEXT NOT NULL DEFAULT '',
	secret_key_enc    TEXT NOT NULL DEFAULT '',
	path_style        INTEGER NOT NULL DEFAULT 0,
	public_acl        INTEGER NOT NULL DEFAULT 0,
	public_base       TEXT NOT NULL DEFAULT '',
	allowed_prefixes  TEXT NOT NULL DEFAULT '[]',
	upload_prefix     TEXT NOT NULL DEFAULT 'assets/{yyyy}/{mm}/',
	read_only         INTEGER NOT NULL DEFAULT 0,
	cdn_presets_json  TEXT NOT NULL DEFAULT '[]',
	is_default        INTEGER NOT NULL DEFAULT 0,
	sort_order        INTEGER NOT NULL DEFAULT 0,
	created_at        DATETIME NOT NULL,
	updated_at        DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS assets (
	id                  TEXT PRIMARY KEY,
	source_id           TEXT NOT NULL,
	object_key          TEXT NOT NULL,
	kind                TEXT NOT NULL,
	title               TEXT NOT NULL DEFAULT '',
	filename            TEXT NOT NULL DEFAULT '',
	mime_type           TEXT NOT NULL DEFAULT '',
	size_bytes          INTEGER NOT NULL DEFAULT 0,
	sha256              TEXT NOT NULL DEFAULT '',
	etag                TEXT NOT NULL DEFAULT '',
	remote_modified_at  DATETIME,
	width               INTEGER NOT NULL DEFAULT 0,
	height              INTEGER NOT NULL DEFAULT 0,
	aspect_ratio        TEXT NOT NULL DEFAULT '',
	duration_ms         INTEGER NOT NULL DEFAULT 0,
	fps                 REAL NOT NULL DEFAULT 0,
	video_codec         TEXT NOT NULL DEFAULT '',
	audio_codec         TEXT NOT NULL DEFAULT '',
	bitrate             INTEGER NOT NULL DEFAULT 0,
	dominant_color      TEXT NOT NULL DEFAULT '',
	meta_status         TEXT NOT NULL DEFAULT 'pending',
	meta_json           TEXT NOT NULL DEFAULT '{}',
	ai_summary          TEXT NOT NULL DEFAULT '',
	ai_ocr              TEXT NOT NULL DEFAULT '',
	license_type        TEXT NOT NULL DEFAULT 'unknown',
	license_source_url  TEXT NOT NULL DEFAULT '',
	license_source_name TEXT NOT NULL DEFAULT '',
	attribution_text    TEXT NOT NULL DEFAULT '',
	note                TEXT NOT NULL DEFAULT '',
	rating              INTEGER NOT NULL DEFAULT 0,
	favorite            INTEGER NOT NULL DEFAULT 0,
	origin              TEXT NOT NULL DEFAULT 'upload',
	trashed_at          DATETIME,
	created_at          DATETIME NOT NULL,
	updated_at          DATETIME NOT NULL,
	UNIQUE(source_id, object_key)
);

CREATE INDEX IF NOT EXISTS idx_assets_source ON assets(source_id, trashed_at);
CREATE INDEX IF NOT EXISTS idx_assets_kind ON assets(kind, trashed_at, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_assets_sha256 ON assets(sha256) WHERE sha256 != '';
CREATE INDEX IF NOT EXISTS idx_assets_aspect ON assets(aspect_ratio) WHERE aspect_ratio != '';

CREATE TABLE IF NOT EXISTS asset_tag_groups (
	id          TEXT PRIMARY KEY,
	name        TEXT NOT NULL,
	color       TEXT NOT NULL DEFAULT '',
	sort_order  INTEGER NOT NULL DEFAULT 0,
	created_at  DATETIME NOT NULL,
	updated_at  DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS asset_tags (
	id          TEXT PRIMARY KEY,
	group_id    TEXT NOT NULL DEFAULT '',
	name        TEXT NOT NULL,
	color       TEXT NOT NULL DEFAULT '',
	sort_order  INTEGER NOT NULL DEFAULT 0,
	created_at  DATETIME NOT NULL,
	updated_at  DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS asset_item_tags (
	asset_id TEXT NOT NULL,
	tag_id   TEXT NOT NULL,
	PRIMARY KEY (asset_id, tag_id)
);
CREATE INDEX IF NOT EXISTS idx_asset_item_tags_tag ON asset_item_tags(tag_id);

CREATE TABLE IF NOT EXISTS asset_collections (
	id                  TEXT PRIMARY KEY,
	name                TEXT NOT NULL,
	description         TEXT NOT NULL DEFAULT '',
	cover_asset_id      TEXT NOT NULL DEFAULT '',
	project_id          TEXT NOT NULL DEFAULT '',
	export_profile_json TEXT NOT NULL DEFAULT '{}',
	pinned              INTEGER NOT NULL DEFAULT 0,
	archived            INTEGER NOT NULL DEFAULT 0,
	sort_order          INTEGER NOT NULL DEFAULT 0,
	created_at          DATETIME NOT NULL,
	updated_at          DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS asset_collection_items (
	collection_id TEXT NOT NULL,
	asset_id      TEXT NOT NULL,
	sort_order    INTEGER NOT NULL DEFAULT 0,
	note          TEXT NOT NULL DEFAULT '',
	added_at      DATETIME NOT NULL,
	PRIMARY KEY (collection_id, asset_id)
);
CREATE INDEX IF NOT EXISTS idx_asset_collection_items_asset ON asset_collection_items(asset_id);

CREATE TABLE IF NOT EXISTS asset_markers (
	id          TEXT PRIMARY KEY,
	asset_id    TEXT NOT NULL,
	start_ms    INTEGER NOT NULL,
	end_ms      INTEGER NOT NULL DEFAULT 0,
	label       TEXT NOT NULL DEFAULT '',
	color       TEXT NOT NULL DEFAULT '',
	note        TEXT NOT NULL DEFAULT '',
	created_at  DATETIME NOT NULL,
	updated_at  DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_asset_markers_asset ON asset_markers(asset_id, start_ms);

CREATE TABLE IF NOT EXISTS asset_saved_filters (
	id          TEXT PRIMARY KEY,
	name        TEXT NOT NULL,
	icon        TEXT NOT NULL DEFAULT '',
	query_json  TEXT NOT NULL DEFAULT '{}',
	sort_order  INTEGER NOT NULL DEFAULT 0,
	created_at  DATETIME NOT NULL,
	updated_at  DATETIME NOT NULL
);

-- Machine-local tables (explicitly excluded from multi-device sync).
CREATE TABLE IF NOT EXISTS asset_local_bindings (
	source_id           TEXT PRIMARY KEY,
	local_root_path     TEXT NOT NULL DEFAULT '',
	default_export_dir  TEXT NOT NULL DEFAULT '',
	last_scan_at        DATETIME,
	last_scan_summary   TEXT NOT NULL DEFAULT '{}',
	updated_at          DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS asset_local_status (
	asset_id       TEXT PRIMARY KEY,
	remote_missing INTEGER NOT NULL DEFAULT 0,
	checked_at     DATETIME NOT NULL
);

CREATE VIRTUAL TABLE IF NOT EXISTS assets_fts USING fts5(
	asset_id UNINDEXED,
	title,
	filename,
	note,
	ai_summary,
	ai_ocr,
	license_source_name,
	attribution_text,
	markers_text,
	tokenize='unicode61'
);
`
	if _, err := s.db.Exec(ddl); err != nil {
		return fmt.Errorf("migrate assets: %w", err)
	}
	return nil
}

// AssetsStore returns a standalone *modassets.Store bound to the flagship Workbench store.
func (s *Store) AssetsStore() *modassets.Store {
	wb, err := s.WorkbenchStore()
	if err != nil {
		panic("AssetsStore: " + err.Error())
	}
	return modassets.NewStore(wb)
}

// ---------- Thin compatibility forwarders to modules/assets ----------

func (s *Store) ListAssetSources() ([]AssetSource, error) {
	return s.AssetsStore().ListAssetSources()
}
func (s *Store) GetAssetSource(id string, includeSecret bool) (AssetSource, error) {
	src, err := s.AssetsStore().GetAssetSource(id, includeSecret)
	return src, mapAssetErr(err)
}
func (s *Store) CreateAssetSource(in AssetSource) (AssetSource, error) {
	return s.AssetsStore().CreateAssetSource(in)
}
func (s *Store) UpdateAssetSource(id string, in AssetSource) (AssetSource, error) {
	src, err := s.AssetsStore().UpdateAssetSource(id, in)
	return src, mapAssetErr(err)
}
func (s *Store) DeleteAssetSource(id string, purgeIndex bool) error {
	return mapAssetErr(s.AssetsStore().DeleteAssetSource(id, purgeIndex))
}
func (s *Store) GetAssetLocalBinding(sourceID string) (AssetLocalBinding, error) {
	b, err := s.AssetsStore().GetAssetLocalBinding(sourceID)
	return b, mapAssetErr(err)
}
func (s *Store) SaveAssetLocalBinding(b AssetLocalBinding) error {
	return s.AssetsStore().SaveAssetLocalBinding(b)
}
func (s *Store) UpsertAsset(in Asset, tagIDs []string) (Asset, bool, error) {
	return s.AssetsStore().UpsertAsset(in, tagIDs)
}
func (s *Store) GetAsset(id string) (Asset, error) {
	a, err := s.AssetsStore().GetAsset(id)
	return a, mapAssetErr(err)
}
func (s *Store) ListAssets(q AssetQuery) ([]Asset, int, error) {
	return s.AssetsStore().ListAssets(q)
}
func (s *Store) UpdateAsset(id string, patch AssetPatch) (Asset, error) {
	a, err := s.AssetsStore().UpdateAsset(id, patch)
	return a, mapAssetErr(err)
}
func (s *Store) TrashAsset(id string) error {
	return mapAssetErr(s.AssetsStore().TrashAsset(id))
}
func (s *Store) RestoreAsset(id string) error {
	return mapAssetErr(s.AssetsStore().RestoreAsset(id))
}
func (s *Store) HardDeleteAsset(id string) error {
	return mapAssetErr(s.AssetsStore().HardDeleteAsset(id))
}
func (s *Store) GetAssetCounts() (AssetCounts, error) {
	return s.AssetsStore().GetAssetCounts()
}
func (s *Store) CreateAssetTagGroup(name, color string, sortOrder int) (AssetTagGroup, error) {
	return s.AssetsStore().CreateAssetTagGroup(name, color, sortOrder)
}
func (s *Store) ListAssetTagGroups() ([]AssetTagGroup, error) {
	return s.AssetsStore().ListAssetTagGroups()
}
func (s *Store) CreateAssetTag(groupID, name, color string, sortOrder int) (AssetTag, error) {
	return s.AssetsStore().CreateAssetTag(groupID, name, color, sortOrder)
}
func (s *Store) ListAssetTags() ([]AssetTag, error) {
	return s.AssetsStore().ListAssetTags()
}
func (s *Store) CreateAssetCollection(in AssetCollection) (AssetCollection, error) {
	return s.AssetsStore().CreateAssetCollection(in)
}
func (s *Store) ListAssetCollections() ([]AssetCollection, error) {
	return s.AssetsStore().ListAssetCollections()
}
func (s *Store) ListAssetCollectionItems(collectionID string) ([]AssetCollectionItem, error) {
	return s.AssetsStore().ListAssetCollectionItems(collectionID)
}
func (s *Store) AddAssetsToCollection(collectionID string, assetIDs []string) error {
	return s.AssetsStore().AddAssetsToCollection(collectionID, assetIDs)
}
func (s *Store) CreateAssetMarker(in AssetMarker) (AssetMarker, error) {
	return s.AssetsStore().CreateAssetMarker(in)
}
func (s *Store) ListAssetMarkers(assetID string) ([]AssetMarker, error) {
	return s.AssetsStore().ListAssetMarkers(assetID)
}
func (s *Store) DeleteAssetMarker(id string) error {
	return mapAssetErr(s.AssetsStore().DeleteAssetMarker(id))
}
func (s *Store) CreateAssetSavedFilter(in AssetSavedFilter) (AssetSavedFilter, error) {
	return s.AssetsStore().CreateAssetSavedFilter(in)
}
func (s *Store) UpsertAssetMediaCache(c AssetMediaCache) error {
	return s.AssetsStore().UpsertAssetMediaCache(c)
}
func (s *Store) GetAssetMediaCache(assetID string) (AssetMediaCache, error) {
	c, err := s.AssetsStore().GetAssetMediaCache(assetID)
	return c, mapAssetErr(err)
}
func (s *Store) MergeDuplicateAssets(keepID string, dropIDs []string, permanent bool) (Asset, []Asset, error) {
	return s.AssetsStore().MergeDuplicateAssets(keepID, dropIDs, permanent)
}
