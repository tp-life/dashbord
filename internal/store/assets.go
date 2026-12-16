package store

// 素材中心 (assets) store layer.
//
// Multi-device sync (AGENTS.md 1.1-2): own sync module "assets" (SyncModAssets).
// Synced: asset_sources (SecretKey gated by sync_credentials), assets (with tag ID set),
// asset_tag_groups, asset_tags, asset_collections (with items), asset_markers, asset_saved_filters.
// NOT synced: binary files (live in OSS buckets or local volumes), asset_local_bindings (machine-local
// paths/export dirs/scan cursors), asset_local_status (machine-local missing probes), assets_fts
// (regenerable), and cache.db asset_media_cache (regenerable thumbnails/sprites/waveforms).

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Asset media kinds.
const (
	AssetKindImage = "image"
	AssetKindVideo = "video"
	AssetKindAudio = "audio"
	AssetKindFile  = "file"
)

// Asset storage source kinds.
const (
	AssetSourceS3    = "s3"
	AssetSourceLocal = "local"
)

// Asset metadata probe states.
const (
	AssetMetaPending = "pending"
	AssetMetaReady   = "ready"
	AssetMetaFailed  = "failed"
)

// License types.
const (
	AssetLicenseOwned       = "owned"
	AssetLicenseCC0         = "cc0"
	AssetLicenseCommercial  = "commercial"
	AssetLicenseAttribution = "attribution"
	AssetLicensePersonal    = "personal"
	AssetLicenseUnknown     = "unknown"
)

// AssetCDNPreset describes one named URL transformation preset attached to an OSS source.
type AssetCDNPreset struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Suffix     string `json:"suffix"`                // e.g. "?x-oss-process=image/format,webp" or full template containing "{key}"
	KindFilter string `json:"kind_filter,omitempty"` // "" | "image" | "video"
	IsThumb    bool   `json:"is_thumb,omitempty"`
}

// AssetSource represents one S3/OSS bucket or one logical local media volume.
type AssetSource struct {
	ID              string           `json:"id"`
	Name            string           `json:"name"`
	Kind            string           `json:"kind"`     // s3 | local
	Provider        string           `json:"provider"` // aws | r2 | cos | oss | kodo | minio | custom | local
	Endpoint        string           `json:"endpoint"`
	Region          string           `json:"region"`
	Bucket          string           `json:"bucket"`
	AccessKey       string           `json:"access_key"`
	SecretKey       string           `json:"secret_key,omitempty"`
	HasSecret       bool             `json:"has_secret"`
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
	UpdatedAt       time.Time        `json:"updated_at"`

	// Machine-local fields (populated on read from asset_local_bindings / counts; NEVER synced).
	LocalRootPath    string     `json:"local_root_path,omitempty"`
	DefaultExportDir string     `json:"default_export_dir,omitempty"`
	LastScanAt       *time.Time `json:"last_scan_at,omitempty"`
	LastScanError    string     `json:"last_scan_error,omitempty"`
	AutoScanMinutes  int        `json:"auto_scan_minutes,omitempty"`
	AssetCount       int        `json:"asset_count,omitempty"`
	TotalBytes       int64      `json:"total_bytes,omitempty"`
}

