// Package contract is assets' (素材中心) public capability contract: IDs and request/response shapes
// only.
package contract

import (
	"time"

	"github.com/tp-life/workbench/broker"
)

// ModuleID is the provider module's ID.
const ModuleID = "assets"

// UploadSourceV1 returns an asset source with its decrypted object-store credentials, so notes can
// upload images straight into it (compiled_only: the secret never reaches plugins or connectors).
var UploadSourceV1 = broker.Cap[UploadSourceReq, UploadSource]("assets.upload_source.v1")

// UploadSourceReq names an asset source.
type UploadSourceReq struct {
	ID string `json:"id"`
}

// UploadSource is an S3-compatible asset source and its credentials.
type UploadSource struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Kind         string `json:"kind"`
	ReadOnly     bool   `json:"read_only"`
	UploadPrefix string `json:"upload_prefix,omitempty"`
	Endpoint     string `json:"endpoint"`
	Region       string `json:"region,omitempty"`
	Bucket       string `json:"bucket"`
	AccessKey    string `json:"access_key"`
	SecretKey    string `json:"secret_key"`
	PathStyle    bool   `json:"path_style,omitempty"`
	PublicACL    bool   `json:"public_acl,omitempty"`
	PublicBase   string `json:"public_base,omitempty"`
}

// ResolveUploadV1 turns a file name into an object key under the source's upload prefix (or
// CustomPrefix), expanding {yyyy}/{mm}/{dd} at At and enforcing the source's prefix allow-list
// (compiled_only).
var ResolveUploadV1 = broker.Cap[ResolveUploadReq, ResolveUploadRes]("assets.resolve_upload.v1")

// ResolveUploadReq is the upload target.
type ResolveUploadReq struct {
	SourceID     string    `json:"source_id"`
	CustomPrefix string    `json:"custom_prefix,omitempty"`
	FileName     string    `json:"file_name"`
	At           time.Time `json:"at,omitzero"`
}

// ResolveUploadRes is the object key to upload to.
type ResolveUploadRes struct {
	Key string `json:"key"`
}

// RegisterUploadV1 records an object another module uploaded into a source as an asset (origin is
// the caller, license "owned"; compiled_only).
var RegisterUploadV1 = broker.Cap[Upload, RegisterUploadRes]("assets.register_upload.v1")

// Upload describes an uploaded object.
type Upload struct {
	SourceID  string `json:"source_id"`
	ObjectKey string `json:"object_key"`
	Kind      string `json:"kind"` // image | audio | video | file
	Title     string `json:"title,omitempty"`
	Filename  string `json:"filename,omitempty"`
	MimeType  string `json:"mime_type,omitempty"`
	SizeBytes int64  `json:"size_bytes,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
}

// RegisterUploadRes is empty: registration is best effort.
type RegisterUploadRes struct{}
