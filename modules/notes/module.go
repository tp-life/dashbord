// Package notes is the "笔记" module: a notebook of nested Markdown pages that can be published
// to deploy hosts as .md files or rendered standalone .html pages.
package notes

import (
	"context"
	"dashbord/modules/hostkit/period"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const publishTimeout = 45 * time.Second

// Module implements module.Module, module.Migrator, module.Summarizer, module.HomeContributor,
// module.WeeklyReporter, and syncer.Provider.
type Module struct {
	st *Store
	// assetsDir holds images uploaded with the local image store.
	assetsDir string
	blobOpen  func(context.Context, string) (*syncer.SealedBlobStore, error)
	blobSlot  chan struct{}
	// 只标识当前工作区，不保存口令，也不作为登录凭证。
	offlineWorkspace string
	Events           *events.Bus
	// Calendar lets rendered notes show schedule data (set in host; may be nil).
	Calendar CalendarSource
	// Market lets rendered notes show market quote & chart snapshots (set in host; may be nil).
	Market MarketSource
	// Warnings lets rendered notes show embedded warning text/level (set in host; may be nil).
	Warnings WarningSource
	// Collect renders embedded 收藏 blocks as static cards in published notes (set in host; may be nil).
	Collect CollectSource
	// AI powers in-editor diagram generation (set in host; may be nil).
	AI DiagramLLM
	// 工作台查询只能走已登记的宿主能力。授权与撤销凭据仅在本机进程内存存活，不参与同步或备份。
	workbench evidenceSearch
	// 当前宿主可选的任务解析端口，未装配时仍保留笔记中的全部稳定引用。
	lookupDecision decisionLookup
	grants         aiGrants
	// ObjectStoreFactory creates an S3/OSS client for remote image/attachment uploads (optional).
	ObjectStoreFactory func(cfg ObjectStoreConfig) (ObjectStoreClient, error)
	// AssetSourceBridge connects uploads to an optional host asset center (optional).
	AssetSourceBridge AssetSourceBridge
	// HostLookup resolves a publish target host_id to its display name (optional).
	HostLookup func(hostID string) (string, error)
	// HostDial opens a remote file writer to a publish target host_id (optional).
	HostDial func(ctx context.Context, hostID string) (RemoteWriter, error)
	// IsEnabled reports whether the notes feature is enabled on this device (nil = always enabled).
	IsEnabled func() bool
	// PublicOnly, when returning true, blocks loopback/private/metadata probe requests (server mode).
	PublicOnly func() bool
	unlock     *unlockSessions

	importMu sync.Mutex
	stopMu   sync.Mutex
	stop     chan struct{}
	done     chan struct{}
}

func New(wb *wbstore.Store, assetsDir string) *Module {
	return NewWithStore(NewStore(wb), assetsDir)
}

// NewWithStore constructs a notes Module around a pre-configured *Store (e.g. with custom StoreHooks).
func NewWithStore(st *Store, assetsDir string) *Module {
	return &Module{
		st:        st,
		assetsDir: assetsDir,
		blobSlot:  make(chan struct{}, 1),
		unlock:    newUnlockSessions(),
	}
}

// Store returns the module's SQLite store wrapper.
func (m *Module) Store() *Store { return m.st }

// Migrations returns the module's SQLite migrations (`notes_*` tables).
func (m *Module) Migrations() []module.Migration { return Migrations() }

// SyncAdapter implements syncer.Provider so Workbench kernels and Dashbord can register notes sync directly.
func (m *Module) SyncAdapter() syncer.Adapter {
	return NewNotesAdapter(m.st).WithAssetsDir(m.assetsDir)
}

// SetHooks configures optional cross-module store hooks.
func (m *Module) SetHooks(h StoreHooks) {
	m.st.SetHooks(h)
}

func (m *Module) ID() string { return "notes" }
func (m *Module) Close() error {
	m.Stop()
	return nil
}

// Mount 在 r（chi.Router，宿主提供的路由器）注册笔记公开接口。无返回值，路由冲突由路由器报告。
func (m *Module) Mount(r chi.Router) {
	r.Get("/notes/settings/shortcuts", m.handleEditorShortcuts)
	r.Put("/notes/settings/shortcuts", m.handleEditorShortcuts)
	r.Post("/notes/{id}/draft-key", m.handleDraftKey)
	r.Post("/notes/{id}/adr/tasks", m.handleDecisionTasks)
	r.Post("/notes/{id}/adr/adopt", m.handleAdoptDecision)
	r.Get("/notes/settings/focus", m.handleFocusSettings)
	r.Put("/notes/settings/focus", m.handleSaveFocusSetting)
	r.Get("/notes/settings", m.handleGetSettings)
	r.Put("/notes/settings", m.handleSaveSettings)
	r.Post("/notes/settings/test-store", m.handleTestStore)
	r.Post("/notes/assets", m.handleUpload)
	r.With(m.requireOfflineWorkspace).Post("/notes/files", m.handleUploadFile)
	r.Get("/notes/assets/{name}", m.handleAsset)
	r.Get("/notes/assets-cleanup", m.handleCleanupScan)
	r.Post("/notes/assets-cleanup", m.handleCleanup)
	r.Post("/notes/assets-cleanup/restore", m.handleCleanupRestore)
	r.Get("/notes/export", m.handleExport)
	r.Get("/notes/graph", m.handleGraph)
	r.Post("/notes/import", m.handleImport)
	r.Get("/notes/daily/status", m.handleDailyStatus)
	r.Post("/notes/daily/append", m.handleDailyAppend)
	r.Post("/notes/daily/open", m.handleDailyOpen)
	r.Post("/notes/diagrams", m.handleCreateDiagram)
	r.Post("/notes/diagrams/ai-generate", m.handleAIDiagramGenerate)
	r.Get("/notes/diagrams/{did}", m.handleGetDiagram)
	r.Get("/notes/diagrams/{did}/preview", m.handleGetDiagramPreview)
	r.Put("/notes/diagrams/{did}", m.handleUpdateDiagram)
	r.Delete("/notes/diagrams/{did}", m.handleDeleteDiagram)
	r.Get("/notes", m.handleList)
	r.Get("/notes/offline/identity", m.handleOfflineIdentity)
	r.With(m.requireOfflineWorkspace).Post("/notes/offline/create", m.handleOfflineCreate)
	r.Get("/notes/tree-page", m.handleTreePage)
	r.Get("/notes/query", m.handleQueryNotes)
	r.Post("/notes/query", m.handleQueryNotes)
	r.Post("/notes/query/rebuild", m.handleRebuildSearch)
	r.Post("/notes/batch", m.handleManageNotes)
	r.Post("/notes/replace/preview", m.handleBatchReplacePreview)
	r.Post("/notes/replace/apply", m.handleBatchReplaceApply)
	r.Post("/notes/replace/undo", m.handleBatchReplaceUndo)
	r.Get("/notes/quick-access", m.handleQuickAccess)
	r.Delete("/notes/quick-access/history", m.handleClearReadingHistory)
	r.Delete("/notes/quick-access/history/{id}", m.handleRemoveReadingItem)
	r.Put("/notes/quick-access/tracking", m.handleSetReadingTracking)
	r.Get("/notes/views", m.handleListViews)
	r.Post("/notes/views", m.handleSaveView)
	r.Put("/notes/views/{id}", m.handleSaveView)
	r.Delete("/notes/views/{id}", m.handleDeleteView)
	r.Get("/notes/views/{id}/notes", m.handleEvalView)
	r.Get("/notes/captures", m.handleListCaptures)
	r.With(m.requireOfflineWorkspace).Post("/notes/captures", m.handleCreateCapture)
	r.With(m.requireOfflineWorkspace).Post("/notes/captures/{id}/organize", m.handleOrganizeCapture)
	r.Get("/notes/references/resolve", m.handleResolveReference)
	r.Get("/notes/attachments/estimate", m.handleBlobEstimate)
	r.Get("/notes/attachments/{id}/references", m.handleAssetReferences)
	r.Get("/notes/attachments/manage", m.handleManageAttachments)
	r.Post("/notes/attachments/{id}/pin", m.handlePinAttachment)
	r.Post("/notes/attachments/{id}/transfer/{action}", m.handleAttachmentTransfer)
	r.Post("/notes/attachments/isolate", m.handleIsolateAttachment)
	r.Get("/notes/export/before-import", m.handleImportGuard)
	r.Get("/notes/export/kb-package", m.handleExportKBPackage)
	r.Post("/notes/import/kb-package/preview", m.handlePreviewKBPackage)
	r.Post("/notes/import/kb-package/apply", m.handleImportKBPackage)
	r.Get("/notes/export/standard-md", m.handleExportStandardMarkdown)
	r.Post("/notes/ai/evidence", m.handleAIEvidence)
	r.Post("/notes/ai/ask", m.handleAIAsk)
	r.Post("/notes/ai/verify", m.handleAIVerify)
	r.Post("/notes/ai/revoke", m.handleAIRevoke)
	r.Post("/notes/ai/undo", m.handleAIUndo)
	r.Post("/notes/ai/write-preview", m.handleAIWritePreview)
	r.Post("/notes/ai/apply", m.handleAIApply)
	r.Post("/notes/{id}/visit", m.handleRecordVisit)
	r.Get("/notes/{id}/progress", m.handleGetProgress)
	r.Post("/notes", m.handleCreate)
	r.Get("/notes/trash", m.handleListTrash)
	r.Delete("/notes/trash", m.handleEmptyTrash)
	r.Post("/notes/trash/{batch}/restore", m.handleRestoreTrash)
	r.Delete("/notes/trash/{batch}", m.handlePurgeTrashBatch)
	r.Get("/notes/revisions/stats", m.handleRevisionStats)
	r.Delete("/notes/revisions", m.handleClearRevisions)
	r.Get("/notes/{id}", m.handleGet)
	r.With(m.requireOfflineWorkspace).Put("/notes/{id}", m.handleUpdate)
	r.Delete("/notes/{id}", m.handleDelete)
	r.Post("/notes/{id}/move", m.handleMove)
	r.Get("/notes/{id}/revisions", m.handleListRevisions)
	r.Post("/notes/{id}/revisions", m.handleCreateRevision)
	r.Get("/notes/{id}/revisions/{rid}", m.handleGetRevision)
	r.Post("/notes/{id}/revisions/{rid}/restore", m.handleRestoreRevision)
	r.Post("/notes/{id}/revisions/{rid}/restore-new", m.handleRestoreRevisionAsNew)
	r.Get("/notes/{id}/render", m.handleRender)
	r.Get("/notes/{id}/backlinks", m.handleBacklinks)
	r.Get("/notes/{id}/targets", m.handleTargets)
	r.Post("/notes/{id}/targets", m.handleAddTarget)
	r.Delete("/notes/{id}/targets/{tid}", m.handleDeleteTarget)
	r.Post("/notes/{id}/publish", m.handlePublish)
	r.Post("/notes/{id}/lock", m.handleLock)
	r.Post("/notes/{id}/lock/remove", m.handleRemoveLock)
	r.Post("/notes/{id}/unlock", m.handleUnlock)
	r.Post("/notes/{id}/relock", m.handleRelock)
	r.Post("/notes/{id}/touch", m.handleTouch)
	r.Post("/notes/{id}/append", m.handleAppend)
	r.Post("/notes/{id}/password", m.handleChangePassword)
	r.Patch("/notes/{id}/ai-exclude", m.handleSetAIExclude)
}

// Summary implements module.Summarizer.
func (m *Module) handleSetAIExclude(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		Exclude bool `json:"exclude"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	n, purged, err := m.st.SetNoteAIExclude(id, in.Exclude)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, ErrNotFound) {
			code = http.StatusNotFound
		}
		httpx.WriteErr(w, code, err)
		return
	}
	if m.Events != nil {
		m.Events.Publish(events.Event{Type: TypeNotesChanged, Source: m.ID(), Summary: "更新笔记 AI 读取权限"})
		if purged > 0 {
			m.Events.Publish(events.Event{Type: TypePreferencesChanged, Source: m.ID(), Summary: "更新 AI 个人画像状态"})
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"note":           n,
		"purged_digests": purged,
	})
}

// Summary implements module.Summarizer.
func (m *Module) Summary(ctx context.Context) (module.Summary, error) {
	list, err := m.st.ListNotes("")
	if err != nil {
		return module.Summary{}, err
	}
	pinned, week := 0, 0
	cut := time.Now().AddDate(0, 0, -7)
	for _, n := range list {
		if n.Pinned {
			pinned++
		}
		if n.UpdatedAt.After(cut) {
			week++
		}
	}
	headline := "还没有笔记"
	if len(list) > 0 {
		headline = fmt.Sprintf("%d 篇笔记 · 最近编辑：%s", len(list), titleOr(list[0].Title))
	}
	var alerts []module.Alert
	fails, err := m.st.FailedNoteTargets()
	if err == nil {
		for _, f := range fails {
			alerts = append(alerts, module.Alert{
				ID: "notes.publish." + f.TargetID, Severity: module.ToneWarn,
				Title:  "笔记发布失败：" + titleOr(f.NoteTitle),
				Detail: f.HostName + " · " + f.Error,
				Link:   &module.Link{Module: "notes", Tab: f.NoteID},
			})
		}
	}
	return module.Summary{
		Headline: headline,
		Alerts:   alerts,
		Metrics: []module.Metric{
			{Key: "total", Label: "笔记", Value: strconv.Itoa(len(list))},
			{Key: "pinned", Label: "置顶", Value: strconv.Itoa(pinned)},
			{Key: "week", Label: "本周编辑", Value: strconv.Itoa(week)},
		},
	}, nil
}

func titleOr(t string) string {
	if strings.TrimSpace(t) == "" {
		return "无标题"
	}
	return t
}

func (m *Module) changed(id string) {
	// 收件箱与正文同一事务，提交前不允许其他窗口按半成品状态刷新。
	if m.st != nil && m.st.captureTx != nil {
		m.st.captureTx.changed[id] = true
		return
	}
	m.Events.Publish(events.Event{Type: TypeNotesChanged, Source: m.ID(), Summary: id})
}

// ---------------------------------------------------------------- CRUD

// decode 将 r（HTTP 请求）中的 JSON 解码至 v（目标结构指针），w 用于限制请求体。
// 返回格式或长度错误。正文按解码后的 UTF-8 字节数校验，单字节控制字符在 JSON 中最多扩展为六字节，
// 给页标题和请求版本另留空间，防止恰好 4 MiB 的合法 Markdown 因转义在业务校验前被截断。
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	limit := int64(8 << 20)
	switch v.(type) {
	case *Note, *noteUpdate, *decisionApproval:
		limit = 6*maxNoteContent + (1 << 20)
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit)).Decode(v); err != nil {
		return fmt.Errorf("请求格式错误: %w", err)
	}
	return nil
}

func (m *Module) handleList(w http.ResponseWriter, r *http.Request) {
	list, err := m.st.ListNotes(r.URL.Query().Get("q"))
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"notes": list})
}

// handleGet returns a note; a locked note carries its content only for a live unlock session.
func (m *Module) handleGet(w http.ResponseWriter, r *http.Request) {
	n, err := m.st.GetNote(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	if n.Locked {
		if content, _, err := m.noteContent(r, n); err == nil {
			n.Content, n.Unlocked = content, true
		}
	}
	n.RevisionCount = m.st.CountNoteRevisions(n.ID)
	var largeChange *LargeChangeAlert
	if !n.Locked && n.DeletedAt == nil {
		largeChange = m.st.LatestExternalOrSyncLargeDrop(n.ID, len([]rune(n.Content)))
	}
	httpx.WriteJSON(w, http.StatusOK, struct {
		*Note
		LargeChange *LargeChangeAlert `json:"large_change,omitempty"`
	}{Note: n, LargeChange: largeChange})
}

// handleCreate 从 r（*http.Request）取得新页面及父页会话，通过 w（http.ResponseWriter）返回新页。
// 无返回值，未解锁、密文构造或写入失败时拒绝创建，避免明文中间状态。
func (m *Module) handleCreate(w http.ResponseWriter, r *http.Request) {
	var in Note
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	// 只有继承已授权父页密钥时才允许标记为隐藏，不能把客户端自报的布尔值当作密文凭证。
	in.HideMetadata = false
	if in.ParentID != "" {
		anc, err := m.st.FindLockedAncestor(in.ParentID)
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		if anc != nil {
			tok := r.Header.Get(unlockHeader)
			key, ancLock, err := m.ancestorUnlockKey(tok, anc.ID)
			if err != nil {
				if errors.Is(err, errLocked) {
					httpx.WriteErr(w, http.StatusLocked, errors.New("上级笔记已加密，请先解锁上级笔记后再新建子页面"))
					return
				}
				writeLockErr(w, err)
				return
			}
			in.ID = uuid.NewString()
			// 新页拥有独立的附件认证范围，复制父页内容时应重新加密，不能复用父页的密文地址。
			plainContent, err := m.protectIncoming(anc.ID, in.ID, in.Content, key)
			if err != nil {
				writeLockErr(w, err)
				return
			}
			l, err := sealInheritedPage(&in, plainContent, ancLock, key)
			if err != nil {
				httpx.WriteErr(w, http.StatusInternalServerError, err)
				return
			}
			n, err := m.st.CreateLockedNote(in, l)
			if err != nil {
				httpx.WriteErr(w, http.StatusBadRequest, err)
				return
			}
			m.unlock.addNote(tok, n.ID, key)
			m.recordSealedAssets(l.Sealed, plainContent)
			n.Content, n.Unlocked = plainContent, true
			if in.HideMetadata {
				n.Title, n.Icon, n.HideMetadata = in.Title, in.Icon, true
			}
			m.changed(n.ID)
			httpx.WriteJSON(w, http.StatusOK, n)
			return
		}
	}
	n, err := m.st.CreateNote(in)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed(n.ID)
	httpx.WriteJSON(w, http.StatusOK, n)
}

// noteUpdate is a patch plus an optional optimistic-concurrency guard: when base_updated_at is
// set and the note changed since (another device, sync), the update is refused with 409
// note_conflict so the client can keep its text as a copy instead of overwriting. With on_conflict
// "snapshot" the newer version is kept in the revision history and then overwritten: for clients
// that asked the user, or cannot ask because the page is closing.
type noteUpdate struct {
	NotePatch
	BaseUpdatedAt *time.Time `json:"base_updated_at"`
	OnConflict    string     `json:"on_conflict"`
	// 仅允许覆盖用户已经看到的版本。比较与正文更新共用 appendMu，避免在确认期间第三次修改被静默覆盖。
	SeenUpdatedAt *time.Time `json:"seen_updated_at"`
}

const onConflictSnapshot = "snapshot"

// sameVersion compares at millisecond precision: clients echo the JSON timestamp they were given,
// and stores on other devices may keep coarser timestamps.
func sameVersion(a, b time.Time) bool {
	return a.Truncate(time.Millisecond).Equal(b.Truncate(time.Millisecond))
}

// handleUpdate 从 r（*http.Request）读取补丁并向 w（http.ResponseWriter）写回授权视图。
// 无返回值，版本冲突、缺失解锁会话及写入失败时返回相应错误，不将受保护字段写入公开列。
func (m *Module) handleUpdate(w http.ResponseWriter, r *http.Request) {
	var in noteUpdate
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	p := in.NotePatch
	id := chi.URLParam(r, "id")
	// 所有更新最终都会回写标题列，标签或置顶也可能覆盖并发加锁后的占位符，因此与锁迁移及追加串行。
	appendMu.Lock()
	defer appendMu.Unlock()
	var cur *Note
	conflictRev := ""
	if in.BaseUpdatedAt != nil {
		var err error
		if cur, err = m.st.GetNote(id); err != nil {
			httpx.WriteErr(w, http.StatusNotFound, err)
			return
		}
		stale := !sameVersion(cur.UpdatedAt, *in.BaseUpdatedAt)
		if (in.SeenUpdatedAt != nil && !sameVersion(cur.UpdatedAt, *in.SeenUpdatedAt)) || (stale && in.OnConflict != onConflictSnapshot) {
			httpx.WriteJSON(w, http.StatusConflict, map[string]any{
				"error":      "笔记已在其他地方被修改",
				"code":       "note_conflict",
				"updated_at": cur.UpdatedAt,
			})
			return
		}
		if stale && (p.Content != nil || p.Title != nil || p.Icon != nil) && cur.DeletedAt == nil {
			if conflictRev, err = m.snapshotConflict(cur); err != nil {
				// Without a copy of the newer version, overwriting would lose it for good.
				httpx.WriteErr(w, http.StatusInternalServerError, fmt.Errorf("保存冲突版本失败，未覆盖: %w", err))
				return
			}
		}
	}
	if p.Title != nil || p.Icon != nil || p.Pinned != nil || p.Tags != nil || p.Content != nil || p.ParentID != nil {
		if cur == nil {
			var err error
			if cur, err = m.st.GetNote(id); err != nil {
				httpx.WriteErr(w, http.StatusInternalServerError, err)
				return
			}
		}
		if cur.DeletedAt != nil {
			httpx.WriteErr(w, http.StatusConflict, errors.New("笔记在回收站中，请先恢复再编辑"))
			return
		}
		if p.Content != nil && !cur.Locked && *p.Content != cur.Content {
			m.snapshotBeforeEdit(cur)
		}
	}
	var plain *string
	// 修改隐藏标题或图标也需要解锁。旧版公开标题仍可单独修改，兼容目录重命名。
	hiddenEdit := false
	if cur != nil && cur.Locked && (p.Title != nil || p.Icon != nil) {
		l, err := m.st.GetNoteLock(id)
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		hiddenEdit = l != nil && metadataSealed(l.Sealed)
	}
	if cur != nil && cur.Locked && (p.Content != nil || hiddenEdit || r.Header.Get(unlockHeader) != "") {
		// Content of a locked note is sealed with the unlock session's key before storing.
		curPlain, key, err := m.noteContent(r, cur)
		if err != nil {
			writeLockErr(w, err)
			return
		}
		if p.Content == nil {
			p.Content = &curPlain
		}
		if *p.Content != curPlain || hiddenEdit {
			// 源码模式可能粘贴普通页的本机地址，服务端再次核查范围，避免绕过受保护上传路径。
			*p.Content, err = m.protectIncoming(id, id, *p.Content, key)
			if err != nil {
				writeLockErr(w, err)
				return
			}
			m.snapshotBeforeEdit(cur)
			// 密文和公开列切勿同时写入真实标题。失败时沿用原有密文和历史版本。
			if cur.HideMetadata {
				if p.Title != nil {
					cur.Title = *p.Title
				}
				if p.Icon != nil {
					cur.Icon = strings.TrimSpace(*p.Icon)
				}
				if err := validateNote(cur); err != nil {
					httpx.WriteErr(w, http.StatusBadRequest, err)
					return
				}
				p.Title, p.Icon = nil, nil
			}
			p.Sealed, err = sealPage(key, id, *p.Content, cur.Title, cur.Icon, cur.HideMetadata)
			m.recordSealedAssets(p.Sealed, *p.Content)
			if err != nil {
				httpx.WriteErr(w, http.StatusInternalServerError, err)
				return
			}
		}
		plain, p.Content = p.Content, nil
	}

	var toSeal *moveSeal
	if p.ParentID != nil && *p.ParentID != cur.ParentID {
		var ok bool
		if toSeal, ok = m.prepareMove(w, r, id, *p.ParentID); !ok {
			return
		}
	}

	n, err := m.st.UpdateNote(id, p)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := m.finishMove(toSeal, n); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	if plain != nil {
		n.Content, n.Unlocked = *plain, true
		if cur.HideMetadata {
			n.Title, n.Icon, n.HideMetadata = cur.Title, cur.Icon, true
		}
	}
	if !n.Locked {
		m.st.notifyContentChanged(n.ID, n.Content, false)
	}
	m.changed(n.ID)
	httpx.WriteJSON(w, http.StatusOK, struct {
		*Note
		// ConflictRevisionID is the history entry holding the version this update replaced.
		ConflictRevisionID string `json:"conflict_revision_id,omitempty"`
	}{n, conflictRev})
}

// handleManageNotes 从 r（*http.Request）读取一次已确认的批量管理命令，向 w（http.ResponseWriter）写入结果。
// 无返回值。格式错误返回 400，版本或范围变化返回 409，实际写入后仅发布一次刷新事件。
func (m *Module) handleManageNotes(w http.ResponseWriter, r *http.Request) {
	var in NoteBatch
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	// 与正文追加和目录加锁保持串行，避免在它们读取旧元数据后插入一轮批量写入。
	appendMu.Lock()
	result, err := m.st.ManageNotes(r.Context(), in, m.localDeviceName())
	appendMu.Unlock()
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errBatchStale) {
			status = http.StatusConflict
		}
		httpx.WriteErr(w, status, err)
		return
	}
	if result.Changed > 0 {
		m.changed("")
	}
	httpx.WriteJSON(w, http.StatusOK, result)
}

func (m *Module) handleDelete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	targets, _ := m.st.ListNoteTargets(id)
	batchID, count, err := m.st.TrashNote(id, m.localDeviceName())
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed(id)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"deleted":           count,
		"batch_id":          batchID,
		"published_targets": len(targets),
	})
}

// handleBacklinks lists the notes linking to this one (titles and a line of context).
func (m *Module) handleBacklinks(w http.ResponseWriter, r *http.Request) {
	list, err := m.st.ListNoteBacklinks(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"backlinks": list})
}

// handleGraph lists the links between notes; the nodes are the note list the client already has.
func (m *Module) handleGraph(w http.ResponseWriter, r *http.Request) {
	links, err := m.st.ListNoteLinks()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"links": links})
}

func (m *Module) handleRender(w http.ResponseWriter, r *http.Request) {
	n, err := m.st.GetNote(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	content, key, err := m.noteContent(r, n)
	if err != nil {
		writeLockErr(w, err)
		return
	}
	opt := m.pageOptions()
	opt.Diagrams = m.loadRenderedDiagrams(content, key)
	page, err := RenderPage(n.Title, n.Icon, content, n.UpdatedAt, opt)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// The rendered page is shown in a sandboxed iframe; forbid scripts outright.
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; font-src data:; img-src * data:; media-src * data:")
	_, _ = w.Write(page)
}

// ---------------------------------------------------------------- publish targets

// TargetView is a publish target with its host name.
type TargetView struct {
	NotePublishTarget
	HostName string `json:"host_name"`
}

func (m *Module) targetViews(noteID string) ([]TargetView, error) {
	list, err := m.st.ListNoteTargets(noteID)
	if err != nil {
		return nil, err
	}
	out := make([]TargetView, 0, len(list))
	for _, t := range list {
		out = append(out, TargetView{NotePublishTarget: t, HostName: m.hostName(t.HostID)})
	}
	return out, nil
}

func (m *Module) handleTargets(w http.ResponseWriter, r *http.Request) {
	list, err := m.targetViews(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"targets": list})
}

func (m *Module) handleAddTarget(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if _, err := m.st.GetNote(id); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	var in NotePublishTarget
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	in.NoteID = id
	t, err := m.st.AddNoteTarget(in)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, t)
}

func (m *Module) handleDeleteTarget(w http.ResponseWriter, r *http.Request) {
	if err := m.st.DeleteNoteTarget(chi.URLParam(r, "id"), chi.URLParam(r, "tid")); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed(chi.URLParam(r, "id"))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------------------------------------------------------------- publish

var unsafeFileChars = regexp.MustCompile(`[\x00-\x1f/\\:*?"<>|]+`)

// FileName is the file a note is written to when a target path names a directory.
func FileName(title, format string) string {
	name := strings.Trim(unsafeFileChars.ReplaceAllString(strings.TrimSpace(title), "-"), "-. ")
	if name == "" {
		name = "note"
	}
	if r := []rune(name); len(r) > 80 {
		name = string(r[:80])
	}
	return name + "." + format
}

// ResolvePath turns a target path into a file path: a path ending in "/" (or "~") gets the
// note's file name; a path without the format's extension keeps the user's choice.
func ResolvePath(p, title, format string) string {
	p = strings.TrimSpace(p)
	if p == "~" || strings.HasSuffix(p, "/") {
		return strings.TrimSuffix(p, "/") + "/" + FileName(title, format)
	}
	return path.Clean(p)
}

// PublishResult is the outcome for one target.
type PublishResult struct {
	TargetID string `json:"target_id"`
	HostName string `json:"host_name"`
	Path     string `json:"path"`
	OK       bool   `json:"ok"`
	Error    string `json:"error,omitempty"`
}

func (m *Module) loadRenderedDiagrams(content string, key []byte) map[string]RenderedDiagram {
	ids := extractDiagramIDs(content)
	if len(ids) == 0 {
		return nil
	}
	rows, err := m.st.ListNoteDiagramsByIDs(ids)
	if err != nil || len(rows) == 0 {
		return nil
	}
	out := make(map[string]RenderedDiagram, len(rows))
	for id, d := range rows {
		if d.Locked {
			if err := decryptDiagram(&d, key); err != nil {
				continue
			}
		}
		if svg := SanitizeSVG(d.PreviewSVG); svg != "" {
			out[id] = RenderedDiagram{Title: d.Title, SVG: svg}
		}
	}
	return out
}

func (m *Module) handlePublish(w http.ResponseWriter, r *http.Request) {
	var in struct {
		TargetIDs   []string          `json:"target_ids"`
		MermaidSVGs map[string]string `json:"mermaid_svgs,omitempty"`
	}
	if r.ContentLength != 0 {
		if err := decodeDiagramBody(w, r, &in); err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
	}
	n, err := m.st.GetNote(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	content, key, err := m.noteContent(r, n)
	if err != nil {
		writeLockErr(w, err)
		return
	}
	n.Content = content
	results, err := m.publishWithMermaid(r.Context(), n, key, in.TargetIDs, in.MermaidSVGs)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"results": results})
}

// Publish writes an unlocked note to the given targets (all of them when ids is empty).
func (m *Module) Publish(ctx context.Context, noteID string, ids []string) ([]PublishResult, error) {
	n, err := m.st.GetNote(noteID)
	if err != nil {
		return nil, err
	}
	if n.Locked {
		return nil, errLocked
	}
	return m.publishWithMermaid(ctx, n, nil, ids, nil)
}

const errSealedMarkdown = "加密笔记只能发布为网页（HTML），以免明文落到远程机器"

// publish writes n (Content already decrypted) to its targets concurrently. key is set for a
// locked note: its HTML pages are sealed and its .md targets refused.
func (m *Module) publishWithMermaid(ctx context.Context, n *Note, key []byte, ids []string, mermaidSVGs map[string]string) ([]PublishResult, error) {
	noteID := n.ID
	all, err := m.st.ListNoteTargets(noteID)
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	var targets []NotePublishTarget
	for _, t := range all {
		if len(want) == 0 || want[t.ID] {
			targets = append(targets, t)
		}
	}
	if len(targets) == 0 {
		return nil, errors.New("还没有发布目标，请先添加机器和路径")
	}

	// Assets (images, files, audio) kept on the panel travel with the note into assets/ next to the
	// published file. A locked note embeds them in its sealed page instead, so they stay encrypted too.
	content := n.Content
	assets := map[string][]byte{}
	for _, name := range localAssets(content) {
		b, err := m.readAsset(name)
		if err != nil {
			return nil, fmt.Errorf("笔记引用的附件 %s 不存在", name)
		}
		// 受保护附件只能随加密网页发布。先验证所属页面及密钥，明文仅驻留内存并最终封进网页密文。
		if protectedAssetNameRe.MatchString(name) {
			if len(key) == 0 {
				return nil, errLocked
			}
			b, err = openProtectedAsset(n.ID, name, key, b)
			if err != nil {
				return nil, err
			}
		}
		assets[name] = b
	}
	if key != nil {
		for name, b := range assets {
			uri := "data:" + baseMIME(mimeForExt(path.Ext(name))) + ";base64," + base64.StdEncoding.EncodeToString(b)
			content = strings.ReplaceAll(content, localAssetPrefix+name, uri)
		}
		assets = nil
	} else if len(assets) > 0 {
		content = strings.ReplaceAll(content, localAssetPrefix, "assets/")
	}
	opt := m.pageOptions()
	opt.Diagrams = m.loadRenderedDiagrams(content, key)
	if len(mermaidSVGs) > 0 {
		cleanMap := make(map[string]string, len(mermaidSVGs))
		for h, raw := range mermaidSVGs {
			if s := SanitizeSVG(raw); s != "" {
				cleanMap[h] = s
			}
		}
		opt.MermaidSVGs = cleanMap
	}

	var html []byte
	for _, t := range targets {
		if t.Format != "html" {
			continue
		}
		if key != nil {
			l, lerr := m.st.GetNoteLock(noteID)
			if lerr != nil || l == nil {
				return nil, errLocked
			}
			// 单文件网页的标题栏和页眉是公开 HTML，隐藏页面只发布固定占位符。
			title, icon := n.Title, n.Icon
			if n.HideMetadata {
				title, icon = hiddenNoteTitle, ""
			}
			html, err = RenderSealedPage(title, icon, content, n.UpdatedAt, opt, key, l.Salt, l.Iter)
		} else {
			html, err = RenderPage(n.Title, n.Icon, content, n.UpdatedAt, opt)
		}
		if err != nil {
			return nil, fmt.Errorf("渲染 HTML 失败: %w", err)
		}
		break
	}

	// Publishing must finish even if the browser goes away mid-way.
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), publishTimeout)
	defer cancel()
	results := make([]PublishResult, len(targets))
	var wg sync.WaitGroup
	for i, t := range targets {
		wg.Add(1)
		go func(i int, t NotePublishTarget) {
			defer wg.Done()
			data := []byte(content)
			if t.Format == "html" {
				data = html
			} else {
				// Plain Markdown: plugin snapshots become a readable summary (no base64 blobs).
				data = []byte(StripNoteLinks(PluginRefsToMarkdown(content)))
				if !strings.HasSuffix(string(data), "\n") {
					data = append(data, '\n')
				}
			}
			res := PublishResult{TargetID: t.ID, Path: ResolvePath(t.RemotePath, n.Title, t.Format)}
			var err error
			if key != nil && t.Format != "html" {
				res.HostName = m.hostName(t.HostID)
				err = errors.New(errSealedMarkdown)
			} else {
				err = m.publishOne(pctx, t.HostID, &res, data, assets)
			}
			if err != nil {
				res.Error = err.Error()
			} else {
				res.OK = true
			}
			_ = m.st.RecordNotePublish(t.ID, time.Now(), err)
			results[i] = res
		}(i, t)
	}
	wg.Wait()
	m.announce(n, results)
	return results, nil
}