// AssetLocalBinding holds machine-local directory paths and scan state for a source (NOT synced).
type AssetLocalBinding struct {
	SourceID         string     `json:"source_id"`
	LocalRootPath    string     `json:"local_root_path"`
	DefaultExportDir string     `json:"default_export_dir"`
	LastScanAt       *time.Time `json:"last_scan_at,omitempty"`
	LastScanSummary  string     `json:"last_scan_summary,omitempty"`
	LastScanError    string     `json:"last_scan_error,omitempty"`
	AutoScanMinutes  int        `json:"auto_scan_minutes,omitempty"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// Asset represents one indexed creative media asset.
type Asset struct {
	ID                string         `json:"id"`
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
	CreatedAt         time.Time      `json:"created_at"`
	UpdatedAt         time.Time      `json:"updated_at"`

	// Hydrated fields for API responses.
	TagIDs        []string `json:"tag_ids"`
	CollectionIDs []string `json:"collection_ids,omitempty"`
	MarkerCount   int      `json:"marker_count,omitempty"`
	RemoteMissing bool     `json:"remote_missing,omitempty"`
	LocalFP       string   `json:"-"` // machine-local size:mtime fingerprint, NEVER synced
	HasThumb      bool     `json:"has_thumb,omitempty"`
	HasSprite     bool     `json:"has_sprite,omitempty"`
	HasWaveform   bool     `json:"has_waveform,omitempty"`
}

// AssetTagGroup is one dimension/group for organizing tags (e.g. 用途/情绪/风格/场景).
type AssetTagGroup struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Color     string    `json:"color"`
	SortOrder int       `json:"sort_order"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// AssetTag is one tag optionally belonging to a group.
type AssetTag struct {
	ID        string    `json:"id"`
	GroupID   string    `json:"group_id"`
	Name      string    `json:"name"`
	Color     string    `json:"color"`
	SortOrder int       `json:"sort_order"`
	Count     int       `json:"count,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// AssetCollection is a many-to-many virtual album / project material pack.
type AssetCollection struct {
	ID            string         `json:"id"`
	Name          string         `json:"name"`
	Description   string         `json:"description"`
	CoverAssetID  string         `json:"cover_asset_id"`
	ProjectID     string         `json:"project_id"`
	ExportProfile map[string]any `json:"export_profile"`
	Pinned        bool           `json:"pinned"`
	Archived      bool           `json:"archived"`
	SortOrder     int            `json:"sort_order"`
	ItemCount     int            `json:"item_count,omitempty"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`
}

// AssetCollectionItem is one asset's membership inside a collection.
type AssetCollectionItem struct {
	CollectionID string    `json:"collection_id"`
	AssetID      string    `json:"asset_id"`
	SortOrder    int       `json:"sort_order"`
	Note         string    `json:"note"`
	AddedAt      time.Time `json:"added_at"`
}

// AssetMarker marks a point or In/Out timecode span on a video/audio asset.
type AssetMarker struct {
	ID        string    `json:"id"`
	AssetID   string    `json:"asset_id"`
	StartMs   int64     `json:"start_ms"`
	EndMs     int64     `json:"end_ms"`
	Label     string    `json:"label"`
	Color     string    `json:"color"`
	Note      string    `json:"note"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// AssetSavedFilter stores a reusable smart filter query.
type AssetSavedFilter struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Icon      string         `json:"icon"`
	Query     map[string]any `json:"query"`
	SortOrder int            `json:"sort_order"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
}

// AssetSavedFilterPatch is a partial update; nil fields stay as they are.
type AssetSavedFilterPatch struct {
	Name  *string        `json:"name"`
	Query map[string]any `json:"query"`
}

// AssetMediaCache describes locally cached regenerable preview artifacts (in cache.db).
type AssetMediaCache struct {
	AssetID        string `json:"asset_id"`
	Fingerprint    string `json:"fingerprint"`
	ThumbRel       string `json:"thumb_rel"`
	SpriteRel      string `json:"sprite_rel"`
	SpriteMetaJSON string `json:"sprite_meta_json"`
	WaveformJSON   string `json:"waveform_json"`
	ByteSize       int64  `json:"byte_size"`
	LastAccessedAt int64  `json:"last_accessed_at"`
}

// AssetQuery holds list/search filter criteria.
type AssetQuery struct {
	Q            string
	Kind         string
	SourceID     string
	Prefix       string // literal, case-sensitive start of the object key
	DirectOnly   bool   // only files directly under Prefix, not in its subfolders
	TagIDs       []string
	CollectionID string
	AspectRatio  string
	Color        string
	LicenseType  string
	Rating       *int // exact match 0..5 when non-nil
	MinRating    int  // minimum rating 1..5 when > 0
	DurMinMs     int64
	DurMaxMs     int64
	Untagged     bool
	Favorite     bool
	Trashed      bool
	Missing      bool   // the last scan on this device did not find the file
	Sort         string // created_desc | updated_desc | size_desc | duration_desc | rating_desc | title_asc | collection (its own order, needs CollectionID)
	Limit        int    // 0 = 60 per page, capped at AssetPageMax; AllAssets = no limit
	Offset       int
}

const (
	// AllAssets as AssetQuery.Limit returns every match, for exports and other whole-set work.
	AllAssets = -1
	// AssetPageMax is the largest page one query returns.
	AssetPageMax = 500
)

// AssetCounts summarizes sidebar counts.
type AssetCounts struct {
	All      int            `json:"all"`
	Favorite int            `json:"favorite"`
	Untagged int            `json:"untagged"`
	Trashed  int            `json:"trashed"`
	Missing  int            `json:"missing"` // as seen by this device, never synced
	ByKind   map[string]int `json:"by_kind"`
}

// AssetPatch describes a partial update to an Asset.
type AssetPatch struct {
	Title             *string         `json:"title"`
	Note              *string         `json:"note"`
	Rating            *int            `json:"rating"`
	Favorite          *bool           `json:"favorite"`
	LicenseType       *string         `json:"license_type"`
	LicenseSourceURL  *string         `json:"license_source_url"`
	LicenseSourceName *string         `json:"license_source_name"`
	AttributionText   *string         `json:"attribution_text"`
	AISummary         *string         `json:"ai_summary"`
	AIOCR             *string         `json:"ai_ocr"`
	TagIDs            *[]string       `json:"tag_ids"`
	Meta              *map[string]any `json:"meta"`
}

// AssetProbeUpdate updates extracted technical media metadata.
type AssetProbeUpdate struct {
	SHA256        string
	MimeType      string
	Width         int
	Height        int
	AspectRatio   string
	DurationMs    int64
	FPS           float64
	VideoCodec    string
	AudioCodec    string
	Bitrate       int64
	DominantColor string
	MetaStatus    string
	MetaMerge     map[string]any
}

// Deterministic sync IDs.

// NormalizeAssetObjectKey converts an S3 key or relative path to canonical slash form without leading slash.
func NormalizeAssetObjectKey(key string) string {
	k := strings.ReplaceAll(strings.TrimSpace(key), "\\", "/")
	k = strings.TrimLeft(k, "/")
	if k == "" {
		return ""
	}
	cleaned := path.Clean("/" + k)
	return strings.TrimLeft(cleaned, "/")
}

// AssetSyncID returns the deterministic UUIDv5 for (sourceID, objectKey) so offline scans on
// two devices converge to the exact same asset ID.
func AssetSyncID(sourceID, objectKey string) string {
	return SyncDeterministicUUID5("asset", strings.TrimSpace(sourceID), NormalizeAssetObjectKey(objectKey))
}

// AssetTagGroupID returns the deterministic UUIDv5 for a tag group name.
func AssetTagGroupID(name string) string {
	return SyncDeterministicUUID5("asset-tag-group", NormalizeTagName(name))
}

// AssetTagID returns the deterministic UUIDv5 for a tag name.
func AssetTagID(name string) string {
	return SyncDeterministicUUID5("asset-tag", NormalizeTagName(name))
}

// AllowsKey reports whether objectKey falls inside the source's AllowedPrefixes whitelist.
func (src AssetSource) AllowsKey(objectKey string) bool {
	if len(src.AllowedPrefixes) == 0 {
		return true
	}
	k := NormalizeAssetObjectKey(objectKey)
	for _, raw := range src.AllowedPrefixes {
		p := strings.TrimLeft(strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/")), "/")
		if p == "" {
			return true
		}
		if !strings.HasSuffix(p, "/") {
			p += "/"
		}
		if strings.HasPrefix(k, p) || k+"/" == p {
			return true
		}
	}
	return false
}

// ClassifyAspectRatio maps pixel dimensions to standard creative aspect ratio buckets.
func ClassifyAspectRatio(w, h int) string {
	if w <= 0 || h <= 0 {
		return ""
	}
	r := float64(w) / float64(h)
	type bucket struct {
		name string
		val  float64
	}
	buckets := []bucket{
		{"16:9", 16.0 / 9.0},
		{"9:16", 9.0 / 16.0},
		{"1:1", 1.0},
		{"4:3", 4.0 / 3.0},
		{"3:4", 3.0 / 4.0},
		{"21:9", 21.0 / 9.0},
	}
	for _, b := range buckets {
		if math.Abs(r-b.val)/b.val <= 0.08 {
			return b.name
		}
	}
	return "other"
}

// InferAssetKind guesses media kind from filename extension or MIME type.
func InferAssetKind(filename, mimeType string) string {
	mt := strings.ToLower(strings.TrimSpace(mimeType))
	switch {
	case strings.HasPrefix(mt, "image/"):
		return AssetKindImage
	case strings.HasPrefix(mt, "video/"):
		return AssetKindVideo
	case strings.HasPrefix(mt, "audio/"):
		return AssetKindAudio
	}
	ext := strings.ToLower(path.Ext(filename))
	switch ext {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".avif", ".heic", ".heif", ".svg", ".bmp", ".tiff", ".tif":
		return AssetKindImage
	case ".mp4", ".mov", ".mkv", ".webm", ".m4v", ".avi", ".flv", ".ts", ".m2ts":
		return AssetKindVideo
	case ".mp3", ".wav", ".flac", ".m4a", ".ogg", ".aac", ".opus", ".aiff", ".wma":
		return AssetKindAudio
	default:
		return AssetKindFile
	}
}

func validAssetKind(k string) bool {
	return k == AssetKindImage || k == AssetKindVideo || k == AssetKindAudio || k == AssetKindFile
}

func validAssetLicense(l string) bool {
	switch l {
	case AssetLicenseOwned, AssetLicenseCC0, AssetLicenseCommercial, AssetLicenseAttribution, AssetLicensePersonal, AssetLicenseUnknown:
		return true
	}
	return false
}

// ---------- Migration ----------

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

-- Objects removed from the index whose file stays in storage: scans skip them (synced).
-- id = AssetSyncID(source_id, object_key).
CREATE TABLE IF NOT EXISTS asset_ignored_keys (
	id         TEXT PRIMARY KEY,
	source_id  TEXT NOT NULL,
	object_key TEXT NOT NULL,
	created_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_asset_ignored_keys_source ON asset_ignored_keys(source_id);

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
	// Machine-local columns (schema 22), excluded from sync like their tables: local_fp describes the
	// copy of the file on this disk, auto_scan_minutes / last_scan_error the scans of this device.
	for _, c := range [][3]string{
		{"asset_local_status", "local_fp", "TEXT NOT NULL DEFAULT ''"},
		{"asset_local_bindings", "auto_scan_minutes", "INTEGER NOT NULL DEFAULT 0"},
		{"asset_local_bindings", "last_scan_error", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := s.ensureColumn(c[0], c[1], c[2]); err != nil {
			return fmt.Errorf("migrate assets: %w", err)
		}
	}
	return nil
}

// ---------- Asset Sources ----------

func normalizeAllowedPrefixes(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, raw := range in {
		p := strings.TrimLeft(strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/")), "/")
		if p == "" {
			continue
		}
		if !strings.HasSuffix(p, "/") {
			p += "/"
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func normalizeCDNPresets(in []AssetCDNPreset) []AssetCDNPreset {
	out := make([]AssetCDNPreset, 0, len(in))
	for _, p := range in {
		name := strings.TrimSpace(p.Name)
		suf := strings.TrimSpace(p.Suffix)
		if name == "" || suf == "" {
			continue
		}
		id := strings.TrimSpace(p.ID)
		if id == "" {
			id = uuid.NewString()
		}
		out = append(out, AssetCDNPreset{
			ID:         id,
			Name:       name,
			Suffix:     suf,
			KindFilter: strings.TrimSpace(p.KindFilter),
			IsThumb:    p.IsThumb,
		})
	}
	return out
}

func (s *Store) scanAssetSource(row interface{ Scan(...any) error }, decryptSecret bool) (AssetSource, error) {
	var src AssetSource
	var secretEnc, prefixesJSON, presetsJSON string
	var pathStyle, publicACL, readOnly, isDef int
	err := row.Scan(
		&src.ID, &src.Name, &src.Kind, &src.Provider, &src.Endpoint, &src.Region, &src.Bucket,
		&src.AccessKey, &secretEnc, &pathStyle, &publicACL, &src.PublicBase,
		&prefixesJSON, &src.UploadPrefix, &readOnly, &presetsJSON, &isDef, &src.SortOrder,
		&src.CreatedAt, &src.UpdatedAt,
	)
	if err != nil {
		return src, err
	}
	src.PathStyle = pathStyle != 0
	src.PublicACL = publicACL != 0
	src.ReadOnly = readOnly != 0
	src.IsDefault = isDef != 0
	src.HasSecret = secretEnc != ""
	if decryptSecret && secretEnc != "" {
		if plain, decErr := s.cipher.Decrypt(secretEnc); decErr == nil {
			src.SecretKey = plain
		}
	}
	_ = json.Unmarshal([]byte(prefixesJSON), &src.AllowedPrefixes)
	if src.AllowedPrefixes == nil {
		src.AllowedPrefixes = []string{}
	}
	_ = json.Unmarshal([]byte(presetsJSON), &src.CDNPresets)
	if src.CDNPresets == nil {
		src.CDNPresets = []AssetCDNPreset{}
	}
	return src, nil
}

// ListAssetSources returns all configured storage sources with local binding & usage counts attached (SecretKey omitted).
func (s *Store) ListAssetSources() ([]AssetSource, error) {
	rows, err := s.db.Query(`
		SELECT id, name, kind, provider, endpoint, region, bucket, access_key, secret_key_enc,
		       path_style, public_acl, public_base, allowed_prefixes, upload_prefix, read_only,
		       cdn_presets_json, is_default, sort_order, created_at, updated_at
		FROM asset_sources
		ORDER BY sort_order ASC, created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AssetSource{}
	for rows.Next() {
		src, err := s.scanAssetSource(rows, false)
		if err != nil {
			return nil, err
		}
		out = append(out, src)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	bindings, _ := s.ListAssetLocalBindings()
	counts, sizes := s.assetSourceStats()
	for i := range out {
		if b, ok := bindings[out[i].ID]; ok {
			out[i].LocalRootPath = b.LocalRootPath
			out[i].DefaultExportDir = b.DefaultExportDir
			out[i].LastScanAt = b.LastScanAt
			out[i].LastScanError = b.LastScanError
			out[i].AutoScanMinutes = b.AutoScanMinutes
		}
		out[i].AssetCount = counts[out[i].ID]
		out[i].TotalBytes = sizes[out[i].ID]
	}
	return out, nil
}

func (s *Store) assetSourceStats() (map[string]int, map[string]int64) {
	counts := map[string]int{}
	sizes := map[string]int64{}
	rows, err := s.db.Query(`SELECT source_id, COUNT(*), COALESCE(SUM(size_bytes), 0) FROM assets WHERE trashed_at IS NULL GROUP BY source_id`)
	if err != nil {
		return counts, sizes
	}
	defer rows.Close()
	for rows.Next() {
		var sid string
		var cnt int
		var sz int64
		if rows.Scan(&sid, &cnt, &sz) == nil {
			counts[sid] = cnt
			sizes[sid] = sz
		}
	}
	return counts, sizes
}

// GetAssetSource returns one source by ID; when decryptSecret is true, SecretKey is decrypted for server-side S3 calls.
func (s *Store) GetAssetSource(id string, decryptSecret bool) (AssetSource, error) {
	row := s.db.QueryRow(`
		SELECT id, name, kind, provider, endpoint, region, bucket, access_key, secret_key_enc,
		       path_style, public_acl, public_base, allowed_prefixes, upload_prefix, read_only,
		       cdn_presets_json, is_default, sort_order, created_at, updated_at
		FROM asset_sources WHERE id=?
	`, id)
	src, err := s.scanAssetSource(row, decryptSecret)
	if err != nil {
		return src, err
	}
	if b, bErr := s.GetAssetLocalBinding(id); bErr == nil {
		src.LocalRootPath = b.LocalRootPath
		src.DefaultExportDir = b.DefaultExportDir
		src.LastScanAt = b.LastScanAt
		src.LastScanError = b.LastScanError
		src.AutoScanMinutes = b.AutoScanMinutes
	}
	return src, nil
}

// CreateAssetSource creates a new S3 or local logical volume source and records sync change.
func (s *Store) CreateAssetSource(in AssetSource) (AssetSource, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return AssetSource{}, errors.New("请填写存储源名称")
	}
	if in.Kind != AssetSourceS3 && in.Kind != AssetSourceLocal {
		return AssetSource{}, fmt.Errorf("不支持的存储源类型: %s", in.Kind)
	}
	if in.Kind == AssetSourceLocal {
		in.Provider = AssetSourceLocal
	}
	if in.ID == "" {
		in.ID = uuid.NewString()
	}
	if strings.TrimSpace(in.UploadPrefix) == "" && in.Kind == AssetSourceS3 {
		in.UploadPrefix = "assets/{yyyy}/{mm}/"
	}
	in.AllowedPrefixes = normalizeAllowedPrefixes(in.AllowedPrefixes)
	in.CDNPresets = normalizeCDNPresets(in.CDNPresets)

	var secretEnc string
	if in.SecretKey != "" {
		enc, err := s.cipher.Encrypt(in.SecretKey)
		if err != nil {
			return AssetSource{}, err
		}
		secretEnc = enc
	}
	prefRaw, _ := json.Marshal(in.AllowedPrefixes)
	presetRaw, _ := json.Marshal(in.CDNPresets)
	now := time.Now().UTC().Truncate(time.Second)

	tx, err := s.db.Begin()
	if err != nil {
		return AssetSource{}, err
	}
	defer tx.Rollback()

	var clearedDefaults []string
	if in.IsDefault {
		rows, _ := tx.Query(`SELECT id FROM asset_sources WHERE is_default = 1 AND id != ?`, in.ID)
		if rows != nil {
			for rows.Next() {
				var oid string
				if rows.Scan(&oid) == nil {
					clearedDefaults = append(clearedDefaults, oid)
				}
			}
			rows.Close()
		}
		_, _ = tx.Exec(`UPDATE asset_sources SET is_default=0, updated_at=? WHERE is_default=1 AND id != ?`, now, in.ID)
	}

	_, err = tx.Exec(`
		INSERT INTO asset_sources (
			id, name, kind, provider, endpoint, region, bucket, access_key, secret_key_enc,
			path_style, public_acl, public_base, allowed_prefixes, upload_prefix, read_only,
			cdn_presets_json, is_default, sort_order, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, in.ID, in.Name, in.Kind, strings.TrimSpace(in.Provider), strings.TrimSpace(in.Endpoint),
		strings.TrimSpace(in.Region), strings.TrimSpace(in.Bucket), strings.TrimSpace(in.AccessKey), secretEnc,
		boolToInt(in.PathStyle), boolToInt(in.PublicACL), strings.TrimSpace(in.PublicBase),
		string(prefRaw), strings.TrimSpace(in.UploadPrefix), boolToInt(in.ReadOnly),
		string(presetRaw), boolToInt(in.IsDefault), in.SortOrder, now, now)
	if err != nil {
		return AssetSource{}, err
	}
	if err := tx.Commit(); err != nil {
		return AssetSource{}, err
	}

	if in.LocalRootPath != "" || in.DefaultExportDir != "" {
		_ = s.SaveAssetLocalBinding(AssetLocalBinding{
			SourceID:         in.ID,
			LocalRootPath:    in.LocalRootPath,
			DefaultExportDir: in.DefaultExportDir,
		})
	}
	for _, oid := range clearedDefaults {
		s.RecordSyncChange(SyncModAssets, "source", oid, false)
	}
	s.RecordSyncChange(SyncModAssets, "source", in.ID, false)
	return s.GetAssetSource(in.ID, false)
}

// UpdateAssetSource updates an existing storage source. Empty SecretKey preserves the stored secret.
func (s *Store) UpdateAssetSource(id string, in AssetSource) (AssetSource, error) {
	old, err := s.GetAssetSource(id, true)
	if err != nil {
		return AssetSource{}, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return AssetSource{}, errors.New("请填写存储源名称")
	}
	in.AllowedPrefixes = normalizeAllowedPrefixes(in.AllowedPrefixes)
	in.CDNPresets = normalizeCDNPresets(in.CDNPresets)

	secretPlain := in.SecretKey
	if secretPlain == "" {
		secretPlain = old.SecretKey
	}
	var secretEnc string
	if secretPlain != "" {
		enc, err := s.cipher.Encrypt(secretPlain)
		if err != nil {
			return AssetSource{}, err
		}
		secretEnc = enc
	}
	prefRaw, _ := json.Marshal(in.AllowedPrefixes)
	presetRaw, _ := json.Marshal(in.CDNPresets)
	now := time.Now().UTC().Truncate(time.Second)

	tx, err := s.db.Begin()
	if err != nil {
		return AssetSource{}, err
	}
	defer tx.Rollback()

	var clearedDefaults []string
	if in.IsDefault {
		rows, _ := tx.Query(`SELECT id FROM asset_sources WHERE is_default = 1 AND id != ?`, id)
		if rows != nil {
			for rows.Next() {
				var oid string
				if rows.Scan(&oid) == nil {
					clearedDefaults = append(clearedDefaults, oid)
				}
			}
			rows.Close()
		}
		_, _ = tx.Exec(`UPDATE asset_sources SET is_default=0, updated_at=? WHERE is_default=1 AND id != ?`, now, id)
	}

	_, err = tx.Exec(`
		UPDATE asset_sources SET
			name=?, provider=?, endpoint=?, region=?, bucket=?, access_key=?, secret_key_enc=?,
			path_style=?, public_acl=?, public_base=?, allowed_prefixes=?, upload_prefix=?, read_only=?,
			cdn_presets_json=?, is_default=?, sort_order=?, updated_at=?
		WHERE id=?
	`, in.Name, strings.TrimSpace(in.Provider), strings.TrimSpace(in.Endpoint),
		strings.TrimSpace(in.Region), strings.TrimSpace(in.Bucket), strings.TrimSpace(in.AccessKey), secretEnc,
		boolToInt(in.PathStyle), boolToInt(in.PublicACL), strings.TrimSpace(in.PublicBase),
		string(prefRaw), strings.TrimSpace(in.UploadPrefix), boolToInt(in.ReadOnly),
		string(presetRaw), boolToInt(in.IsDefault), in.SortOrder, now, id)
	if err != nil {
		return AssetSource{}, err
	}
	if err := tx.Commit(); err != nil {
		return AssetSource{}, err
	}
	for _, oid := range clearedDefaults {
		s.RecordSyncChange(SyncModAssets, "source", oid, false)
	}
	s.RecordSyncChange(SyncModAssets, "source", id, false)
	return s.GetAssetSource(id, false)
}

// DeleteAssetSource removes a storage source config (and optionally removes its indexed assets from DB, never touching remote files).
func (s *Store) DeleteAssetSource(id string, purgeIndex bool) error {
	ignored, err := s.ListAssetIgnoredKeys(id)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	del := newAssetDeletion()
	if purgeIndex {
		assetIDs, err := queryStringsTx(tx, `SELECT id FROM assets WHERE source_id=?`, id)
		if err != nil {
			return err
		}
		for _, aid := range assetIDs {
			if err := del.deleteTx(tx, aid); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(`DELETE FROM asset_local_bindings WHERE source_id=?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM asset_ignored_keys WHERE source_id=?`, id); err != nil {
		return err
	}
	res, err := tx.Exec(`DELETE FROM asset_sources WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.recordAssetDeletion(del)
	for _, k := range ignored {
		s.RecordSyncChange(SyncModAssets, "ignored_key", k.ID, true)
	}
	s.RecordSyncChange(SyncModAssets, "source", id, true)
	return nil
}

// ---------- Machine-Local Bindings & Status (NEVER synced) ----------

func (s *Store) GetAssetLocalBinding(sourceID string) (AssetLocalBinding, error) {
	var b AssetLocalBinding
	var lastScan sql.NullTime
	err := s.db.QueryRow(`
		SELECT source_id, local_root_path, default_export_dir, last_scan_at, last_scan_summary, last_scan_error, auto_scan_minutes, updated_at
		FROM asset_local_bindings WHERE source_id=?
	`, sourceID).Scan(&b.SourceID, &b.LocalRootPath, &b.DefaultExportDir, &lastScan, &b.LastScanSummary, &b.LastScanError, &b.AutoScanMinutes, &b.UpdatedAt)
	if err != nil {
		return b, err
	}
	if lastScan.Valid {
		t := lastScan.Time.UTC()
		b.LastScanAt = &t
	}
	return b, nil
}

func (s *Store) ListAssetLocalBindings() (map[string]AssetLocalBinding, error) {
	rows, err := s.db.Query(`SELECT source_id, local_root_path, default_export_dir, last_scan_at, last_scan_summary, last_scan_error, auto_scan_minutes, updated_at FROM asset_local_bindings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]AssetLocalBinding{}
	for rows.Next() {
		var b AssetLocalBinding
		var lastScan sql.NullTime
		if err := rows.Scan(&b.SourceID, &b.LocalRootPath, &b.DefaultExportDir, &lastScan, &b.LastScanSummary, &b.LastScanError, &b.AutoScanMinutes, &b.UpdatedAt); err != nil {
			return nil, err
		}
		if lastScan.Valid {
			t := lastScan.Time.UTC()
			b.LastScanAt = &t
		}
		out[b.SourceID] = b
	}
	return out, rows.Err()
}

// SaveAssetLocalBinding writes machine-local path bindings (explicitly does NOT emit to sync outbox).
func (s *Store) SaveAssetLocalBinding(b AssetLocalBinding) error {
	now := time.Now().UTC().Truncate(time.Second)
	var lastScan any
	if b.LastScanAt != nil {
		lastScan = b.LastScanAt.UTC()
	}
	summary := b.LastScanSummary
	if summary == "" {
		summary = "{}"
	}
	_, err := s.db.Exec(`
		INSERT INTO asset_local_bindings (source_id, local_root_path, default_export_dir, last_scan_at, last_scan_summary, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(source_id) DO UPDATE SET
			local_root_path=excluded.local_root_path,
			default_export_dir=excluded.default_export_dir,
			last_scan_at=COALESCE(excluded.last_scan_at, asset_local_bindings.last_scan_at),
			last_scan_summary=CASE WHEN excluded.last_scan_summary != '{}' THEN excluded.last_scan_summary ELSE asset_local_bindings.last_scan_summary END,
			updated_at=excluded.updated_at
	`, b.SourceID, strings.TrimSpace(b.LocalRootPath), strings.TrimSpace(b.DefaultExportDir), lastScan, summary, now)
	return err
}

// RecordAssetScanTime updates machine-local scan timestamp & summary (NOT synced).
func (s *Store) RecordAssetScanTime(sourceID, summaryJSON string) error {
	now := time.Now().UTC().Truncate(time.Second)
	if summaryJSON == "" {
		summaryJSON = "{}"
	}
	_, err := s.db.Exec(`
		INSERT INTO asset_local_bindings (source_id, local_root_path, default_export_dir, last_scan_at, last_scan_summary, updated_at)
		VALUES (?, '', '', ?, ?, ?)
		ON CONFLICT(source_id) DO UPDATE SET last_scan_at=excluded.last_scan_at, last_scan_summary=excluded.last_scan_summary, last_scan_error='', updated_at=excluded.updated_at
	`, sourceID, now, summaryJSON, now)
	return err
}

// RecordAssetScanError remembers why the last scan on this device failed (NOT synced).
// last_scan_at keeps the time of the last successful scan.
func (s *Store) RecordAssetScanError(sourceID, msg string) error {
	now := time.Now().UTC().Truncate(time.Second)
	_, err := s.db.Exec(`
		INSERT INTO asset_local_bindings (source_id, last_scan_error, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(source_id) DO UPDATE SET last_scan_error=excluded.last_scan_error, updated_at=excluded.updated_at
	`, sourceID, msg, now)
	return err
}

// SetAssetRemoteMissing updates machine-local remote missing observation (NOT synced).
func (s *Store) SetAssetRemoteMissing(assetID string, missing bool) error {
	now := time.Now().UTC().Truncate(time.Second)
	_, err := s.db.Exec(`
		INSERT INTO asset_local_status (asset_id, remote_missing, checked_at) VALUES (?, ?, ?)
		ON CONFLICT(asset_id) DO UPDATE SET remote_missing=excluded.remote_missing, checked_at=excluded.checked_at
	`, assetID, boolToInt(missing), now)
	return err
}

// SetAssetLocalFingerprint records the size:mtime of this machine's copy of a file (NOT synced: two
// machines holding the same volume have different mtimes and would overwrite each other forever).
func (s *Store) SetAssetLocalFingerprint(assetID, fp string) error {
	now := time.Now().UTC().Truncate(time.Second)
	_, err := s.db.Exec(`
		INSERT INTO asset_local_status (asset_id, remote_missing, local_fp, checked_at) VALUES (?, 0, ?, ?)
		ON CONFLICT(asset_id) DO UPDATE SET remote_missing=0, local_fp=excluded.local_fp, checked_at=excluded.checked_at
	`, assetID, fp, now)
	return err
}

// AssetScanEntry is what a scan compares a listed object with.
type AssetScanEntry struct {
	ID, ETag, SHA256, LocalFP string
	Size                      int64
	Trashed, Missing          bool
}

// ListAssetScanIndex returns every indexed object of a source by key. Trashed assets are included, so
// that scans can tell "in the trash" from "never seen".
func (s *Store) ListAssetScanIndex(sourceID string) (map[string]AssetScanEntry, error) {
	rows, err := s.db.Query(`
		SELECT a.id, a.object_key, a.etag, a.sha256, a.size_bytes, a.trashed_at IS NOT NULL,
		       COALESCE(ls.remote_missing, 0), COALESCE(ls.local_fp, '')
		FROM assets a LEFT JOIN asset_local_status ls ON ls.asset_id = a.id
		WHERE a.source_id = ?
	`, sourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]AssetScanEntry{}
	for rows.Next() {
		var key string
		var e AssetScanEntry
		if err := rows.Scan(&e.ID, &key, &e.ETag, &e.SHA256, &e.Size, &e.Trashed, &e.Missing, &e.LocalFP); err != nil {
			return nil, err
		}
		out[key] = e
	}
	return out, rows.Err()
}

// ReplaceAssetContent records that the file behind an asset now has other content. Everything derived
// from the old bytes is dropped (a stale sha256 would make deduplication delete a file that is not a
// duplicate); what the user entered stays.
func (s *Store) ReplaceAssetContent(id string, size int64, etag, mimeType string, modified *time.Time) (Asset, error) {
	var remMod any
	if modified != nil {
		remMod = modified.UTC()
	}
	now := time.Now().UTC().Truncate(time.Second)
	res, err := s.db.Exec(`
		UPDATE assets SET
			size_bytes=?, etag=?, mime_type=?, remote_modified_at=?, sha256='', width=0, height=0, aspect_ratio='',
			duration_ms=0, fps=0, video_codec='', audio_codec='', bitrate=0, dominant_color='', meta_status=?, updated_at=?
		WHERE id=?
	`, size, etag, mimeType, remMod, AssetMetaPending, now, id)
	if err != nil {
		return Asset{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Asset{}, sql.ErrNoRows
	}
	_ = s.DeleteAssetMediaCache(id)
	s.RecordSyncChange(SyncModAssets, "asset", id, false)
	return s.GetAsset(id)
}

// SetAssetETag fills in the ETag of an object whose content is known to be unchanged.
func (s *Store) SetAssetETag(id, etag string) error {
	if _, err := s.db.Exec(`UPDATE assets SET etag=?, updated_at=? WHERE id=?`, etag, time.Now().UTC().Truncate(time.Second), id); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModAssets, "asset", id, false)
	return nil
}

// ---------- Assets CRUD ----------

func stemOf(name string) string {
	base := path.Base(name)
	ext := path.Ext(base)
	if ext != "" && len(ext) < len(base) {
		return strings.TrimSuffix(base, ext)
	}
	return base
}

func (s *Store) scanAssetRow(row interface{ Scan(...any) error }) (Asset, error) {
	var a Asset
	var remMod, trashed sql.NullTime
	var metaRaw string
	var fav int
	err := row.Scan(
		&a.ID, &a.SourceID, &a.ObjectKey, &a.Kind, &a.Title, &a.Filename, &a.MimeType, &a.SizeBytes,
		&a.SHA256, &a.ETag, &remMod, &a.Width, &a.Height, &a.AspectRatio, &a.DurationMs, &a.FPS,
		&a.VideoCodec, &a.AudioCodec, &a.Bitrate, &a.DominantColor, &a.MetaStatus, &metaRaw,
		&a.AISummary, &a.AIOCR, &a.LicenseType, &a.LicenseSourceURL, &a.LicenseSourceName,
		&a.AttributionText, &a.Note, &a.Rating, &fav, &a.Origin, &trashed, &a.CreatedAt, &a.UpdatedAt,
	)
	if err != nil {
		return a, err
	}
	a.Favorite = fav != 0
	if remMod.Valid {
		t := remMod.Time.UTC()
		a.RemoteModifiedAt = &t
	}
	if trashed.Valid {
		t := trashed.Time.UTC()
		a.TrashedAt = &t
	}
	a.Meta = map[string]any{}
	if metaRaw != "" {
		_ = json.Unmarshal([]byte(metaRaw), &a.Meta)
	}
	a.TagIDs = []string{}
	return a, nil
}

const assetSelectCols = `
	id, source_id, object_key, kind, title, filename, mime_type, size_bytes,
	sha256, etag, remote_modified_at, width, height, aspect_ratio, duration_ms, fps,
	video_codec, audio_codec, bitrate, dominant_color, meta_status, meta_json,
	ai_summary, ai_ocr, license_type, license_source_url, license_source_name,
	attribution_text, note, rating, favorite, origin, trashed_at, created_at, updated_at
`

// UpsertAsset creates or updates an asset from upload or scan using deterministic UUIDv5(source_id, object_key).
// Returns (asset, created, error).
func (s *Store) UpsertAsset(in Asset, tagIDs []string) (Asset, bool, error) {
	in.SourceID = strings.TrimSpace(in.SourceID)
	in.ObjectKey = NormalizeAssetObjectKey(in.ObjectKey)
	if in.SourceID == "" || in.ObjectKey == "" {
		return Asset{}, false, errors.New("缺少存储源或对象路径")
	}
	if in.Filename == "" {
		in.Filename = path.Base(in.ObjectKey)
	}
	if in.Title == "" {
		in.Title = stemOf(in.Filename)
	}
	if !validAssetKind(in.Kind) {
		in.Kind = InferAssetKind(in.Filename, in.MimeType)
	}
	if !validAssetLicense(in.LicenseType) {
		in.LicenseType = AssetLicenseUnknown
	}
	if in.MetaStatus == "" {
		in.MetaStatus = AssetMetaPending
	}
	if in.AspectRatio == "" && in.Width > 0 && in.Height > 0 {
		in.AspectRatio = ClassifyAspectRatio(in.Width, in.Height)
	}
	if in.Origin == "" {
		in.Origin = "upload"
	}
	if in.Meta == nil {
		in.Meta = map[string]any{}
	}
	id := AssetSyncID(in.SourceID, in.ObjectKey)
	now := time.Now().UTC().Truncate(time.Second)

	var exists int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM assets WHERE id=?`, id).Scan(&exists)
	created := exists == 0

	metaBytes, _ := json.Marshal(in.Meta)
	var remMod any
	if in.RemoteModifiedAt != nil {
		remMod = in.RemoteModifiedAt.UTC()
	}

	tx, err := s.db.Begin()
	if err != nil {
		return Asset{}, false, err
	}
	defer tx.Rollback()

	if created {
		_, err = tx.Exec(`
			INSERT INTO assets (`+assetSelectCols+`)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, ?, ?)
		`, id, in.SourceID, in.ObjectKey, in.Kind, in.Title, in.Filename, in.MimeType, in.SizeBytes,
			in.SHA256, in.ETag, remMod, in.Width, in.Height, in.AspectRatio, in.DurationMs, in.FPS,
			in.VideoCodec, in.AudioCodec, in.Bitrate, in.DominantColor, in.MetaStatus, string(metaBytes),
			in.AISummary, in.AIOCR, in.LicenseType, in.LicenseSourceURL, in.LicenseSourceName,
			in.AttributionText, in.Note, in.Rating, boolToInt(in.Favorite), in.Origin, now, now)
		if err != nil {
			return Asset{}, false, err
		}
		for _, tid := range dedupStrings(tagIDs) {
			_, _ = tx.Exec(`INSERT OR IGNORE INTO asset_item_tags (asset_id, tag_id) VALUES (?, ?)`, id, tid)
		}
	} else {
		// On scan re-encounter or re-upload, update technical file metadata while preserving user tags/notes/title.
		_, err = tx.Exec(`
			UPDATE assets SET
				kind=CASE WHEN ? != '' THEN ? ELSE kind END,
				mime_type=CASE WHEN ? != '' THEN ? ELSE mime_type END,
				size_bytes=?,
				sha256=CASE WHEN ? != '' THEN ? ELSE sha256 END,
				etag=CASE WHEN ? != '' THEN ? ELSE etag END,
				remote_modified_at=COALESCE(?, remote_modified_at),
				width=CASE WHEN ? > 0 THEN ? ELSE width END,
				height=CASE WHEN ? > 0 THEN ? ELSE height END,
				aspect_ratio=CASE WHEN ? != '' THEN ? ELSE aspect_ratio END,
				duration_ms=CASE WHEN ? > 0 THEN ? ELSE duration_ms END,
				fps=CASE WHEN ? > 0 THEN ? ELSE fps END,
				video_codec=CASE WHEN ? != '' THEN ? ELSE video_codec END,
				audio_codec=CASE WHEN ? != '' THEN ? ELSE audio_codec END,
				bitrate=CASE WHEN ? > 0 THEN ? ELSE bitrate END,
				dominant_color=CASE WHEN ? != '' THEN ? ELSE dominant_color END,
				meta_status=CASE WHEN ? != 'pending' THEN ? ELSE meta_status END,
				trashed_at=CASE WHEN ? = 'scan' THEN trashed_at ELSE NULL END, -- only a deliberate upload restores
				updated_at=?
			WHERE id=?
		`, in.Kind, in.Kind, in.MimeType, in.MimeType, in.SizeBytes,
			in.SHA256, in.SHA256, in.ETag, in.ETag, remMod,
			in.Width, in.Width, in.Height, in.Height, in.AspectRatio, in.AspectRatio,
			in.DurationMs, in.DurationMs, in.FPS, in.FPS, in.VideoCodec, in.VideoCodec,
			in.AudioCodec, in.AudioCodec, in.Bitrate, in.Bitrate, in.DominantColor, in.DominantColor,
			in.MetaStatus, in.MetaStatus, in.Origin, now, id)
		if err != nil {
			return Asset{}, false, err
		}
		for _, tid := range dedupStrings(tagIDs) {
			_, _ = tx.Exec(`INSERT OR IGNORE INTO asset_item_tags (asset_id, tag_id) VALUES (?, ?)`, id, tid)
		}
	}
	if err := upsertAssetFTSTx(tx, id); err != nil {
		return Asset{}, false, err
	}
	unignored := false
	if in.Origin != "scan" { // a deliberate upload to an ignored path takes it back into the index
		res, err := tx.Exec(`DELETE FROM asset_ignored_keys WHERE id=?`, id)
		if err != nil {
			return Asset{}, false, err
		}
		n, _ := res.RowsAffected()
		unignored = n > 0
	}
	if err := tx.Commit(); err != nil {
		return Asset{}, false, err
	}
	if unignored {
		s.RecordSyncChange(SyncModAssets, "ignored_key", id, true)
	}
	_ = s.SetAssetRemoteMissing(id, false)
	s.RecordSyncChange(SyncModAssets, "asset", id, false)
	out, err := s.GetAsset(id)
	return out, created, err
}

// GetAsset retrieves one asset with hydrated tags, collections, markers count, and cache flags.
func (s *Store) GetAsset(id string) (Asset, error) {
	row := s.db.QueryRow(`SELECT `+assetSelectCols+` FROM assets WHERE id=?`, id)
	a, err := s.scanAssetRow(row)
	if err != nil {
		return a, err
	}
	items := []Asset{a}
	s.hydrateAssets(items)
	return items[0], nil
}

func (s *Store) hydrateAssets(items []Asset) {
	if len(items) == 0 {
		return
	}
	ids := make([]string, len(items))
	idx := make(map[string]int, len(items))
	placeholders := make([]string, len(items))
	args := make([]any, len(items))
	for i, it := range items {
		ids[i] = it.ID
		idx[it.ID] = i
		placeholders[i] = "?"
		args[i] = it.ID
	}
	inClause := strings.Join(placeholders, ",")

	// Tags
	if rows, err := s.db.Query(`SELECT asset_id, tag_id FROM asset_item_tags WHERE asset_id IN (`+inClause+`) ORDER BY tag_id ASC`, args...); err == nil {
		for rows.Next() {
			var aid, tid string
			if rows.Scan(&aid, &tid) == nil {
				if p, ok := idx[aid]; ok {
					items[p].TagIDs = append(items[p].TagIDs, tid)
				}
			}
		}
		rows.Close()
	}
	// Collections
	if rows, err := s.db.Query(`SELECT asset_id, collection_id FROM asset_collection_items WHERE asset_id IN (`+inClause+`) ORDER BY collection_id ASC`, args...); err == nil {
		for rows.Next() {
			var aid, cid string
			if rows.Scan(&aid, &cid) == nil {
				if p, ok := idx[aid]; ok {
					items[p].CollectionIDs = append(items[p].CollectionIDs, cid)
				}
			}
		}
		rows.Close()
	}
	// Markers count
	if rows, err := s.db.Query(`SELECT asset_id, COUNT(*) FROM asset_markers WHERE asset_id IN (`+inClause+`) GROUP BY asset_id`, args...); err == nil {
		for rows.Next() {
			var aid string
			var cnt int
			if rows.Scan(&aid, &cnt) == nil {
				if p, ok := idx[aid]; ok {
					items[p].MarkerCount = cnt
				}
			}
		}
		rows.Close()
	}
	// Local missing status
	if rows, err := s.db.Query(`SELECT asset_id, remote_missing, local_fp FROM asset_local_status WHERE asset_id IN (`+inClause+`)`, args...); err == nil {
		for rows.Next() {
			var aid, fp string
			var m int
			if rows.Scan(&aid, &m, &fp) == nil {
				if p, ok := idx[aid]; ok {
					items[p].RemoteMissing = m != 0
					items[p].LocalFP = fp
				}
			}
		}
		rows.Close()
	}
	// Cache flags
	if s.cacheDB != nil {
		if rows, err := s.cacheDB.Query(`SELECT asset_id, thumb_rel, sprite_rel, waveform_json FROM asset_media_cache WHERE asset_id IN (`+inClause+`)`, args...); err == nil {
			for rows.Next() {
				var aid, tr, sr, wf string
				if rows.Scan(&aid, &tr, &sr, &wf) == nil {
					if p, ok := idx[aid]; ok {
						items[p].HasThumb = tr != ""
						items[p].HasSprite = sr != ""
						items[p].HasWaveform = wf != "" && wf != "[]"
					}
				}
			}
			rows.Close()
		}
	}
}

// UpdateAsset applies partial edits to an asset and records a sync change.
func (s *Store) UpdateAsset(id string, patch AssetPatch) (Asset, error) {
	cur, err := s.GetAsset(id)
	if err != nil {
		return Asset{}, err
	}
	if patch.Title != nil {
		cur.Title = strings.TrimSpace(*patch.Title)
	}
	if patch.Note != nil {
		cur.Note = *patch.Note
	}
	if patch.Rating != nil {
		r := *patch.Rating
		if r < 0 {
			r = 0
		} else if r > 5 {
			r = 5
		}
		cur.Rating = r
	}
	if patch.Favorite != nil {
		cur.Favorite = *patch.Favorite
	}
	if patch.LicenseType != nil && validAssetLicense(*patch.LicenseType) {
		cur.LicenseType = *patch.LicenseType
	}
	if patch.LicenseSourceURL != nil {
		cur.LicenseSourceURL = strings.TrimSpace(*patch.LicenseSourceURL)
	}
	if patch.LicenseSourceName != nil {
		cur.LicenseSourceName = strings.TrimSpace(*patch.LicenseSourceName)
	}
	if patch.AttributionText != nil {
		cur.AttributionText = strings.TrimSpace(*patch.AttributionText)
	}
	if patch.AISummary != nil {
		cur.AISummary = strings.TrimSpace(*patch.AISummary)
	}
	if patch.AIOCR != nil {
		cur.AIOCR = strings.TrimSpace(*patch.AIOCR)
	}
	if patch.Meta != nil {
		cur.Meta = *patch.Meta
	}
	now := time.Now().UTC().Truncate(time.Second)
	metaBytes, _ := json.Marshal(cur.Meta)

	tx, err := s.db.Begin()
	if err != nil {
		return Asset{}, err
	}
	defer tx.Rollback()

	_, err = tx.Exec(`
		UPDATE assets SET
			title=?, note=?, rating=?, favorite=?, license_type=?, license_source_url=?,
			license_source_name=?, attribution_text=?, ai_summary=?, ai_ocr=?, meta_json=?, updated_at=?
		WHERE id=?
	`, cur.Title, cur.Note, cur.Rating, boolToInt(cur.Favorite), cur.LicenseType, cur.LicenseSourceURL,
		cur.LicenseSourceName, cur.AttributionText, cur.AISummary, cur.AIOCR, string(metaBytes), now, id)
	if err != nil {
		return Asset{}, err
	}
	if patch.TagIDs != nil {
		_, _ = tx.Exec(`DELETE FROM asset_item_tags WHERE asset_id=?`, id)
		for _, tid := range dedupStrings(*patch.TagIDs) {
			_, _ = tx.Exec(`INSERT OR IGNORE INTO asset_item_tags (asset_id, tag_id) VALUES (?, ?)`, id, tid)
		}
	}
	if err := upsertAssetFTSTx(tx, id); err != nil {
		return Asset{}, err
	}
	if err := tx.Commit(); err != nil {
		return Asset{}, err
	}
	s.RecordSyncChange(SyncModAssets, "asset", id, false)
	return s.GetAsset(id)
}

// UpdateAssetProbe saves extracted technical metadata (ffprobe / image header / client probe) and syncs it.
func (s *Store) UpdateAssetProbe(id string, p AssetProbeUpdate) (Asset, error) {
	cur, err := s.GetAsset(id)
	if err != nil {
		return Asset{}, err
	}
	if p.SHA256 != "" {
		cur.SHA256 = p.SHA256
	}
	if p.MimeType != "" {
		cur.MimeType = p.MimeType
	}
	if p.Width > 0 {
		cur.Width = p.Width
	}
	if p.Height > 0 {
		cur.Height = p.Height
	}
	if p.AspectRatio != "" {
		cur.AspectRatio = p.AspectRatio
	} else if cur.Width > 0 && cur.Height > 0 {
		cur.AspectRatio = ClassifyAspectRatio(cur.Width, cur.Height)
	}
	if p.DurationMs > 0 {
		cur.DurationMs = p.DurationMs
	}
	if p.FPS > 0 {
		cur.FPS = math.Round(p.FPS*100) / 100
	}
	if p.VideoCodec != "" {
		cur.VideoCodec = p.VideoCodec
	}
	if p.AudioCodec != "" {
		cur.AudioCodec = p.AudioCodec
	}
	if p.Bitrate > 0 {
		cur.Bitrate = p.Bitrate
	}
	if p.DominantColor != "" {
		cur.DominantColor = strings.ToLower(strings.TrimSpace(p.DominantColor))
	}
	if p.MetaStatus != "" {
		cur.MetaStatus = p.MetaStatus
	}
	if len(p.MetaMerge) > 0 {
		if cur.Meta == nil {
			cur.Meta = map[string]any{}
		}
		for k, v := range p.MetaMerge {
			cur.Meta[k] = v
		}
	}
	metaBytes, _ := json.Marshal(cur.Meta)
	now := time.Now().UTC().Truncate(time.Second)
	_, err = s.db.Exec(`
		UPDATE assets SET
			sha256=?, mime_type=?, width=?, height=?, aspect_ratio=?, duration_ms=?, fps=?,
			video_codec=?, audio_codec=?, bitrate=?, dominant_color=?, meta_status=?, meta_json=?, updated_at=?
		WHERE id=?
	`, cur.SHA256, cur.MimeType, cur.Width, cur.Height, cur.AspectRatio, cur.DurationMs, cur.FPS,
		cur.VideoCodec, cur.AudioCodec, cur.Bitrate, cur.DominantColor, cur.MetaStatus, string(metaBytes), now, id)
	if err != nil {
		return Asset{}, err
	}
	s.RecordSyncChange(SyncModAssets, "asset", id, false)
	return s.GetAsset(id)
}

// TrashAsset soft-deletes an asset into the index trash (does not touch remote OSS files).
func (s *Store) TrashAsset(id string) error {
	now := time.Now().UTC().Truncate(time.Second)
	res, err := s.db.Exec(`UPDATE assets SET trashed_at=?, updated_at=? WHERE id=?`, now, now, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	s.RecordSyncChange(SyncModAssets, "asset", id, false)
	return nil
}

// RestoreAsset restores a trashed asset back to active library.
func (s *Store) RestoreAsset(id string) error {
	now := time.Now().UTC().Truncate(time.Second)
	res, err := s.db.Exec(`UPDATE assets SET trashed_at=NULL, updated_at=? WHERE id=?`, now, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	s.RecordSyncChange(SyncModAssets, "asset", id, false)
	return nil
}

// HardDeleteAsset permanently removes an asset from the index and records tombstones for it & its markers.
// ignoreKey puts its path on the ignore list: use it when the file stays in storage, or the next scan
// would bring the asset back.
func (s *Store) HardDeleteAsset(id string, ignoreKey bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if ignoreKey {
		if _, err := tx.Exec(`
			INSERT OR IGNORE INTO asset_ignored_keys (id, source_id, object_key, created_at)
			SELECT id, source_id, object_key, ? FROM assets WHERE id=?
		`, time.Now().UTC().Truncate(time.Second), id); err != nil {
			return err
		}
	}
	del := newAssetDeletion()
	if err := del.deleteTx(tx, id); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.recordAssetDeletion(del)
	if ignoreKey {
		s.RecordSyncChange(SyncModAssets, "ignored_key", id, false)
	}
	return nil
}

// assetDeletion collects what index deletions touched, so that all of it reaches the outbox after commit.
type assetDeletion struct {
	assets, markers []string
	collections     map[string]bool
}

func newAssetDeletion() *assetDeletion { return &assetDeletion{collections: map[string]bool{}} }

// deleteTx removes one asset with everything that belongs to it; sql.ErrNoRows if it does not exist.
func (d *assetDeletion) deleteTx(tx *sql.Tx, id string) error {
	markers, err := queryStringsTx(tx, `SELECT id FROM asset_markers WHERE asset_id=?`, id)
	if err != nil {
		return err
	}
	colls, err := queryStringsTx(tx, `SELECT collection_id FROM asset_collection_items WHERE asset_id=?`, id)
	if err != nil {
		return err
	}
	for _, table := range []string{"asset_item_tags", "asset_collection_items", "asset_markers", "asset_local_status", "assets_fts"} {
		if _, err := tx.Exec(`DELETE FROM `+table+` WHERE asset_id=?`, id); err != nil {
			return err
		}
	}
	res, err := tx.Exec(`DELETE FROM assets WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	d.assets = append(d.assets, id)
	d.markers = append(d.markers, markers...)
	for _, c := range colls {
		d.collections[c] = true
	}
	return nil
}

func (s *Store) recordAssetDeletion(d *assetDeletion) {
	for _, id := range d.markers {
		s.RecordSyncChange(SyncModAssets, "marker", id, true)
	}
	for id := range d.collections {
		s.RecordSyncChange(SyncModAssets, "collection", id, false)
	}
	for _, id := range d.assets {
		_ = s.DeleteAssetMediaCache(id)
		s.RecordSyncChange(SyncModAssets, "asset", id, true)
	}
}

func queryStringsTx(tx *sql.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ---------- Ignored keys (removed from the index, file kept in storage) ----------

// AssetIgnoredKey is an object that scans skip. Its ID is AssetSyncID(source_id, object_key), the ID the
// asset had.
type AssetIgnoredKey struct {
	ID        string    `json:"id"`
	SourceID  string    `json:"source_id"`
	ObjectKey string    `json:"object_key"`
	CreatedAt time.Time `json:"created_at"`
}

// ListAssetIgnoredKeys returns the ignore list of a source, newest first.
func (s *Store) ListAssetIgnoredKeys(sourceID string) ([]AssetIgnoredKey, error) {
	rows, err := s.db.Query(`
		SELECT id, source_id, object_key, created_at FROM asset_ignored_keys
		WHERE source_id=? ORDER BY created_at DESC, object_key ASC
	`, sourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AssetIgnoredKey{}
	for rows.Next() {
		var k AssetIgnoredKey
		if err := rows.Scan(&k.ID, &k.SourceID, &k.ObjectKey, &k.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// UnignoreAssetKeys takes objects of a source off the ignore list; the next scan indexes them again.
func (s *Store) UnignoreAssetKeys(sourceID string, ids []string) (int, error) {
	removed := 0
	for _, id := range dedupStrings(ids) {
		res, err := s.db.Exec(`DELETE FROM asset_ignored_keys WHERE id=? AND source_id=?`, id, sourceID)
		if err != nil {
			return removed, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			removed++
			s.RecordSyncChange(SyncModAssets, "ignored_key", id, true)
		}
	}
	return removed, nil
}

// BatchUpdateAssets applies one action to many assets in a single transaction and returns how many of
// them really changed.
func (s *Store) BatchUpdateAssets(ids []string, action string, tagIDs []string, collectionID, licenseType string) (int, error) {
	ids, tagIDs = dedupStrings(ids), dedupStrings(tagIDs)
	if len(ids) == 0 {
		return 0, nil
	}
	if action == "add_collection" || action == "remove_collection" {
		if collectionID == "" {
			return 0, errors.New("缺少素材集 ID")
		}
		return s.changeCollectionItems(collectionID, ids, action == "add_collection")
	}

	now := time.Now().UTC().Truncate(time.Second)
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	exec := func(query string, args ...any) (int64, error) {
		res, err := tx.Exec(query, args...)
		if err != nil {
			return 0, err
		}
		return res.RowsAffected()
	}

	var apply func(id string) (int64, error)
	switch action {
	case "add_tags", "remove_tags":
		query := `DELETE FROM asset_item_tags WHERE asset_id=? AND tag_id=?`
		if action == "add_tags" {
			query = `INSERT OR IGNORE INTO asset_item_tags (asset_id, tag_id) SELECT a.id, t.id FROM assets a, asset_tags t WHERE a.id=? AND t.id=?`
			for _, tid := range tagIDs {
				var n int
				if err := tx.QueryRow(`SELECT COUNT(*) FROM asset_tags WHERE id=?`, tid).Scan(&n); err != nil {
					return 0, err
				}
				if n == 0 {
					return 0, errors.New("标签不存在，可能已被删除或改名，请刷新后重试")
				}
			}
		}
		apply = func(id string) (int64, error) {
			var total int64
			for _, tid := range tagIDs {
				n, err := exec(query, id, tid)
				if err != nil {
					return 0, err
				}
				total += n
			}
			if total > 0 {
				_, err := exec(`UPDATE assets SET updated_at=? WHERE id=?`, now, id)
				return total, err
			}
			return 0, nil
		}
	case "set_license":
		if !validAssetLicense(licenseType) {
			return 0, fmt.Errorf("无效授权类型: %s", licenseType)
		}
		apply = func(id string) (int64, error) {
			return exec(`UPDATE assets SET license_type=?, updated_at=? WHERE id=? AND license_type<>?`, licenseType, now, id, licenseType)
		}
	case "favorite":
		apply = func(id string) (int64, error) {
			return exec(`UPDATE assets SET favorite=1, updated_at=? WHERE id=? AND favorite=0`, now, id)
		}
	case "unfavorite":
		apply = func(id string) (int64, error) {
			return exec(`UPDATE assets SET favorite=0, updated_at=? WHERE id=? AND favorite<>0`, now, id)
		}
	case "trash":
		apply = func(id string) (int64, error) {
			return exec(`UPDATE assets SET trashed_at=?, updated_at=? WHERE id=? AND trashed_at IS NULL`, now, now, id)
		}
	case "restore":
		apply = func(id string) (int64, error) {
			return exec(`UPDATE assets SET trashed_at=NULL, updated_at=? WHERE id=? AND trashed_at IS NOT NULL`, now, id)
		}
	default:
		return 0, fmt.Errorf("不支持的批量操作: %s", action)
	}

	var changed []string
	for _, id := range ids {
		n, err := apply(id)
		if err != nil {
			return 0, err
		}
		if n > 0 {
			changed = append(changed, id)
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	for _, id := range changed {
		s.RecordSyncChange(SyncModAssets, "asset", id, false)
	}
	return len(changed), nil
}

// ListAssets queries assets with multi-dimensional filters, FTS5 search, and pagination.
func (s *Store) ListAssets(q AssetQuery) ([]Asset, int, error) {
	switch {
	case q.Limit < 0: // AllAssets; SQLite also reads a negative LIMIT as "no limit"
	case q.Limit == 0:
		q.Limit = 60
	case q.Limit > AssetPageMax:
		q.Limit = AssetPageMax
	}
	if q.Offset < 0 {
		q.Offset = 0
	}
	var where []string
	var args []any

	if q.Trashed {
		where = append(where, `a.trashed_at IS NOT NULL`)
	} else {
		where = append(where, `a.trashed_at IS NULL`)
	}
	if q.Kind != "" && validAssetKind(q.Kind) {
		where = append(where, `a.kind = ?`)
		args = append(args, q.Kind)
	}
	if q.SourceID != "" {
		where = append(where, `a.source_id = ?`)
		args = append(args, q.SourceID)
	}
	prefix := strings.TrimLeft(strings.ReplaceAll(q.Prefix, "\\", "/"), "/")
	if prefix != "" {
		// Compared literally: LIKE would treat "_" and "%" in folder names as wildcards and ignore case.
		where = append(where, `substr(a.object_key, 1, length(?)) = ?`)
		args = append(args, prefix, prefix)
	}
	if q.DirectOnly {
		where = append(where, `instr(substr(a.object_key, length(?) + 1), '/') = 0`)
		args = append(args, prefix)
	}
	if q.AspectRatio != "" {
		where = append(where, `a.aspect_ratio = ?`)
		args = append(args, q.AspectRatio)
	}
	if q.LicenseType != "" && validAssetLicense(q.LicenseType) {
		where = append(where, `a.license_type = ?`)
		args = append(args, q.LicenseType)
	}
	if q.Rating != nil && *q.Rating >= 0 && *q.Rating <= 5 {
		where = append(where, `a.rating = ?`)
		args = append(args, *q.Rating)
	}
	if q.MinRating > 0 && q.MinRating <= 5 {
		where = append(where, `a.rating >= ?`)
		args = append(args, q.MinRating)
	}
	if q.DurMinMs > 0 {
		where = append(where, `a.duration_ms >= ?`)
		args = append(args, q.DurMinMs)
	}
	if q.DurMaxMs > 0 {
		where = append(where, `a.duration_ms > 0 AND a.duration_ms <= ?`)
		args = append(args, q.DurMaxMs)
	}
	if q.Favorite {
		where = append(where, `a.favorite = 1`)
	}
	if q.Missing {
		where = append(where, `EXISTS (SELECT 1 FROM asset_local_status ls WHERE ls.asset_id = a.id AND ls.remote_missing = 1)`)
	}
	if q.Untagged {
		where = append(where, `NOT EXISTS (SELECT 1 FROM asset_item_tags t WHERE t.asset_id = a.id)`)
	}
	for _, tid := range dedupStrings(q.TagIDs) {
		where = append(where, `EXISTS (SELECT 1 FROM asset_item_tags t WHERE t.asset_id = a.id AND t.tag_id = ?)`)
		args = append(args, tid)
	}
	if q.CollectionID != "" {
		where = append(where, `EXISTS (SELECT 1 FROM asset_collection_items c WHERE c.asset_id = a.id AND c.collection_id = ?)`)
		args = append(args, q.CollectionID)
	}
	if needle := strings.TrimSpace(q.Q); needle != "" {
		// Combine FTS5 match + LIKE fallback for CJK substrings (unicode61 tokenizes words, not arbitrary substrings).
		like := likeArg(needle)
		conds := []string{}
		if ftsExpr := buildFTSQuery(needle); ftsExpr != "" {
			conds = append(conds, `a.id IN (SELECT asset_id FROM assets_fts WHERE assets_fts MATCH ?)`)
			args = append(args, ftsExpr)
		}
		for _, col := range []string{"title", "filename", "note", "object_key"} {
			conds = append(conds, `a.`+col+` LIKE ? ESCAPE '\'`)
			args = append(args, like)
		}
		conds = append(conds, `EXISTS (SELECT 1 FROM asset_markers m WHERE m.asset_id = a.id AND (m.label LIKE ? ESCAPE '\' OR m.note LIKE ? ESCAPE '\'))`)
		args = append(args, like, like)
		where = append(where, `(`+strings.Join(conds, " OR ")+`)`)
	}

	whereSQL := ""
	if len(where) > 0 {
		whereSQL = " WHERE " + strings.Join(where, " AND ")
	}

	fromSQL := ` FROM assets a`
	// Every order ends in the unique ID, so paging never repeats or skips an item.
	orderBy := `a.created_at DESC, a.id ASC`
	switch q.Sort {
	case "updated_desc":
		orderBy = `a.updated_at DESC, a.id ASC`
	case "size_desc":
		orderBy = `a.size_bytes DESC, a.created_at DESC, a.id ASC`
	case "duration_desc":
		orderBy = `a.duration_ms DESC, a.created_at DESC, a.id ASC`
	case "rating_desc":
		orderBy = `a.rating DESC, a.created_at DESC, a.id ASC`
	case "title_asc":
		orderBy = `a.title COLLATE NOCASE ASC, a.id ASC`
	case "collection":
		if q.CollectionID != "" { // same order as ListAssetCollectionItems, which exports follow
			fromSQL += ` JOIN asset_collection_items ord ON ord.asset_id = a.id AND ord.collection_id = ?`
			args = append([]any{q.CollectionID}, args...)
			orderBy = `ord.sort_order ASC, ord.added_at ASC, a.id ASC`
		}
	}

	fromSQL += whereSQL
	orderSQL := ` ORDER BY ` + orderBy
	if color := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(q.Color)), "#"); len(color) == 6 {
		return s.listAssetsNearColor(q, "#"+color, fromSQL+orderSQL, args)
	}

	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*)`+fromSQL, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	out, err := s.queryAssets(fromSQL+orderSQL+` LIMIT ? OFFSET ?`, append(append([]any{}, args...), q.Limit, q.Offset))
	return out, total, err
}

// queryAssets loads full assets, with tags and other relations, for a "FROM assets a ..." clause.
func (s *Store) queryAssets(fromSQL string, args []any) ([]Asset, error) {
	rows, err := s.db.Query(`SELECT `+prefixedCols("a", assetSelectCols)+fromSQL, args...)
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
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := 0; i < len(out); i += AssetPageMax {
		s.hydrateAssets(out[i:min(i+AssetPageMax, len(out))])
	}
	return out, nil
}

// ListAssetsByObjectKey returns the assets of every source stored under one path, trash included.
func (s *Store) ListAssetsByObjectKey(key string) ([]Asset, error) {
	return s.queryAssets(` FROM assets a WHERE a.object_key = ? ORDER BY a.id ASC`, []any{key})
}

// listAssetsNearColor pages through the assets whose dominant colour is close to color. Distance is
// computed here rather than in SQL, so it first reads only ID and colour of every candidate and then
// loads the requested page.
func (s *Store) listAssetsNearColor(q AssetQuery, color, orderedFrom string, args []any) ([]Asset, int, error) {
	rows, err := s.db.Query(`SELECT a.id, a.dominant_color`+orderedFrom, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id, c string
		if err := rows.Scan(&id, &c); err != nil {
			return nil, 0, err
		}
		if hexColorNear(c, color, 72) {
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	rows.Close()

	total := len(ids)
	ids = ids[min(q.Offset, total):]
	if q.Limit >= 0 {
		ids = ids[:min(q.Limit, len(ids))]
	}
	out := make([]Asset, 0, len(ids))
	for len(ids) > 0 {
		chunk := ids[:min(AssetPageMax, len(ids))]
		ids = ids[len(chunk):]
		pos := make(map[string]int, len(chunk))
		idArgs := make([]any, len(chunk))
		for i, id := range chunk {
			pos[id], idArgs[i] = i, id
		}
		page, err := s.queryAssets(` FROM assets a WHERE a.id IN (`+placeholders(len(chunk))+`)`, idArgs)
		if err != nil {
			return nil, 0, err
		}
		sort.Slice(page, func(i, j int) bool { return pos[page[i].ID] < pos[page[j].ID] })
		out = append(out, page...)
	}
	return out, total, nil
}

// GetAssetCounts returns summary counts for the sidebar navigation.
func (s *Store) GetAssetCounts() (AssetCounts, error) {
	c := AssetCounts{ByKind: map[string]int{
		AssetKindImage: 0, AssetKindVideo: 0, AssetKindAudio: 0, AssetKindFile: 0,
	}}
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM assets WHERE trashed_at IS NULL`).Scan(&c.All)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM assets WHERE trashed_at IS NULL AND favorite = 1`).Scan(&c.Favorite)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM assets a WHERE a.trashed_at IS NULL AND NOT EXISTS (SELECT 1 FROM asset_item_tags t WHERE t.asset_id = a.id)`).Scan(&c.Untagged)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM assets WHERE trashed_at IS NOT NULL`).Scan(&c.Trashed)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM assets a JOIN asset_local_status ls ON ls.asset_id = a.id WHERE a.trashed_at IS NULL AND ls.remote_missing = 1`).Scan(&c.Missing)
	if rows, err := s.db.Query(`SELECT kind, COUNT(*) FROM assets WHERE trashed_at IS NULL GROUP BY kind`); err == nil {
		for rows.Next() {
			var k string
			var n int
			if rows.Scan(&k, &n) == nil {
				c.ByKind[k] = n
			}
		}
		rows.Close()
	}
	return c, nil
}

