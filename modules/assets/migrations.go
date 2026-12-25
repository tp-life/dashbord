package assets

import (
	"github.com/tp-life/workbench/module"
)

// Migrations returns the standalone SQLite schema migrations for the assets module.
func Migrations() []module.Migration {
	return []module.Migration{
		{
			Version: 1,
			UpSQL: `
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
`,
			// Regenerable caches (cache.db in the flagship; see module.Migration.CacheUpSQL).
			CacheUpSQL: `
CREATE TABLE IF NOT EXISTS asset_media_cache (
	asset_id         TEXT PRIMARY KEY,
	fingerprint      TEXT NOT NULL DEFAULT '',
	thumb_rel        TEXT NOT NULL DEFAULT '',
	sprite_rel       TEXT NOT NULL DEFAULT '',
	sprite_meta_json TEXT NOT NULL DEFAULT '{}',
	waveform_json    TEXT NOT NULL DEFAULT '[]',
	byte_size        INTEGER NOT NULL DEFAULT 0,
	last_accessed_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_asset_media_cache_lru ON asset_media_cache(last_accessed_at);
`,
		},
		{
			Version: 2,
			UpSQL: `
-- Objects removed from the index whose file stays in storage: scans skip them (synced).
-- id = AssetSyncID(source_id, object_key).
CREATE TABLE IF NOT EXISTS asset_ignored_keys (
	id         TEXT PRIMARY KEY,
	source_id  TEXT NOT NULL,
	object_key TEXT NOT NULL,
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_asset_ignored_keys_source ON asset_ignored_keys(source_id);

-- Machine-local columns excluded from multi-device sync:
-- local_fp describes the copy of the file on this disk;
-- auto_scan_minutes and last_scan_error describe scheduled scans of this device.
ALTER TABLE asset_local_status ADD COLUMN local_fp TEXT NOT NULL DEFAULT '';
ALTER TABLE asset_local_bindings ADD COLUMN auto_scan_minutes INTEGER NOT NULL DEFAULT 0;
ALTER TABLE asset_local_bindings ADD COLUMN last_scan_error TEXT NOT NULL DEFAULT '';
`,
			CacheUpSQL: `
-- Perceptual 64-bit dHash cache for similar image search (regenerable cache, never synced).
CREATE TABLE IF NOT EXISTS asset_image_hashes (
	asset_id    TEXT PRIMARY KEY,
	fingerprint TEXT NOT NULL DEFAULT '',
	dhash       INTEGER NOT NULL,
	updated_at  INTEGER NOT NULL
);
`,
		},
	}
}