func (m *Module) publishOne(ctx context.Context, hostID string, res *PublishResult, data []byte, assets map[string][]byte) error {
	if m.HostDial == nil {
		res.HostName = m.hostName(hostID)
		return errors.New("当前宿主未启用远端主机发布能力")
	}
	if m.HostLookup != nil {
		name, err := m.HostLookup(hostID)
		if err != nil {
			res.HostName = "（已删除的机器）"
			return errors.New("机器不存在")
		}
		res.HostName = name
	} else {
		res.HostName = hostID
	}
	c, err := m.HostDial(ctx, hostID)
	if err != nil {
		return fmt.Errorf("连接失败: %w", err)
	}
	defer c.Close()
	for name, b := range assets {
		if _, err := c.WriteFile(ctx, path.Dir(res.Path)+"/assets/"+name, b, 0o644); err != nil {
			return fmt.Errorf("上传附件失败: %w", err)
		}
	}
	p, err := c.WriteFile(ctx, res.Path, data, 0o644)
	if p != "" {
		res.Path = p
	}
	return err
}

func (m *Module) announce(n *Note, results []PublishResult) {
	ok, failed := 0, []string{}
	for _, r := range results {
		if r.OK {
			ok++
		} else {
			failed = append(failed, r.HostName+"："+r.Error)
		}
	}
	title := titleOr(n.Title)
	ev := events.Event{Type: TypeNotePublished, Source: m.ID(), Link: &events.Link{Module: m.ID(), Tab: n.ID}}
	switch {
	case len(failed) == 0:
		ev.Severity, ev.Summary = events.SeverityOK, fmt.Sprintf("笔记「%s」已发布到 %d 个位置", title, ok)
		var where []string
		for _, r := range results {
			where = append(where, r.HostName+":"+r.Path)
		}
		ev.Detail = strings.Join(where, "\n")
	case ok == 0:
		ev.Severity, ev.Summary = events.SeverityError, fmt.Sprintf("笔记「%s」发布失败", title)
		ev.Detail = strings.Join(failed, "\n")
	default:
		ev.Severity, ev.Summary = events.SeverityWarn, fmt.Sprintf("笔记「%s」部分发布失败（%d 成功 / %d 失败）", title, ok, len(failed))
		ev.Detail = strings.Join(failed, "\n")
	}
	m.Events.Publish(ev)
}