// ListAssetObjectKeysBySource returns existing active object_keys -> etag for a source (for incremental scans).
func (s *Store) ListAssetKeysBySource(sourceID string) (map[string]struct {
	ID, ETag string
	Size     int64
}, error) {
	rows, err := s.db.Query(`SELECT id, object_key, etag, size_bytes FROM assets WHERE source_id=? AND trashed_at IS NULL`, sourceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]struct {
		ID, ETag string
		Size     int64
	}{}
	for rows.Next() {
		var id, key, etag string
		var sz int64
		if err := rows.Scan(&id, &key, &etag, &sz); err != nil {
			return nil, err
		}
		out[key] = struct {
			ID, ETag string
			Size     int64
		}{ID: id, ETag: etag, Size: sz}
	}
	return out, rows.Err()
}

// ---------- Tag Groups & Tags ----------

// EnsureDefaultAssetTagGroups seeds the 4 starter tag groups only if none exist yet.
func (s *Store) EnsureDefaultAssetTagGroups() error {
	var cnt int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM asset_tag_groups`).Scan(&cnt); err != nil || cnt > 0 {
		return err
	}
	defaults := []struct{ name, color string }{
		{"用途", "#3b82f6"},
		{"情绪", "#f59e0b"},
		{"风格", "#8b5cf6"},
		{"场景", "#10b981"},
	}
	for i, d := range defaults {
		_, _ = s.CreateAssetTagGroup(d.name, d.color, i)
	}
	return nil
}

func (s *Store) ListAssetTagGroups() ([]AssetTagGroup, error) {
	rows, err := s.db.Query(`SELECT id, name, color, sort_order, created_at, updated_at FROM asset_tag_groups ORDER BY sort_order ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AssetTagGroup{}
	for rows.Next() {
		var g AssetTagGroup
		if err := rows.Scan(&g.ID, &g.Name, &g.Color, &g.SortOrder, &g.CreatedAt, &g.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// GetAssetTagGroup returns one tag group; sql.ErrNoRows if it does not exist.
func (s *Store) GetAssetTagGroup(id string) (AssetTagGroup, error) {
	var g AssetTagGroup
	err := s.db.QueryRow(`SELECT id, name, color, sort_order, created_at, updated_at FROM asset_tag_groups WHERE id=?`, id).
		Scan(&g.ID, &g.Name, &g.Color, &g.SortOrder, &g.CreatedAt, &g.UpdatedAt)
	return g, err
}

func (s *Store) CreateAssetTagGroup(name, color string, sortOrder int) (AssetTagGroup, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return AssetTagGroup{}, errors.New("分组名称不能为空")
	}
	id := AssetTagGroupID(name)
	now := time.Now().UTC().Truncate(time.Second)
	_, err := s.db.Exec(`
		INSERT INTO asset_tag_groups (id, name, color, sort_order, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, color=CASE WHEN excluded.color != '' THEN excluded.color ELSE asset_tag_groups.color END, sort_order=excluded.sort_order, updated_at=excluded.updated_at
	`, id, name, strings.TrimSpace(color), sortOrder, now, now)
	if err != nil {
		return AssetTagGroup{}, err
	}
	s.RecordSyncChange(SyncModAssets, "tag_group", id, false)
	return AssetTagGroup{ID: id, Name: name, Color: strings.TrimSpace(color), SortOrder: sortOrder, CreatedAt: now, UpdatedAt: now}, nil
}

// UpdateAssetTagGroup edits a group. A new name gives it a new ID, see renameAssetTag.
func (s *Store) UpdateAssetTagGroup(id, name, color string, sortOrder int) (AssetTagGroup, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return AssetTagGroup{}, errors.New("分组名称不能为空")
	}
	if newID := AssetTagGroupID(name); newID != id {
		if err := s.renameAssetTagGroup(id, newID, name, strings.TrimSpace(color), sortOrder); err != nil {
			return AssetTagGroup{}, err
		}
		var g AssetTagGroup
		err := s.db.QueryRow(`SELECT id, name, color, sort_order, created_at, updated_at FROM asset_tag_groups WHERE id=?`, newID).
			Scan(&g.ID, &g.Name, &g.Color, &g.SortOrder, &g.CreatedAt, &g.UpdatedAt)
		return g, err
	}
	now := time.Now().UTC().Truncate(time.Second)
	res, err := s.db.Exec(`UPDATE asset_tag_groups SET name=?, color=?, sort_order=?, updated_at=? WHERE id=?`,
		name, strings.TrimSpace(color), sortOrder, now, id)
	if err != nil {
		return AssetTagGroup{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return AssetTagGroup{}, sql.ErrNoRows
	}
	s.RecordSyncChange(SyncModAssets, "tag_group", id, false)
	var g AssetTagGroup
	_ = s.db.QueryRow(`SELECT id, name, color, sort_order, created_at, updated_at FROM asset_tag_groups WHERE id=?`, id).
		Scan(&g.ID, &g.Name, &g.Color, &g.SortOrder, &g.CreatedAt, &g.UpdatedAt)
	return g, nil
}

// renameAssetTagGroup is renameAssetTag for groups: its tags move to the group of the new name.
func (s *Store) renameAssetTagGroup(oldID, newID, name, color string, sortOrder int) error {
	now := time.Now().UTC().Truncate(time.Second)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var created time.Time
	if err := tx.QueryRow(`SELECT created_at FROM asset_tag_groups WHERE id=?`, oldID).Scan(&created); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		INSERT INTO asset_tag_groups (id, name, color, sort_order, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET color=CASE WHEN asset_tag_groups.color='' THEN excluded.color ELSE asset_tag_groups.color END, updated_at=excluded.updated_at
	`, newID, name, color, sortOrder, created, now); err != nil {
		return err
	}
	tagIDs, err := queryStringsTx(tx, `SELECT id FROM asset_tags WHERE group_id=?`, oldID)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE asset_tags SET group_id=?, updated_at=? WHERE group_id=?`, newID, now, oldID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM asset_tag_groups WHERE id=?`, oldID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModAssets, "tag_group", newID, false)
	for _, id := range tagIDs {
		s.RecordSyncChange(SyncModAssets, "tag", id, false)
	}
	s.RecordSyncChange(SyncModAssets, "tag_group", oldID, true)
	return nil
}

func (s *Store) DeleteAssetTagGroup(id string) error {
	var affectedTags []string
	if rows, err := s.db.Query(`SELECT id FROM asset_tags WHERE group_id=?`, id); err == nil {
		for rows.Next() {
			var tid string
			if rows.Scan(&tid) == nil {
				affectedTags = append(affectedTags, tid)
			}
		}
		rows.Close()
	}
	now := time.Now().UTC().Truncate(time.Second)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, _ = tx.Exec(`UPDATE asset_tags SET group_id='', updated_at=? WHERE group_id=?`, now, id)
	res, err := tx.Exec(`DELETE FROM asset_tag_groups WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, tid := range affectedTags {
		s.RecordSyncChange(SyncModAssets, "tag", tid, false)
	}
	s.RecordSyncChange(SyncModAssets, "tag_group", id, true)
	return nil
}

func (s *Store) ListAssetTags() ([]AssetTag, error) {
	rows, err := s.db.Query(`
		SELECT t.id, t.group_id, t.name, t.color, t.sort_order, t.created_at, t.updated_at,
		       (SELECT COUNT(*) FROM asset_item_tags it JOIN assets a ON a.id = it.asset_id WHERE it.tag_id = t.id AND a.trashed_at IS NULL)
		FROM asset_tags t
		ORDER BY t.sort_order ASC, t.name COLLATE NOCASE ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AssetTag{}
	for rows.Next() {
		var t AssetTag
		if err := rows.Scan(&t.ID, &t.GroupID, &t.Name, &t.Color, &t.SortOrder, &t.CreatedAt, &t.UpdatedAt, &t.Count); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// GetAssetTag returns one tag without its count; sql.ErrNoRows if it does not exist.
func (s *Store) GetAssetTag(id string) (AssetTag, error) {
	var t AssetTag
	err := s.db.QueryRow(`SELECT id, group_id, name, color, sort_order, created_at, updated_at FROM asset_tags WHERE id=?`, id).
		Scan(&t.ID, &t.GroupID, &t.Name, &t.Color, &t.SortOrder, &t.CreatedAt, &t.UpdatedAt)
	return t, err
}

func (s *Store) CreateAssetTag(name, groupID, color string, sortOrder int) (AssetTag, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return AssetTag{}, errors.New("标签名不能为空")
	}
	id := AssetTagID(name)
	now := time.Now().UTC().Truncate(time.Second)
	_, err := s.db.Exec(`
		INSERT INTO asset_tags (id, group_id, name, color, sort_order, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name,
			group_id=CASE WHEN excluded.group_id != '' THEN excluded.group_id ELSE asset_tags.group_id END,
			color=CASE WHEN excluded.color != '' THEN excluded.color ELSE asset_tags.color END,
			updated_at=excluded.updated_at
	`, id, strings.TrimSpace(groupID), name, strings.TrimSpace(color), sortOrder, now, now)
	if err != nil {
		return AssetTag{}, err
	}
	s.RecordSyncChange(SyncModAssets, "tag", id, false)
	var out AssetTag
	_ = s.db.QueryRow(`SELECT id, group_id, name, color, sort_order, created_at, updated_at FROM asset_tags WHERE id=?`, id).
		Scan(&out.ID, &out.GroupID, &out.Name, &out.Color, &out.SortOrder, &out.CreatedAt, &out.UpdatedAt)
	return out, nil
}

// UpdateAssetTag edits a tag. A new name gives it a new ID, see renameAssetTag.
func (s *Store) UpdateAssetTag(id, name, groupID, color string, sortOrder int) (AssetTag, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return AssetTag{}, errors.New("标签名不能为空")
	}
	if newID := AssetTagID(name); newID != id {
		if err := s.renameAssetTag(id, newID, name, strings.TrimSpace(groupID), strings.TrimSpace(color), sortOrder); err != nil {
			return AssetTag{}, err
		}
		var out AssetTag
		err := s.db.QueryRow(`SELECT id, group_id, name, color, sort_order, created_at, updated_at FROM asset_tags WHERE id=?`, newID).
			Scan(&out.ID, &out.GroupID, &out.Name, &out.Color, &out.SortOrder, &out.CreatedAt, &out.UpdatedAt)
		return out, err
	}
	now := time.Now().UTC().Truncate(time.Second)
	res, err := s.db.Exec(`UPDATE asset_tags SET name=?, group_id=?, color=?, sort_order=?, updated_at=? WHERE id=?`,
		name, strings.TrimSpace(groupID), strings.TrimSpace(color), sortOrder, now, id)
	if err != nil {
		return AssetTag{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return AssetTag{}, sql.ErrNoRows
	}
	s.RecordSyncChange(SyncModAssets, "tag", id, false)
	var out AssetTag
	_ = s.db.QueryRow(`SELECT id, group_id, name, color, sort_order, created_at, updated_at FROM asset_tags WHERE id=?`, id).
		Scan(&out.ID, &out.GroupID, &out.Name, &out.Color, &out.SortOrder, &out.CreatedAt, &out.UpdatedAt)
	return out, nil
}

// renameAssetTag moves a tag to the ID of its new name. Tag IDs derive from names so that devices agree
// offline; keeping the old ID would let the next tag created under the old name rename this one back.
// If the new name already exists the two are merged and the existing tag keeps its group and colour.
func (s *Store) renameAssetTag(oldID, newID, name, groupID, color string, sortOrder int) error {
	now := time.Now().UTC().Truncate(time.Second)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var created time.Time
	if err := tx.QueryRow(`SELECT created_at FROM asset_tags WHERE id=?`, oldID).Scan(&created); err != nil {
		return err
	}
	if _, err := tx.Exec(`
		INSERT INTO asset_tags (id, group_id, name, color, sort_order, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			group_id=CASE WHEN asset_tags.group_id='' THEN excluded.group_id ELSE asset_tags.group_id END,
			color=CASE WHEN asset_tags.color='' THEN excluded.color ELSE asset_tags.color END,
			updated_at=excluded.updated_at
	`, newID, groupID, name, color, sortOrder, created, now); err != nil {
		return err
	}
	assetIDs, err := queryStringsTx(tx, `SELECT asset_id FROM asset_item_tags WHERE tag_id=?`, oldID)
	if err != nil {
		return err
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT OR IGNORE INTO asset_item_tags (asset_id, tag_id) SELECT asset_id, ? FROM asset_item_tags WHERE tag_id=?`, []any{newID, oldID}},
		{`DELETE FROM asset_item_tags WHERE tag_id=?`, []any{oldID}},
		{`UPDATE assets SET updated_at=? WHERE id IN (SELECT asset_id FROM asset_item_tags WHERE tag_id=?)`, []any{now, newID}},
		{`DELETE FROM asset_tags WHERE id=?`, []any{oldID}},
	} {
		if _, err := tx.Exec(q.sql, q.args...); err != nil {
			return err
		}
	}
	filterIDs, err := replaceTagInSavedFiltersTx(tx, oldID, newID, now)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModAssets, "tag", newID, false)
	for _, id := range assetIDs {
		s.RecordSyncChange(SyncModAssets, "asset", id, false)
	}
	for _, id := range filterIDs {
		s.RecordSyncChange(SyncModAssets, "saved_filter", id, false)
	}
	s.RecordSyncChange(SyncModAssets, "tag", oldID, true)
	return nil
}

// replaceTagInSavedFiltersTx points saved filters at the new tag ID and returns the ones it changed.
func replaceTagInSavedFiltersTx(tx *sql.Tx, oldID, newID string, now time.Time) ([]string, error) {
	ids, err := queryStringsTx(tx, `SELECT id FROM asset_saved_filters WHERE instr(query_json, ?) > 0`, oldID)
	if err != nil {
		return nil, err
	}
	var changed []string
	for _, id := range ids {
		var raw string
		if err := tx.QueryRow(`SELECT query_json FROM asset_saved_filters WHERE id=?`, id).Scan(&raw); err != nil {
			return nil, err
		}
		query := map[string]any{}
		if json.Unmarshal([]byte(raw), &query) != nil {
			continue
		}
		list, _ := query["tag_ids"].([]any)
		tagIDs := make([]string, 0, len(list))
		for _, v := range list {
			tid, _ := v.(string)
			if tid == oldID {
				tid = newID
			}
			tagIDs = append(tagIDs, tid)
		}
		if len(tagIDs) == 0 {
			continue
		}
		query["tag_ids"] = dedupStrings(tagIDs)
		out, err := json.Marshal(query)
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`UPDATE asset_saved_filters SET query_json=?, updated_at=? WHERE id=?`, string(out), now, id); err != nil {
			return nil, err
		}
		changed = append(changed, id)
	}
	return changed, nil
}

func (s *Store) DeleteAssetTag(id string) error {
	var affectedAssets []string
	if rows, err := s.db.Query(`SELECT asset_id FROM asset_item_tags WHERE tag_id=?`, id); err == nil {
		for rows.Next() {
			var aid string
			if rows.Scan(&aid) == nil {
				affectedAssets = append(affectedAssets, aid)
			}
		}
		rows.Close()
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, _ = tx.Exec(`DELETE FROM asset_item_tags WHERE tag_id=?`, id)
	res, err := tx.Exec(`DELETE FROM asset_tags WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, aid := range affectedAssets {
		s.RecordSyncChange(SyncModAssets, "asset", aid, false)
	}
	s.RecordSyncChange(SyncModAssets, "tag", id, true)
	return nil
}

// ---------- Collections (素材集 / 项目素材包) ----------

func (s *Store) ListAssetCollections() ([]AssetCollection, error) {
	rows, err := s.db.Query(`
		SELECT c.id, c.name, c.description, c.cover_asset_id, c.project_id, c.export_profile_json,
		       c.pinned, c.archived, c.sort_order, c.created_at, c.updated_at,
		       (SELECT COUNT(*) FROM asset_collection_items ci JOIN assets a ON a.id = ci.asset_id WHERE ci.collection_id = c.id AND a.trashed_at IS NULL)
		FROM asset_collections c
		ORDER BY c.pinned DESC, c.sort_order ASC, c.updated_at DESC, c.id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AssetCollection{}
	for rows.Next() {
		var c AssetCollection
		var epRaw string
		var pinned, archived int
		if err := rows.Scan(&c.ID, &c.Name, &c.Description, &c.CoverAssetID, &c.ProjectID, &epRaw,
			&pinned, &archived, &c.SortOrder, &c.CreatedAt, &c.UpdatedAt, &c.ItemCount); err != nil {
			return nil, err
		}
		c.Pinned = pinned != 0
		c.Archived = archived != 0
		c.ExportProfile = map[string]any{}
		_ = json.Unmarshal([]byte(epRaw), &c.ExportProfile)
		out = append(out, c)
	}
	return out, rows.Err()
}

// GetAssetCollection returns a single collection by ID.
func (s *Store) GetAssetCollection(id string) (AssetCollection, error) {
	var c AssetCollection
	var epRaw string
	var pinned, archived int
	err := s.db.QueryRow(`
		SELECT c.id, c.name, c.description, c.cover_asset_id, c.project_id, c.export_profile_json,
		       c.pinned, c.archived, c.sort_order, c.created_at, c.updated_at,
		       (SELECT COUNT(*) FROM asset_collection_items ci JOIN assets a ON a.id = ci.asset_id WHERE ci.collection_id = c.id AND a.trashed_at IS NULL)
		FROM asset_collections c
		WHERE c.id = ?
	`, id).Scan(&c.ID, &c.Name, &c.Description, &c.CoverAssetID, &c.ProjectID, &epRaw,
		&pinned, &archived, &c.SortOrder, &c.CreatedAt, &c.UpdatedAt, &c.ItemCount)
	if err != nil {
		return AssetCollection{}, err
	}
	c.Pinned = pinned != 0
	c.Archived = archived != 0
	c.ExportProfile = map[string]any{}
	_ = json.Unmarshal([]byte(epRaw), &c.ExportProfile)
	return c, nil
}

// ListAssetCollectionsByProject returns non-archived collections linked to a project_id (weak ref).
func (s *Store) ListAssetCollectionsByProject(projectID string) ([]AssetCollection, error) {
	rows, err := s.db.Query(`
		SELECT c.id, c.name, c.description, c.cover_asset_id, c.project_id, c.export_profile_json,
		       c.pinned, c.archived, c.sort_order, c.created_at, c.updated_at,
		       (SELECT COUNT(*) FROM asset_collection_items ci JOIN assets a ON a.id = ci.asset_id WHERE ci.collection_id = c.id AND a.trashed_at IS NULL)
		FROM asset_collections c
		WHERE c.project_id = ? AND c.archived = 0
		ORDER BY c.pinned DESC, c.sort_order ASC, c.updated_at DESC, c.id ASC
	`, strings.TrimSpace(projectID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AssetCollection{}
	for rows.Next() {
		var c AssetCollection
		var epRaw string
		var pinned, archived int
		if err := rows.Scan(&c.ID, &c.Name, &c.Description, &c.CoverAssetID, &c.ProjectID, &epRaw,
			&pinned, &archived, &c.SortOrder, &c.CreatedAt, &c.UpdatedAt, &c.ItemCount); err != nil {
			return nil, err
		}
		c.Pinned = pinned != 0
		c.Archived = archived != 0
		c.ExportProfile = map[string]any{}
		_ = json.Unmarshal([]byte(epRaw), &c.ExportProfile)
		out = append(out, c)
	}
	return out, rows.Err()
}

// ListAssetCollectionItems returns the ordered membership records (including per-item notes) for a collection.
func (s *Store) ListAssetCollectionItems(collectionID string) ([]AssetCollectionItem, error) {
	rows, err := s.db.Query(`
		SELECT collection_id, asset_id, sort_order, note, added_at
		FROM asset_collection_items
		WHERE collection_id = ?
		ORDER BY sort_order ASC, added_at ASC, asset_id ASC
	`, collectionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AssetCollectionItem{}
	for rows.Next() {
		var it AssetCollectionItem
		if err := rows.Scan(&it.CollectionID, &it.AssetID, &it.SortOrder, &it.Note, &it.AddedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *Store) CreateAssetCollection(in AssetCollection) (AssetCollection, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return AssetCollection{}, errors.New("素材集名称不能为空")
	}
	if in.ID == "" {
		in.ID = uuid.NewString()
	}
	if in.ExportProfile == nil {
		in.ExportProfile = map[string]any{}
	}
	epRaw, _ := json.Marshal(in.ExportProfile)
	now := time.Now().UTC().Truncate(time.Second)
	_, err := s.db.Exec(`
		INSERT INTO asset_collections (id, name, description, cover_asset_id, project_id, export_profile_json, pinned, archived, sort_order, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, in.ID, in.Name, strings.TrimSpace(in.Description), strings.TrimSpace(in.CoverAssetID), strings.TrimSpace(in.ProjectID),
		string(epRaw), boolToInt(in.Pinned), boolToInt(in.Archived), in.SortOrder, now, now)
	if err != nil {
		return AssetCollection{}, err
	}
	s.RecordSyncChange(SyncModAssets, "collection", in.ID, false)
	in.CreatedAt, in.UpdatedAt = now, now
	return in, nil
}

func (s *Store) UpdateAssetCollection(id string, in AssetCollection) (AssetCollection, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return AssetCollection{}, errors.New("素材集名称不能为空")
	}
	if in.ExportProfile == nil {
		in.ExportProfile = map[string]any{}
	}
	epRaw, _ := json.Marshal(in.ExportProfile)
	now := time.Now().UTC().Truncate(time.Second)
	res, err := s.db.Exec(`
		UPDATE asset_collections SET name=?, description=?, cover_asset_id=?, project_id=?, export_profile_json=?, pinned=?, archived=?, sort_order=?, updated_at=?
		WHERE id=?
	`, in.Name, strings.TrimSpace(in.Description), strings.TrimSpace(in.CoverAssetID), strings.TrimSpace(in.ProjectID),
		string(epRaw), boolToInt(in.Pinned), boolToInt(in.Archived), in.SortOrder, now, id)
	if err != nil {
		return AssetCollection{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return AssetCollection{}, sql.ErrNoRows
	}
	s.RecordSyncChange(SyncModAssets, "collection", id, false)
	in.ID = id
	in.UpdatedAt = now
	return in, nil
}

func (s *Store) DeleteAssetCollection(id string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, _ = tx.Exec(`DELETE FROM asset_collection_items WHERE collection_id=?`, id)
	res, err := tx.Exec(`DELETE FROM asset_collections WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModAssets, "collection", id, true)
	return nil
}

func (s *Store) AddAssetsToCollection(collectionID string, assetIDs []string) error {
	_, err := s.changeCollectionItems(collectionID, assetIDs, true)
	return err
}

func (s *Store) RemoveAssetsFromCollection(collectionID string, assetIDs []string) error {
	_, err := s.changeCollectionItems(collectionID, assetIDs, false)
	return err
}

// changeCollectionItems adds or removes members and returns how many memberships changed.
func (s *Store) changeCollectionItems(collectionID string, assetIDs []string, add bool) (int, error) {
	now := time.Now().UTC().Truncate(time.Second)
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var exists, maxOrd int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM asset_collections WHERE id=?`, collectionID).Scan(&exists); err != nil {
		return 0, err
	}
	if exists == 0 {
		return 0, errors.New("素材集不存在")
	}
	if err := tx.QueryRow(`SELECT COALESCE(MAX(sort_order), 0) FROM asset_collection_items WHERE collection_id=?`, collectionID).Scan(&maxOrd); err != nil {
		return 0, err
	}
	changed := 0
	for _, aid := range dedupStrings(assetIDs) {
		var res sql.Result
		if add {
			maxOrd++
			res, err = tx.Exec(`
				INSERT OR IGNORE INTO asset_collection_items (collection_id, asset_id, sort_order, note, added_at)
				SELECT ?, id, ?, '', ? FROM assets WHERE id=?
			`, collectionID, maxOrd, now, aid)
		} else {
			res, err = tx.Exec(`DELETE FROM asset_collection_items WHERE collection_id=? AND asset_id=?`, collectionID, aid)
		}
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			changed++
		}
	}
	if changed == 0 {
		return 0, nil
	}
	if _, err := tx.Exec(`UPDATE asset_collections SET updated_at=? WHERE id=?`, now, collectionID); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	s.RecordSyncChange(SyncModAssets, "collection", collectionID, false)
	return changed, nil
}

// OrderFirst as a move target puts the moved entries at the front; "" puts them at the end.
const OrderFirst = "first"

// moveBefore takes the moved IDs out of order and puts them, in the given sequence, before the entry target.
func moveBefore(order, moved []string, target string) ([]string, error) {
	present := make(map[string]bool, len(order))
	for _, id := range order {
		present[id] = true
	}
	moving := map[string]bool{}
	var block []string
	for _, id := range dedupStrings(moved) {
		if present[id] {
			moving[id] = true
			block = append(block, id)
		}
	}
	rest := make([]string, 0, len(order))
	at := -1
	for _, id := range order {
		if !moving[id] {
			if id == target {
				at = len(rest)
			}
			rest = append(rest, id)
		}
	}
	switch {
	case len(block) == 0:
		return order, nil
	case target == OrderFirst:
		at = 0
	case target == "":
		at = len(rest)
	case moving[target]:
		return order, nil // dropped onto itself
	case at < 0:
		return nil, errors.New("目标位置已不存在，请刷新后重试")
	}
	out := append(make([]string, 0, len(order)), rest[:at]...)
	out = append(out, block...)
	return append(out, rest[at:]...), nil
}

// MoveCollectionItems moves assets inside a collection before another member (OrderFirst or "" for the
// ends). Moving relative to a neighbour also works for a client that has loaded only part of the list.
func (s *Store) MoveCollectionItems(collectionID string, assetIDs []string, before string) error {
	items, err := s.ListAssetCollectionItems(collectionID)
	if err != nil {
		return err
	}
	order := make([]string, len(items))
	current := make(map[string]int, len(items))
	for i, it := range items {
		order[i], current[it.AssetID] = it.AssetID, it.SortOrder
	}
	next, err := moveBefore(order, assetIDs, before)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	changed := false
	for i, id := range next {
		if current[id] == i+1 {
			continue
		}
		if _, err := tx.Exec(`UPDATE asset_collection_items SET sort_order=? WHERE collection_id=? AND asset_id=?`, i+1, collectionID, id); err != nil {
			return err
		}
		changed = true
	}
	if !changed {
		return nil
	}
	if _, err := tx.Exec(`UPDATE asset_collections SET updated_at=? WHERE id=?`, time.Now().UTC().Truncate(time.Second), collectionID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModAssets, "collection", collectionID, false)
	return nil
}

// MoveAssetCollection moves a collection before another one in the sidebar ("" = end). Pinned and other
// collections are ordered separately.
func (s *Store) MoveAssetCollection(id, before string) error {
	list, err := s.ListAssetCollections()
	if err != nil {
		return err
	}
	var self *AssetCollection
	for i := range list {
		if list[i].ID == id {
			self = &list[i]
		}
	}
	if self == nil {
		return sql.ErrNoRows
	}
	var order []string
	current := map[string]int{}
	for _, c := range list {
		if c.Pinned == self.Pinned && c.Archived == self.Archived {
			order = append(order, c.ID)
			current[c.ID] = c.SortOrder
		}
	}
	next, err := moveBefore(order, []string{id}, before)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var changed []string
	for i, cid := range next {
		if current[cid] == i+1 {
			continue
		}
		if _, err := tx.Exec(`UPDATE asset_collections SET sort_order=? WHERE id=?`, i+1, cid); err != nil {
			return err
		}
		changed = append(changed, cid)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	for _, cid := range changed {
		s.RecordSyncChange(SyncModAssets, "collection", cid, false)
	}
	return nil
}

// ---------- Timecode Markers ----------

func (s *Store) ListAssetMarkers(assetID string) ([]AssetMarker, error) {
	rows, err := s.db.Query(`SELECT id, asset_id, start_ms, end_ms, label, color, note, created_at, updated_at FROM asset_markers WHERE asset_id=? ORDER BY start_ms ASC, created_at ASC`, assetID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AssetMarker{}
	for rows.Next() {
		var m AssetMarker
		if err := rows.Scan(&m.ID, &m.AssetID, &m.StartMs, &m.EndMs, &m.Label, &m.Color, &m.Note, &m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) CreateAssetMarker(in AssetMarker) (AssetMarker, error) {
	if strings.TrimSpace(in.AssetID) == "" {
		return AssetMarker{}, errors.New("缺少素材 ID")
	}
	if in.StartMs < 0 {
		in.StartMs = 0
	}
	if in.EndMs < in.StartMs {
		in.EndMs = 0
	}
	if in.ID == "" {
		in.ID = uuid.NewString()
	}
	now := time.Now().UTC().Truncate(time.Second)
	tx, err := s.db.Begin()
	if err != nil {
		return AssetMarker{}, err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`INSERT INTO asset_markers (id, asset_id, start_ms, end_ms, label, color, note, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		in.ID, in.AssetID, in.StartMs, in.EndMs, strings.TrimSpace(in.Label), strings.TrimSpace(in.Color), strings.TrimSpace(in.Note), now, now)
	if err != nil {
		return AssetMarker{}, err
	}
	_ = upsertAssetFTSTx(tx, in.AssetID)
	if err := tx.Commit(); err != nil {
		return AssetMarker{}, err
	}
	s.RecordSyncChange(SyncModAssets, "marker", in.ID, false)
	in.CreatedAt, in.UpdatedAt = now, now
	return in, nil
}

func (s *Store) UpdateAssetMarker(id string, in AssetMarker) (AssetMarker, error) {
	var assetID string
	if err := s.db.QueryRow(`SELECT asset_id FROM asset_markers WHERE id=?`, id).Scan(&assetID); err != nil {
		return AssetMarker{}, err
	}
	if in.StartMs < 0 {
		in.StartMs = 0
	}
	if in.EndMs < in.StartMs {
		in.EndMs = 0
	}
	now := time.Now().UTC().Truncate(time.Second)
	tx, err := s.db.Begin()
	if err != nil {
		return AssetMarker{}, err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`UPDATE asset_markers SET start_ms=?, end_ms=?, label=?, color=?, note=?, updated_at=? WHERE id=?`,
		in.StartMs, in.EndMs, strings.TrimSpace(in.Label), strings.TrimSpace(in.Color), strings.TrimSpace(in.Note), now, id)
	if err != nil {
		return AssetMarker{}, err
	}
	_ = upsertAssetFTSTx(tx, assetID)
	if err := tx.Commit(); err != nil {
		return AssetMarker{}, err
	}
	s.RecordSyncChange(SyncModAssets, "marker", id, false)
	in.ID, in.AssetID, in.UpdatedAt = id, assetID, now
	return in, nil
}

func (s *Store) DeleteAssetMarker(id string) error {
	var assetID string
	if err := s.db.QueryRow(`SELECT asset_id FROM asset_markers WHERE id=?`, id).Scan(&assetID); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`DELETE FROM asset_markers WHERE id=?`, id)
	if err != nil {
		return err
	}
	_ = upsertAssetFTSTx(tx, assetID)
	if err := tx.Commit(); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModAssets, "marker", id, true)
	return nil
}

// ---------- Saved Smart Filters ----------

func (s *Store) ListAssetSavedFilters() ([]AssetSavedFilter, error) {
	rows, err := s.db.Query(`SELECT id, name, icon, query_json, sort_order, created_at, updated_at FROM asset_saved_filters ORDER BY sort_order ASC, created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AssetSavedFilter{}
	for rows.Next() {
		var f AssetSavedFilter
		var qRaw string
		if err := rows.Scan(&f.ID, &f.Name, &f.Icon, &qRaw, &f.SortOrder, &f.CreatedAt, &f.UpdatedAt); err != nil {
			return nil, err
		}
		f.Query = map[string]any{}
		_ = json.Unmarshal([]byte(qRaw), &f.Query)
		out = append(out, f)
	}
	return out, rows.Err()
}

func (s *Store) CreateAssetSavedFilter(in AssetSavedFilter) (AssetSavedFilter, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return AssetSavedFilter{}, errors.New("筛选视图名称不能为空")
	}
	if in.ID == "" {
		in.ID = uuid.NewString()
	}
	if in.Query == nil {
		in.Query = map[string]any{}
	}
	qRaw, _ := json.Marshal(in.Query)
	now := time.Now().UTC().Truncate(time.Second)
	_, err := s.db.Exec(`INSERT INTO asset_saved_filters (id, name, icon, query_json, sort_order, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		in.ID, in.Name, strings.TrimSpace(in.Icon), string(qRaw), in.SortOrder, now, now)
	if err != nil {
		return AssetSavedFilter{}, err
	}
	s.RecordSyncChange(SyncModAssets, "saved_filter", in.ID, false)
	in.CreatedAt, in.UpdatedAt = now, now
	return in, nil
}

// UpdateAssetSavedFilter changes the fields given in the patch.
func (s *Store) UpdateAssetSavedFilter(id string, patch AssetSavedFilterPatch) (AssetSavedFilter, error) {
	var f AssetSavedFilter
	var qRaw string
	if err := s.db.QueryRow(`SELECT id, name, icon, query_json, sort_order, created_at FROM asset_saved_filters WHERE id=?`, id).
		Scan(&f.ID, &f.Name, &f.Icon, &qRaw, &f.SortOrder, &f.CreatedAt); err != nil {
		return AssetSavedFilter{}, err
	}
	f.Query = map[string]any{}
	_ = json.Unmarshal([]byte(qRaw), &f.Query)
	if patch.Name != nil {
		if f.Name = strings.TrimSpace(*patch.Name); f.Name == "" {
			return AssetSavedFilter{}, errors.New("筛选视图名称不能为空")
		}
	}
	if patch.Query != nil {
		f.Query = patch.Query
	}
	raw, err := json.Marshal(f.Query)
	if err != nil {
		return AssetSavedFilter{}, err
	}
	f.UpdatedAt = time.Now().UTC().Truncate(time.Second)
	if _, err := s.db.Exec(`UPDATE asset_saved_filters SET name=?, query_json=?, updated_at=? WHERE id=?`, f.Name, string(raw), f.UpdatedAt, id); err != nil {
		return AssetSavedFilter{}, err
	}
	s.RecordSyncChange(SyncModAssets, "saved_filter", id, false)
	return f, nil
}

func (s *Store) DeleteAssetSavedFilter(id string) error {
	res, err := s.db.Exec(`DELETE FROM asset_saved_filters WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	s.RecordSyncChange(SyncModAssets, "saved_filter", id, true)
	return nil
}

// ---------- Media Cache (cache.db, regenerable, NEVER synced) ----------

func (s *Store) GetAssetMediaCache(assetID string) (AssetMediaCache, error) {
	if s.cacheDB == nil {
		return AssetMediaCache{}, sql.ErrNoRows
	}
	var c AssetMediaCache
	err := s.cacheDB.QueryRow(`
		SELECT asset_id, fingerprint, thumb_rel, sprite_rel, sprite_meta_json, waveform_json, byte_size, last_accessed_at
		FROM asset_media_cache WHERE asset_id=?
	`, assetID).Scan(&c.AssetID, &c.Fingerprint, &c.ThumbRel, &c.SpriteRel, &c.SpriteMetaJSON, &c.WaveformJSON, &c.ByteSize, &c.LastAccessedAt)
	if err == nil {
		_, _ = s.cacheDB.Exec(`UPDATE asset_media_cache SET last_accessed_at=? WHERE asset_id=?`, time.Now().Unix(), assetID)
	}
	return c, err
}

func (s *Store) UpsertAssetMediaCache(c AssetMediaCache) error {
	if s.cacheDB == nil {
		return nil
	}
	if c.SpriteMetaJSON == "" {
		c.SpriteMetaJSON = "{}"
	}
	if c.WaveformJSON == "" {
		c.WaveformJSON = "[]"
	}
	c.LastAccessedAt = time.Now().Unix()
	_, err := s.cacheDB.Exec(`
		INSERT INTO asset_media_cache (asset_id, fingerprint, thumb_rel, sprite_rel, sprite_meta_json, waveform_json, byte_size, last_accessed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(asset_id) DO UPDATE SET
			fingerprint=excluded.fingerprint,
			thumb_rel=CASE WHEN excluded.thumb_rel != '' THEN excluded.thumb_rel ELSE asset_media_cache.thumb_rel END,
			sprite_rel=CASE WHEN excluded.sprite_rel != '' THEN excluded.sprite_rel ELSE asset_media_cache.sprite_rel END,
			sprite_meta_json=CASE WHEN excluded.sprite_meta_json != '{}' THEN excluded.sprite_meta_json ELSE asset_media_cache.sprite_meta_json END,
			waveform_json=CASE WHEN excluded.waveform_json != '[]' THEN excluded.waveform_json ELSE asset_media_cache.waveform_json END,
			byte_size=excluded.byte_size,
			last_accessed_at=excluded.last_accessed_at
	`, c.AssetID, c.Fingerprint, c.ThumbRel, c.SpriteRel, c.SpriteMetaJSON, c.WaveformJSON, c.ByteSize, c.LastAccessedAt)
	return err
}

func (s *Store) DeleteAssetMediaCache(assetID string) error {
	if s.cacheDB == nil {
		return nil
	}
	_, err := s.cacheDB.Exec(`DELETE FROM asset_media_cache WHERE asset_id=?`, assetID)
	return err
}

func (s *Store) AssetMediaCacheStats() (count int, totalBytes int64) {
	if s.cacheDB == nil {
		return 0, 0
	}
	_ = s.cacheDB.QueryRow(`SELECT COUNT(*), COALESCE(SUM(byte_size), 0) FROM asset_media_cache`).Scan(&count, &totalBytes)
	return count, totalBytes
}

// EvictAssetMediaCacheLRU returns relative file paths removed to keep total cache under maxBytes.
func (s *Store) EvictAssetMediaCacheLRU(maxBytes int64) ([]string, error) {
	if s.cacheDB == nil || maxBytes <= 0 {
		return nil, nil
	}
	_, total := s.AssetMediaCacheStats()
	if total <= maxBytes {
		return nil, nil
	}
	rows, err := s.cacheDB.Query(`SELECT asset_id, thumb_rel, sprite_rel, byte_size FROM asset_media_cache ORDER BY last_accessed_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var evictedIDs []string
	var files []string
	for rows.Next() && total > maxBytes {
		var id, tr, sr string
		var sz int64
		if rows.Scan(&id, &tr, &sr, &sz) == nil {
			evictedIDs = append(evictedIDs, id)
			if tr != "" {
				files = append(files, tr)
			}
			if sr != "" {
				files = append(files, sr)
			}
			total -= sz
		}
	}
	for _, id := range evictedIDs {
		_, _ = s.cacheDB.Exec(`DELETE FROM asset_media_cache WHERE asset_id=?`, id)
	}
	return files, nil
}

// ---------- FTS5 Helpers ----------

func upsertAssetFTSTx(tx *sql.Tx, assetID string) error {
	var title, filename, note, aiSum, aiOCR, licName, attr string
	err := tx.QueryRow(`SELECT title, filename, note, ai_summary, ai_ocr, license_source_name, attribution_text FROM assets WHERE id=?`, assetID).
		Scan(&title, &filename, &note, &aiSum, &aiOCR, &licName, &attr)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			_, _ = tx.Exec(`DELETE FROM assets_fts WHERE asset_id=?`, assetID)
			return nil
		}
		return err
	}
	var markerParts []string
	if rows, mErr := tx.Query(`SELECT label, note FROM asset_markers WHERE asset_id=?`, assetID); mErr == nil {
		for rows.Next() {
			var l, n string
			if rows.Scan(&l, &n) == nil {
				if l != "" {
					markerParts = append(markerParts, l)
				}
				if n != "" {
					markerParts = append(markerParts, n)
				}
			}
		}
		rows.Close()
	}
	_, _ = tx.Exec(`DELETE FROM assets_fts WHERE asset_id=?`, assetID)
	_, err = tx.Exec(`INSERT INTO assets_fts (asset_id, title, filename, note, ai_summary, ai_ocr, license_source_name, attribution_text, markers_text) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		assetID, title, filename, note, aiSum, aiOCR, licName, attr, strings.Join(markerParts, " "))
	return err
}

// RebuildAssetsFTS clears and regenerates the assets_fts index from current rows.
func (s *Store) RebuildAssetsFTS() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM assets_fts`); err != nil {
		return err
	}
	rows, err := tx.Query(`SELECT id FROM assets`)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		if err := upsertAssetFTSTx(tx, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---------- Internal helpers ----------

func dedupStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

func prefixedCols(alias, cols string) string {
	parts := strings.Split(cols, ",")
	for i, p := range parts {
		parts[i] = alias + "." + strings.TrimSpace(p)
	}
	return strings.Join(parts, ", ")
}

func buildFTSQuery(raw string) string {
	fields := strings.Fields(raw)
	var terms []string
	for _, f := range fields {
		f = strings.ReplaceAll(f, `"`, "")
		f = strings.TrimSpace(f)
		if f != "" {
			terms = append(terms, `"`+f+`"*`)
		}
	}
	return strings.Join(terms, " AND ")
}

func hexColorNear(c1, c2 string, maxDist float64) bool {
	r1, g1, b1, ok1 := parseHexColor(c1)
	r2, g2, b2, ok2 := parseHexColor(c2)
	if !ok1 || !ok2 {
		return false
	}
	dr, dg, db := float64(r1-r2), float64(g1-g2), float64(b1-b2)
	return math.Sqrt(dr*dr+dg*dg+db*db) <= maxDist
}

func parseHexColor(s string) (int, int, int, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) != 6 {
		return 0, 0, 0, false
	}
	var r, g, b int
	if _, err := fmt.Sscanf(s, "%02x%02x%02x", &r, &g, &b); err != nil {
		return 0, 0, 0, false
	}
	return r, g, b, true
}
