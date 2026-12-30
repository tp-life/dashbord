// 包 contract 仅供笔记模块声明版本化消息和能力。外部消费者按协议独立声明本地消息。
// v1 兼容扩展仅增加可选字段，旧请求继续使用原语义。
package contract

import (
	"time"

	"github.com/tp-life/workbench/broker"
)

// ModuleID is the notes module's ID.
const ModuleID = "notes"

// Capabilities provided by notes.
var (
	// CreateV1 creates a note from Markdown (or HTML, converted through rss.html_to_markdown.v1).
	CreateV1 = broker.Cap[CreateReq, Note]("notes.create.v1")
	// AppendV1 appends Markdown (or sanitized HTML) to an unlocked note.
	AppendV1 = broker.Cap[AppendReq, AppendRes]("notes.append.v1")
	// AppendDailyV1 appends a flash note / excerpt to the daily note of a date.
	AppendDailyV1 = broker.Cap[DailyAppendReq, DailyAppendRes]("notes.append_daily.v1")
	// SearchV1 lists active notes by title, parent or tag (never note bodies).
	SearchV1 = broker.Cap[SearchReq, SearchRes]("notes.search.v1")
	// ListV1 lists every active note's metadata (compiled modules only).
	ListV1 = broker.Cap[ListReq, ListRes]("notes.list.v1")
	// GetMarkdownV1 reads one unlocked, non-AI-excluded note body (compiled modules only).
	GetMarkdownV1 = broker.Cap[GetMarkdownReq, MarkdownRes]("notes.get_markdown.v1")
	// DecryptLockV1 decrypts one locked note's body with its password (compiled modules only).
	DecryptLockV1 = broker.Cap[DecryptLockReq, DecryptLockRes]("notes.decrypt_lock.v1")
	// MetaV1 reads notes' metadata by ID (compiled modules only), for modules that reference notes
	// weakly (titles, existence, linked-note lists).
	MetaV1 = broker.Cap[MetaReq, MetaRes]("notes.meta.v1")
	// ScanContentV1 lists the unlocked notes whose body contains a marker (compiled modules only),
	// for modules indexing their own references inside notes (embedded blocks, file URLs).
	ScanContentV1 = broker.Cap[ScanContentReq, ScanContentRes]("notes.scan_content.v1")
)

// Events emitted by notes.
const (
	// EventPurged is published after a note is permanently deleted (payload PurgedEvent).
	EventPurged = "notes.purged"
	// EventRefsChanged is published after an unlocked note body was written, locally or from sync
	// (payload RefsChangedEvent): modules indexing their embedded blocks rebuild that note's entries.
	EventRefsChanged = "notes.refs_changed"
)

// Frontend slots owned by notes.
const (
	SlotToolbarActions  = "notes.toolbar.actions"
	SlotEditorSlash     = "notes.editor.slash"
	SlotContentBlock    = "notes.content.block"
	SlotEditorSelection = "notes.editor.selection"
)

// PurgedEvent is EventPurged's payload. FromSync is set when a remote tombstone purged the note
// (subscribers must then not record sync changes of their own, to avoid sync loops).
type PurgedEvent struct {
	NoteID   string `json:"note_id"`
	FromSync bool   `json:"from_sync,omitempty"`
}

// RefsChangedEvent is EventRefsChanged's payload: the note's embedded-block references by kind
// (the X of data-X="<id>", e.g. "collect", "warning"), each sorted and unique. A kind missing from
// Refs has no references left in the note.
type RefsChangedEvent struct {
	NoteID   string              `json:"note_id"`
	Refs     map[string][]string `json:"refs,omitempty"`
	FromSync bool                `json:"from_sync,omitempty"`
}

// MetaReq is MetaV1's request: unknown IDs are left out of the answer, trashed notes too unless
// IncludeTrashed.
type MetaReq struct {
	IDs            []string `json:"ids"`
	IncludeTrashed bool     `json:"include_trashed,omitempty"`
}

// MetaRes is MetaV1's response, newest first. Content is always empty; Excerpt is set for
// unlocked notes.
type MetaRes struct {
	Notes []Note `json:"notes"`
}

// ScanContentReq is ScanContentV1's request. Contains is a literal substring (an empty one matches
// nothing); trashed notes are scanned only with IncludeTrashed.
type ScanContentReq struct {
	Contains       string `json:"contains"`
	IncludeTrashed bool   `json:"include_trashed,omitempty"`
}

// ScanContentRes is ScanContentV1's response.
type ScanContentRes struct {
	Notes []NoteBody `json:"notes"`
}

// NoteBody is one unlocked note's ID and body.
type NoteBody struct {
	ID      string `json:"id"`
	Content string `json:"content"`
}

// CreateReq 描述创建请求。要求核对时必须给出固定标识，且不允许覆盖已有内容。
type CreateReq struct {
	VerifyCreate bool   `json:"verify_create,omitempty"`
	ID           string `json:"id,omitempty"`
	ParentID     string `json:"parent_id,omitempty"`
	Title        string `json:"title"`
	Markdown     string `json:"markdown,omitempty"`
	HTML         string `json:"html,omitempty"`
	SourceURL    string `json:"source_url,omitempty"`
	Overwrite    bool   `json:"overwrite,omitempty"`
	Source       string `json:"source,omitempty"`
	// Icon is a new note's icon (an emoji); an overwrite keeps the existing one.
	Icon string `json:"icon,omitempty"`
}