func (m *Module) pageOptions() PageOptions {
	ns, err := m.st.GetNotesSettings()
	if err != nil {
		ns = DefaultNotesSettings()
	}
	return PageOptions{Theme: ns.Theme, CodeTheme: ns.CodeTheme, Wide: ns.Width == "wide", Calendar: m.Calendar, Market: m.Market, Warnings: m.Warnings, Collect: m.Collect}
}

func (m *Module) hostName(id string) string {
	if m.HostLookup != nil {
		if name, err := m.HostLookup(id); err == nil && name != "" {
			return name
		}
	}
	return "（已删除的机器）"
}

// WeeklyStats 接收 ctx（context.Context）、from 和 to（time.Time），返回两期笔记计数或取消、存储错误。
// 统计只返回数量，不向回顾模块提供笔记目录或正文。
func (m *Module) WeeklyStats(ctx context.Context, from, to time.Time) (module.WeeklySection, error) {
	sec := module.WeeklySection{
		Module: "notes",
		Title:  "笔记",
	}
	if err := ctx.Err(); err != nil {
		return sec, err
	}
	list, err := m.st.ListNotes("")
	if err != nil {
		return sec, err
	}
	prevFrom := period.Previous(from, to)
	created, updated, prevCreated, prevUpdated := 0, 0, 0, 0
	for _, n := range list {
		if n.DeletedAt != nil {
			continue
		}
		if !n.CreatedAt.Before(from) && n.CreatedAt.Before(to) {
			created++
		} else if !n.CreatedAt.Before(prevFrom) && n.CreatedAt.Before(from) {
			prevCreated++
		}
		if !n.UpdatedAt.Before(from) && n.UpdatedAt.Before(to) {
			updated++
		} else if !n.UpdatedAt.Before(prevFrom) && n.UpdatedAt.Before(from) {
			prevUpdated++
		}
	}
	sec.Metrics = []module.WeeklyMetric{
		{Label: "新建笔记", Current: created, Previous: prevCreated, Unit: "篇"},
		{Label: "更新笔记", Current: updated, Previous: prevUpdated, Unit: "篇"},
	}
	return sec, nil
}
