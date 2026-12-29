package notes

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/httpx"
)

// NoteAttachment 描述一条受管笔记附件元信息（便携元信息随 notes 同步，offline_pinned / blob_synced 仅留本机）。
type NoteAttachment struct {
	ID              string    `json:"id"`
	NoteID          string    `json:"note_id,omitempty"`
	Filename        string    `json:"filename,omitempty"`
	OriginalName    string    `json:"original_name,omitempty"`
	Kind            string    `json:"kind"` // image | audio | video | file
	MimeType        string    `json:"mime_type,omitempty"`
	SizeBytes       int64     `json:"size_bytes"`
	SHA256          string    `json:"sha256,omitempty"`
	ProtectionScope string    `json:"protection_scope"` // plain | protected:<note_id>
	ExternalURL     string    `json:"external_url,omitempty"`
	OfflinePinned   bool      `json:"offline_pinned,omitempty"`
	BlobSynced      bool      `json:"blob_synced,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
	// 动态审计字段，不落库不入同步载荷。
	LocalPresent bool   `json:"local_present,omitempty"`
	NoteTitle    string `json:"note_title,omitempty"`
}

// AttachmentAuditReport 描述附件管理、明文遗留、失效引用与同步额度预估报告。
type AttachmentAuditReport struct {
	Items                 []NoteAttachment `json:"items"`
	TotalCount            int              `json:"total_count"`
	TotalLocalBytes       int64            `json:"total_local_bytes"`
	PendingSyncCount      int              `json:"pending_sync_count"`
	PendingSyncBytes      int64            `json:"pending_sync_bytes"`
	PlaintextLegacyAlerts []string         `json:"plaintext_legacy_alerts,omitempty"`
	MissingLocalFiles     []string         `json:"missing_local_files,omitempty"`
	ExternalLinks         []string         `json:"external_links,omitempty"`
	SyncAttachments       bool             `json:"sync_attachments"`
}

var externalURLRe = regexp.MustCompile(`https?://[^\s)"'<>]+`)

// ProtectedScopeForNote 返回指定受保护笔记的独立附件保护范围标识。
func ProtectedScopeForNote(noteID string) string {
	return "protected:" + strings.TrimSpace(noteID)
}

// SHA256Hex 计算字节切片的 SHA-256 十六进制摘要。
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// WriteAttachmentAtomically 将附件内容先写入临时文件并核验长度与 SHA-256，校验通过后原子替换目标文件。
// 若写入中断或校验和不匹配，立即删除临时文件，绝不生成损坏的假文件。
func WriteAttachmentAtomically(dir, filename string, data []byte, expectedSHA256 string) (string, error) {
	if strings.TrimSpace(dir) == "" || strings.TrimSpace(filename) == "" {
		return "", errors.New("缺少附件目录或文件名")
	}
	base := filepath.Base(filename)
	if base != filename || base == "." || base == ".." || strings.ContainsAny(base, `/\`) {
		return "", errors.New("非法附件文件名")
	}
	actualSHA := SHA256Hex(data)
	if expectedSHA256 != "" && !strings.EqualFold(actualSHA, strings.TrimSpace(expectedSHA256)) {
		return "", fmt.Errorf("附件校验和不匹配: expected=%s actual=%s", expectedSHA256, actualSHA)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	tmpPath := filepath.Join(dir, fmt.Sprintf(".%s.%s.tmp", base, uuid.NewString()[:8]))
	if err := os.WriteFile(tmpPath, data, 0o644); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	// 落盘后二次读回核验大小，防止磁盘写满或截断。
	info, err := os.Stat(tmpPath)
	if err != nil || info.Size() != int64(len(data)) {
		_ = os.Remove(tmpPath)
		return "", errors.New("附件落盘长度核验失败")
	}
	finalPath := filepath.Join(dir, base)
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return actualSHA, nil
}

// RegisterAttachment 登记或更新一条附件元信息并写入同步 Outbox。
func (s *Store) RegisterAttachment(a NoteAttachment) (*NoteAttachment, error) {
	now := time.Now().UTC()
	if a.ID == "" {
		a.ID = uuid.NewString()
	}
	if a.Kind == "" {
		a.Kind = "file"
	}
	if a.ProtectionScope == "" {
		a.ProtectionScope = "plain"
	}
	if a.CreatedAt.IsZero() {
		a.CreatedAt = now
	}
	a.UpdatedAt = now
	_, err := s.db.Exec(`
		INSERT INTO notes_attachments (id, note_id, filename, original_name, kind, mime_type, size_bytes, sha256, protection_scope, external_url, offline_pinned, blob_synced, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			note_id=excluded.note_id, filename=excluded.filename, original_name=excluded.original_name,
			kind=excluded.kind, mime_type=excluded.mime_type, size_bytes=excluded.size_bytes,
			sha256=excluded.sha256, protection_scope=excluded.protection_scope, external_url=excluded.external_url,
			offline_pinned=excluded.offline_pinned, blob_synced=excluded.blob_synced, updated_at=excluded.updated_at`,
		a.ID, a.NoteID, a.Filename, a.OriginalName, a.Kind, a.MimeType, a.SizeBytes, a.SHA256, a.ProtectionScope, a.ExternalURL, boolToInt(a.OfflinePinned), boolToInt(a.BlobSynced), a.CreatedAt, a.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModNotes, "attachment", a.ID, false)
	return &a, nil
}

func (s *Store) GetAttachment(id string) (*NoteAttachment, error) {
	var a NoteAttachment
	var pinned, synced int
	err := s.db.QueryRow(`
		SELECT id, note_id, filename, original_name, kind, mime_type, size_bytes, sha256, protection_scope, external_url, offline_pinned, blob_synced, created_at, updated_at
		FROM notes_attachments WHERE id=?`, id).
		Scan(&a.ID, &a.NoteID, &a.Filename, &a.OriginalName, &a.Kind, &a.MimeType, &a.SizeBytes, &a.SHA256, &a.ProtectionScope, &a.ExternalURL, &pinned, &synced, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) || isMissingTableErr(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	a.OfflinePinned = pinned != 0
	a.BlobSynced = synced != 0
	a.CreatedAt = a.CreatedAt.UTC()
	a.UpdatedAt = a.UpdatedAt.UTC()
	return &a, nil
}

func (s *Store) ListAllAttachmentsForSync() ([]NoteAttachment, error) {
	rows, err := s.db.Query(`
		SELECT id, note_id, filename, original_name, kind, mime_type, size_bytes, sha256, protection_scope, external_url, offline_pinned, blob_synced, created_at, updated_at
		FROM notes_attachments ORDER BY created_at ASC, id ASC`)
	if isMissingTableErr(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NoteAttachment
	for rows.Next() {
		var a NoteAttachment
		var pinned, synced int
		if err := rows.Scan(&a.ID, &a.NoteID, &a.Filename, &a.OriginalName, &a.Kind, &a.MimeType, &a.SizeBytes, &a.SHA256, &a.ProtectionScope, &a.ExternalURL, &pinned, &synced, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, err
		}
		a.OfflinePinned = pinned != 0
		a.BlobSynced = synced != 0
		a.CreatedAt = a.CreatedAt.UTC()
		a.UpdatedAt = a.UpdatedAt.UTC()
		out = append(out, a)
	}
	return out, rows.Err()
}

// SetAttachmentOfflinePinned 仅修改本机离线固定状态，不同步到其他设备。
func (s *Store) SetAttachmentOfflinePinned(id string, pinned bool) error {
	res, err := s.db.Exec(`UPDATE notes_attachments SET offline_pinned=? WHERE id=?`, boolToInt(pinned), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SyncUpsertAttachment 写入远端同步或整机恢复的附件元信息，保留本机 offline_pinned / blob_synced，严禁调用 RecordSyncChange。
func (s *Store) SyncUpsertAttachment(a NoteAttachment) error {
	if a.Kind == "" {
		a.Kind = "file"
	}
	if a.ProtectionScope == "" {
		a.ProtectionScope = "plain"
	}
	_, err := s.db.Exec(`
		INSERT INTO notes_attachments (id, note_id, filename, original_name, kind, mime_type, size_bytes, sha256, protection_scope, external_url, offline_pinned, blob_synced, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			note_id=excluded.note_id, filename=excluded.filename, original_name=excluded.original_name,
			kind=excluded.kind, mime_type=excluded.mime_type, size_bytes=excluded.size_bytes,
			sha256=excluded.sha256, protection_scope=excluded.protection_scope, external_url=excluded.external_url,
			updated_at=excluded.updated_at`,
		a.ID, a.NoteID, a.Filename, a.OriginalName, a.Kind, a.MimeType, a.SizeBytes, a.SHA256, a.ProtectionScope, a.ExternalURL, a.CreatedAt.UTC(), a.UpdatedAt.UTC(),
	)
	return err
}

func (s *Store) SyncDeleteAttachment(id string) error {
	_, err := s.db.Exec(`DELETE FROM notes_attachments WHERE id=?`, id)
	if isMissingTableErr(err) {
		return nil
	}
	return err
}

// IsolateProtectedAttachment 为受保护笔记创建独立的受保护附件副本：
// 普通笔记继续使用原 plainFilename（绝不破坏普通副本），受保护笔记获得独立文件名与 protection_scope。
func (s *Store) IsolateProtectedAttachment(assetsDir, noteID, plainFilename string) (*NoteAttachment, error) {
	noteID = strings.TrimSpace(noteID)
	plainFilename = filepath.Base(strings.TrimSpace(plainFilename))
	if noteID == "" || plainFilename == "" || plainFilename == "." {
		return nil, errors.New("缺少 note_id 或文件名")
	}
	srcPath := filepath.Join(assetsDir, plainFilename)
	data, err := os.ReadFile(srcPath)
	if err != nil {
		return nil, fmt.Errorf("读取源附件失败: %w", err)
	}
	ext := filepath.Ext(plainFilename)
	protFilename := fmt.Sprintf("prot_%s_%s%s", strings.ReplaceAll(noteID, "-", "")[:min(8, len(noteID))], uuid.NewString()[:8], ext)
	sha, err := WriteAttachmentAtomically(assetsDir, protFilename, data, "")
	if err != nil {
		return nil, err
	}
	return s.RegisterAttachment(NoteAttachment{
		NoteID:          noteID,
		Filename:        protFilename,
		OriginalName:    plainFilename,
		Kind:            guessAttachmentKind(ext),
		SizeBytes:       int64(len(data)),
		SHA256:          sha,
		ProtectionScope: ProtectedScopeForNote(noteID),
	})
}

func guessAttachmentKind(ext string) string {
	switch strings.ToLower(ext) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg", ".avif":
		return "image"
	case ".mp3", ".wav", ".m4a", ".ogg", ".flac", ".aac":
		return "audio"
	case ".mp4", ".mov", ".webm", ".mkv":
		return "video"
	default:
		return "file"
	}
}

// AuditAttachments 生成附件管理报告：统计额度、检测明文遗留、缺失本地文件与外部图床链接。
func (s *Store) AuditAttachments(assetsDir, kindFilter string) (AttachmentAuditReport, error) {
	list, err := s.ListAllAttachmentsForSync()
	if err != nil {
		return AttachmentAuditReport{}, err
	}
	ns, _ := s.GetNotesSettings()
	rep := AttachmentAuditReport{
		Items:           []NoteAttachment{},
		SyncAttachments: ns.SyncAttachments,
	}
	noteTitles := map[string]string{}
	noteLocked := map[string]bool{}
	if notes, nerr := s.ListNotes(""); nerr == nil {
		for _, n := range notes {
			noteTitles[n.ID] = n.Title
			noteLocked[n.ID] = n.Locked
		}
	}

	seenExt := map[string]bool{}
	for _, a := range list {
		if kindFilter != "" && kindFilter != "all" && a.Kind != kindFilter {
			continue
		}
		a.NoteTitle = noteTitles[a.NoteID]
		if a.ExternalURL != "" {
			if !seenExt[a.ExternalURL] {
				seenExt[a.ExternalURL] = true
				rep.ExternalLinks = append(rep.ExternalLinks, a.ExternalURL)
			}
		} else if a.Filename != "" && assetsDir != "" {
			if info, serr := os.Stat(filepath.Join(assetsDir, filepath.Base(a.Filename))); serr == nil && !info.IsDir() {
				a.LocalPresent = true
				rep.TotalLocalBytes += info.Size()
				if !a.BlobSynced {
					rep.PendingSyncCount++
					rep.PendingSyncBytes += info.Size()
				}
			} else {
				rep.MissingLocalFiles = append(rep.MissingLocalFiles, a.Filename)
			}
		}
		if a.NoteID != "" && noteLocked[a.NoteID] && a.ProtectionScope == "plain" {
			rep.PlaintextLegacyAlerts = append(rep.PlaintextLegacyAlerts, fmt.Sprintf("加密笔记「%s」仍引用普通范围附件 %s，建议隔离为受保护副本", a.NoteTitle, a.Filename))
		}
		rep.Items = append(rep.Items, a)
	}
	rep.TotalCount = len(rep.Items)
	return rep, nil
}

// ---------------------------------------------------------------- HTTP handlers (Phase 5)

func (m *Module) handleManageAttachments(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind")
	rep, err := m.st.AuditAttachments(m.assetsDir, kind)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, rep)
}

func (m *Module) handlePinAttachment(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		Pinned bool `json:"pinned"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := m.st.SetAttachmentOfflinePinned(id, in.Pinned); err != nil {
		if errors.Is(err, ErrNotFound) {
			httpx.WriteErr(w, http.StatusNotFound, err)
			return
		}
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "pinned": in.Pinned})
}

func (m *Module) handleIsolateAttachment(w http.ResponseWriter, r *http.Request) {
	var in struct {
		NoteID   string `json:"note_id"`
		Filename string `json:"filename"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	att, err := m.st.IsolateProtectedAttachment(m.assetsDir, in.NoteID, in.Filename)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, att)
}
