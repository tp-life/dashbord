// Package contract is the collect (收藏) module's public protocol: capability IDs with their
// request and response types. It is a leaf package (standard library and workbench/broker only), see
// docs/plans/service-registry-architecture.md §0. `.v1` types only ever gain optional fields.
package contract

import "github.com/tp-life/workbench/broker"

// ModuleID is the collect module's ID.
const ModuleID = "collect"

// Capabilities provided by collect (quick_save / lookup_sources / get_card / search still take
// their own JSON shapes).
var (
	// GetItemV1 reads one collect item's metadata (not its body or snapshot); Found is false for
	// unknown items and items in the recycle bin.
	GetItemV1 = broker.Cap[GetItemReq, GetItemRes]("collect.get_item.v1")
	// LocalFileV1 locates a collected file cached on this device by its SHA-256 (compiled modules
	// only; needs the host's file_browser capability).
	LocalFileV1 = broker.Cap[LocalFileReq, LocalFileRes]("collect.local_file.v1")
	// RSSSourcesV1 lists the "rss:<article id>" sources of live collect items (compiled modules
	// only): 阅读 keeps those articles when pruning.
	RSSSourcesV1 = broker.Cap[RSSSourcesReq, RSSSourcesRes]("collect.rss_sources.v1")
)

// RSSSourcesReq is RSSSourcesV1's request.
type RSSSourcesReq struct{}

// RSSSourcesRes is RSSSourcesV1's response, sorted.
type RSSSourcesRes struct {
	Sources []string `json:"sources"`
}

// GetItemReq is GetItemV1's request.
type GetItemReq struct {
	ID string `json:"id"`
}

// GetItemRes is GetItemV1's response.
type GetItemRes struct {
	Found bool  `json:"found"`
	Item  *Item `json:"item,omitempty"`
}

// Item is a collect item's metadata. FileName / FileMIME are set when the item carries a file.
type Item struct {
	ID          string         `json:"id"`
	Kind        string         `json:"kind"`
	Title       string         `json:"title"`
	URL         string         `json:"url"`
	Note        string         `json:"note"`
	Source      string         `json:"source"`
	SourceLabel string         `json:"source_label"`
	Meta        map[string]any `json:"meta"`
	FileSHA256  string         `json:"file_sha256,omitempty"`
	FileName    string         `json:"file_name,omitempty"`
	FileMIME    string         `json:"file_mime,omitempty"`
}

// LocalFileReq is LocalFileV1's request.
type LocalFileReq struct {
	SHA string `json:"sha"`
}

// LocalFileRes is LocalFileV1's response.
type LocalFileRes struct {
	Path  string `json:"path"`
	Found bool   `json:"found"`
}

// GetCardV1 returns a collect item's render card (published notes embed it).
var GetCardV1 = broker.Cap[GetCardReq, Card]("collect.get_card.v1")

// GetCardReq names a collect item.
type GetCardReq struct {
	ID string `json:"id"`
}

// Card is the item's render summary; Found is false for unknown or deleted items.
type Card struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Kind    string `json:"kind"`
	Note    string `json:"note"`
	Content string `json:"content"`
	Source  string `json:"source"`
	Found   bool   `json:"found"`
}