// Note is a note as CreateV1 returns it (the notes module's full note JSON).
type Note struct {
	// 仅在调用方要求并成功核对创建时返回，旧调用保持原有响应形状。
	VerifiedCreate bool       `json:"verified_create,omitempty"`
	ID             string     `json:"id"`
	ParentID       string     `json:"parent_id"`
	Title          string     `json:"title"`
	Icon           string     `json:"icon"`
	Content        string     `json:"content"`
	Pinned         bool       `json:"pinned"`
	SortOrder      int        `json:"sort_order"`
	AIExclude      bool       `json:"ai_exclude"`
	Tags           []string   `json:"tags"`
	Locked         bool       `json:"locked"`
	Unlocked       bool       `json:"unlocked,omitempty"`
	Excerpt        string     `json:"excerpt,omitempty"`
	DeletedAt      *time.Time `json:"deleted_at,omitempty"`
	TrashBatch     string     `json:"trash_batch,omitempty"`
	TrashDevice    string     `json:"trash_device,omitempty"`
	RevisionCount  int        `json:"revision_count,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// AppendReq 是追加请求。带版本时只允许向用户读取的那一版追加，旧调用方未提供时仍按原有方式追加。
type AppendReq struct {
	// 条件追加把正文放在独立字段中。旧提供者无法识别时只会看到空正文，避免静默降级成无条件写入。
	Conditional *ConditionalAppend `json:"conditional,omitempty"`
	NoteID      string             `json:"note_id"`
	Markdown    string             `json:"markdown,omitempty"`
	HTML        string             `json:"html,omitempty"`
	SourceURL   string             `json:"source_url,omitempty"`
}

// ConditionalAppend 将预期版本和正文绑定为一条命令，缺失版本时禁止退回普通追加。
type ConditionalAppend struct {
	ExpectedUpdatedAt time.Time `json:"expected_updated_at"`
	Markdown          string    `json:"markdown"`
}

// AppendRes 只返回追加回执，不能据此读取已有正文。
type AppendRes struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	ParentID  string    `json:"parent_id,omitempty"`
	Locked    bool      `json:"locked"`
	UpdatedAt time.Time `json:"updated_at"`
}

// DailyAppendReq is AppendDailyV1's request.
type DailyAppendReq struct {
	// 首次投递前生成，补发时复用同一标识和采集时间。
	CaptureID string `json:"capture_id,omitempty"`
	Date      string `json:"date,omitempty"`
	Time      string `json:"time,omitempty"`
	Title     string `json:"title,omitempty"`
	URL       string `json:"url,omitempty"`
	Site      string `json:"site,omitempty"`
	Quote     string `json:"quote,omitempty"`
	QuoteHTML string `json:"quote_html,omitempty"`
	Note      string `json:"note,omitempty"`
	Markdown  string `json:"markdown,omitempty"`
}

// DailyAppendRes is AppendDailyV1's response.
type DailyAppendRes struct {
	Date        string `json:"date"`
	Exists      bool   `json:"exists"`
	NoteID      string `json:"note_id,omitempty"`
	Title       string `json:"title,omitempty"`
	FolderTitle string `json:"folder_title,omitempty"`
}

// SearchReq is SearchV1's request (all filters optional).
type SearchReq struct {
	// LinkableOnly 仅按标题查找可关联的目录项，要求完整祖先链且无锁定或回收节点。
	LinkableOnly bool   `json:"linkable_only,omitempty"`
	Query        string `json:"query,omitempty"`
	ParentID     string `json:"parent_id,omitempty"`
	Tag          string `json:"tag,omitempty"`
}

// SearchRes is SearchV1's response (at most 50 notes).
type SearchRes struct {
	// LinkableOnly 确认已执行过滤，旧提供者不回显时，消费者不能把普通搜索结果当成已授权目标。
	LinkableOnly bool         `json:"linkable_only,omitempty"`
	Notes        []SearchItem `json:"notes"`
}

// SearchItem is one SearchV1 hit. Tags are left out for locked notes.
type SearchItem struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	ParentID  string    `json:"parent_id,omitempty"`
	Locked    bool      `json:"locked"`
	Pinned    bool      `json:"pinned"`
	Tags      []string  `json:"tags,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ListReq is ListV1's request. IncludeContent adds the bodies of unlocked, non-AI-excluded notes.
type ListReq struct {
	IncludeContent bool `json:"include_content,omitempty"`
}

// ListRes is ListV1's response.
type ListRes struct {
	Notes []ListItem `json:"notes"`
}

// ListItem is one active note in ListV1 (AIExclude includes inherited exclusion). Content is set
// only when ListReq.IncludeContent asked for it, and never for locked or AI-excluded notes.
type ListItem struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	ParentID  string    `json:"parent_id,omitempty"`
	Locked    bool      `json:"locked"`
	AIExclude bool      `json:"ai_exclude"`
	UpdatedAt time.Time `json:"updated_at"`
	Icon      string    `json:"icon,omitempty"`
	Pinned    bool      `json:"pinned,omitempty"`
	SortOrder int       `json:"sort_order,omitempty"`
	Excerpt   string    `json:"excerpt,omitempty"`
	Content   string    `json:"content,omitempty"`
}

// GetMarkdownReq is GetMarkdownV1's request.
type GetMarkdownReq struct {
	ID string `json:"id"`
}

// MarkdownRes is GetMarkdownV1's response; Content is empty for locked or AI-excluded notes.
type MarkdownRes struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Content   string    `json:"content"`
	Locked    bool      `json:"locked"`
	AIExclude bool      `json:"ai_exclude"`
	UpdatedAt time.Time `json:"updated_at"`
}

// DecryptLockReq is DecryptLockV1's request.
type DecryptLockReq struct {
	ID       string `json:"id"`
	Password string `json:"password"`
}

// DecryptLockRes is DecryptLockV1's response: the locked note's plaintext Markdown.
type DecryptLockRes struct {
	ID      string `json:"id"`
	Content string `json:"content"`
}
