// 本机附件按页面保护范围加密。文件本体与元数据可分别走 Blob 和 notes 同步，密钥只来自解锁会话。
package notes

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/httpx"
)

const protectedAssetMagic = "DASHBORD-NOTE-ASSET\x01"

var protectedAssetNameRe = regexp.MustCompile(`^prot_[a-f0-9]{24}\.[a-z0-9]{1,10}$`)

// assetAAD 将 id（string，所属页面）和 ext（string，实际扩展名）绑定到认证数据，返回字节串，无错误。
// 与正文、修订的认证域分开，同一密码下也不能把某页的文件挪作另一页的内容。
func assetAAD(id, ext string) []byte { return []byte("dashbord-note-asset:v1:" + id + ":" + ext) }

// openProtectedAsset 使用 key（[]byte，页面密钥）校验并解密 b（[]byte，文件内容）。
// id 与 name（string）分别是所属页面和文件名。返回原件，旧明文、错页、错误密钥和损坏文件均返回错误。
func openProtectedAsset(id, name string, key, b []byte) ([]byte, error) {
	if !protectedAssetNameRe.MatchString(name) || !bytes.HasPrefix(b, []byte(protectedAssetMagic)) || name != "prot_"+assetName(b, strings.TrimPrefix(filepath.Ext(name), ".")) {
		return nil, errors.New("受保护附件格式或摘要无效，请重新下载或迁移旧副本")
	}
	return unseal(key, b[len(protectedAssetMagic):], assetAAD(id, filepath.Ext(name)))
}

// assetFileRecord 从 id、扩展名 ext（string）、内容 data 和可选页面密钥 key（[]byte）生成存储元信息及落盘字节。
// 加密失败返回错误。受保护副本只登记密文摘要、大小及类型，原始文件名由加密正文保存。
func assetFileRecord(id, ext string, data, key []byte) (NoteAttachment, []byte, error) {
	if len(data) == 0 || len(data) > maxAttachmentBytes || !extSafeRe.MatchString(strings.TrimPrefix(ext, ".")) {
		return NoteAttachment{}, nil, errors.New("本地附件为空、超过 100 MB 或扩展名无效")
	}
	prefix, scope := "", "plain"
	if len(key) > 0 {
		if id == "" {
			return NoteAttachment{}, nil, errLocked
		}
		ciphertext, err := seal(key, data, assetAAD(id, ext))
		if err != nil {
			return NoteAttachment{}, nil, err
		}
		data = append([]byte(protectedAssetMagic), ciphertext...)
		prefix, scope = "prot_", ProtectedScopeForNote(id)
	}
	name := prefix + assetName(data, strings.TrimPrefix(ext, "."))
	return NoteAttachment{ID: uuid.NewSHA1(uuid.NameSpaceURL, []byte("notes:asset:v1:"+scope+":"+name)).String(), NoteID: id, Filename: name, ProtectionScope: scope, Kind: guessAttachmentKind(ext), MimeType: mimeForExt(ext), SizeBytes: int64(len(data)), SHA256: SHA256Hex(data)}, data, nil
}

// saveLocalAsset 按 id、ext、display（string，页面、扩展名、显示名）及 data、key（[]byte，文件及可选会话密钥）保存。
// 返回登记后的记录或错误。普通文件内容寻址，重复上传需校验旧内容，避免破坏共享副本；加密文件绝不写出明文。
func (m *Module) saveLocalAsset(id, ext, display string, data, key []byte) (*NoteAttachment, error) {
	a, b, err := assetFileRecord(id, ext, data, key)
	if err != nil {
		return nil, err
	}
	if len(key) == 0 {
		a.OriginalName = display
	}
	assetMu.Lock()
	defer assetMu.Unlock()
	existed, err := putAssetFile(m.assetsDir, a, b)
	if err != nil {
		return nil, err
	}
	if prev, err := m.st.GetAttachment(a.ID); err == nil {
		if prev.SHA256 != a.SHA256 || prev.Filename != a.Filename || prev.ProtectionScope != a.ProtectionScope {
			return nil, errors.New("同名附件校验失败")
		}
		// 用户显式再次上传普通原件时，允许它归属到新的普通页，不能沿用旧私有副本被撤销的公开权限。
		if a.ProtectionScope == "plain" && prev.NoteID != a.NoteID {
			if allowed, e := m.st.maySharePlainAsset(a.Filename); e != nil {
				return nil, e
			} else if !allowed {
				a.CreatedAt = prev.CreatedAt
				a.OfflinePinned = prev.OfflinePinned
				return m.st.RegisterAttachment(a)
			}
		}
		return prev, nil
	} else if !errors.Is(err, ErrNotFound) {
		if !existed {
			_ = os.Remove(filepath.Join(m.assetsDir, a.Filename))
		}
		return nil, err
	}
	saved, err := m.st.RegisterAttachment(a)
	if err != nil && !existed {
		_ = os.Remove(filepath.Join(m.assetsDir, a.Filename))
	}
	return saved, err
}

// putAssetFile 将 data（[]byte）按 a（NoteAttachment）写到 dir（string）。返回是否复用了原文件及错误。
// 调用方持有 assetMu，串行化清理和同名创建。拒绝链接和冲突文件，避免上传篡改已有附件。
func putAssetFile(dir string, a NoteAttachment, data []byte) (bool, error) {
	path := filepath.Join(dir, a.Filename)
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() || info.Size() != a.SizeBytes {
			return true, errors.New("已有同名文件与附件不一致")
		}
		if err := verifyAttachmentFile(path, a.SizeBytes, a.SHA256); err != nil {
			return true, errors.New("同名附件校验失败")
		}
		now := time.Now()
		return true, os.Chtimes(path, now, now)
	} else if !os.IsNotExist(err) {
		return false, err
	}
	_, err := WriteAttachmentAtomically(dir, a.Filename, data, a.SHA256)
	return false, err
}

// uploadDestination 是当前请求的上传策略，密钥只保留到上传结束。
type uploadDestination struct {
	id    string
	key   []byte
	local bool
}

// uploadDestination 校验 r（*http.Request）的上传目标。返回存储策略或授权错误。
// 离线新建页尚无服务端标识，和已核验的普通页一样强制本地存储。已加密笔记拒绝离线补交。
func (m *Module) uploadDestination(r *http.Request) (uploadDestination, error) {
	id, key, err := m.uploadScope(r)
	offline := r.Header.Get("X-Notes-Offline") == "1"
	if offline && len(key) > 0 {
		return uploadDestination{}, errLocked
	}
	return uploadDestination{id, key, offline || len(key) > 0}, err
}

// uploadScope 读取请求 r（*http.Request）的目标页面标识，返回页面 ID、当前页面密钥及错误。
// 旧客户端未指定页面时只允许普通上传。已加锁或继承保护的页面不可静默退回普通存储或第三方图床。
func (m *Module) uploadScope(r *http.Request) (string, []byte, error) {
	id := strings.TrimSpace(r.Header.Get("X-Note-ID"))
	if id == "" {
		if r.Header.Get(unlockHeader) != "" {
			return "", nil, errLocked
		}
		return "", nil, nil
	}
	p, err := m.st.NoteProtection(id)
	if err != nil {
		return "", nil, err
	}
	if p.Trashed {
		return "", nil, errors.New("页面已回收，不能上传附件")
	}
	if !p.EffectiveLocked {
		if r.Header.Get(unlockHeader) != "" {
			return "", nil, errors.New("页面加密状态已变化，请刷新后再上传")
		}
		return id, nil, nil
	}
	key, _, err := m.ancestorUnlockKey(r.Header.Get(unlockHeader), id)
	return id, key, err
}

// serveProtectedAsset 在请求 r（*http.Request）具备页面解锁会话时向 w（http.ResponseWriter）输出 name（string）原件。
// 无返回值，未解锁返回 423，文件损坏或不可用返回错误。不要使用查询参数传递令牌，也不允许中间缓存明文。
func (m *Module) serveProtectedAsset(w http.ResponseWriter, r *http.Request, name string) {
	w.Header().Set("Cache-Control", "private, no-store")
	id := r.Header.Get("X-Note-ID")
	if id == "" {
		// 旧客户端只提供会话令牌；从明确的受保护范围找所属页，决不根据明文原件或标题推断。
		if err := m.st.db.QueryRow("SELECT note_id FROM notes_attachments WHERE filename=? AND protection_scope='protected:'||note_id LIMIT 1", name).Scan(&id); err != nil {
			writeLockErr(w, errLocked)
			return
		}
	}
	key, l, err := m.ancestorUnlockKey(r.Header.Get(unlockHeader), id)
	if err != nil {
		writeLockErr(w, errLocked)
		return
	}
	n, err := m.st.GetNote(id)
	if err != nil || n.DeletedAt != nil {
		http.NotFound(w, r)
		return
	}
	raw, err := m.readAsset(name)
	if os.IsNotExist(err) && m.fetchMissingAsset(r.Context(), name) == nil {
		raw, err = m.readAsset(name)
	}
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// 按需恢复期间可能发生手动锁定、超时或改密。再次验证，避免慢请求在旧会话失效后仍返回原件。
	if _, _, e := m.ancestorUnlockKey(r.Header.Get(unlockHeader), id); e != nil {
		writeLockErr(w, errLocked)
		return
	}
	// 冲突另存的副本可能沿用原页面的认证域。只允许使用已通过正文认证的历史标识，不接收客户端指定的替代页。
	data, err := openProtectedAsset(id, name, key, raw)
	if err != nil && l.AADID != "" {
		data, err = openProtectedAsset(l.AADID, name, key, raw)
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	ext := strings.TrimPrefix(filepath.Ext(name), ".")
	ct := mimeForExt(ext)
	if isUnsafeInlineType(ct, ext) || r.URL.Query().Get("download") == "1" {
		ct = "application/octet-stream"
		w.Header().Set("Content-Disposition", "attachment")
	}
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Type", ct)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

// attachmentMigration 描述一次改密、加锁或解锁涉及的文件与修订。先准备副本，数据库提交后才公布同步变更。
type attachmentMigration struct {
	dir            string
	staged         []NoteAttachment
	created        []string
	revisions      []NoteRevisionSyncRow
	versions       map[string]time.Time
	revisionCounts map[string]int
	headers        map[string][2]string
}

// rollback 移除本次独占创建的文件。无参数及返回值。清理失败的孤立文件由后续附件审计发现，绝不删除共享副本。
func (p *attachmentMigration) rollback() {
	for _, name := range p.created {
		_ = os.Remove(filepath.Join(p.dir, name))
	}
}

// rewrite 将正文 body（string）中的本地引用变换到 id（string，目标页）新密钥 next（[]byte，可空）的范围。
// old（[]byte）只用于解密已有受保护副本，mapped（map[string]string）在同页当前版和历史间复用文件。
// 返回新正文及错误。文件缺失、校验失败或重写超过正文上限时，不改变原引用或旧文件。
func (p *attachmentMigration) rewrite(id, body string, old, next []byte, mapped map[string]string) (string, error) {
	for _, name := range localAssets(body) {
		protected := protectedAssetNameRe.MatchString(name)
		if (protected && bytes.Equal(old, next) && len(old) > 0) || (!protected && len(next) == 0) {
			continue
		}
		if mapped[name] == "" {
			path := filepath.Join(p.dir, name)
			info, err := os.Lstat(path)
			if err != nil || !info.Mode().IsRegular() || info.Size() > maxAttachmentBytes+256 {
				return "", fmt.Errorf("附件 %s 缺失或不可用，请先下载原件", name)
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return "", err
			}
			if !protected {
				// 旧客户端可能只写了文件，没有登记元信息。迁移时补齐归属，防止旧地址绕过读取授权。
				origin, _, e := assetFileRecord(id, filepath.Ext(name), b, nil)
				if e != nil {
					return "", e
				}
				if origin.Filename != name {
					return "", fmt.Errorf("原附件 %s 内容摘要不匹配", name)
				}
				p.staged = append(p.staged, origin)
			}
			if protected {
				b, err = openProtectedAsset(id, name, old, b)
				if err != nil {
					return "", err
				}
			}
			a, data, err := assetFileRecord(id, filepath.Ext(name), b, next)
			if err != nil {
				return "", err
			}
			existed, err := putAssetFile(p.dir, a, data)
			if err != nil {
				return "", err
			}
			if !existed {
				p.created = append(p.created, a.Filename)
			}
			p.staged = append(p.staged, a)
			mapped[name] = a.Filename
		}
		body = strings.ReplaceAll(body, localAssetPrefix+name, localAssetPrefix+mapped[name])
	}
	if len(body) > maxNoteContent {
		return "", errors.New("迁移附件后笔记超过 4 MB，已取消更改")
	}
	return body, nil
}

// readAssetRevisions 读取 id（string）对应的本机历史，用 old（[]byte，原密钥）解密。
// 返回保留原始哈希的修订列表，读库、解压或解密失败均中止，避免部分历史在改密后不可恢复。
func (s *Store) readAssetRevisions(id string, old []byte) ([]NoteRevisionSyncRow, error) {
	revs, err := s.ListNoteRevisions(id)
	if err != nil {
		return nil, err
	}
	out := make([]NoteRevisionSyncRow, 0, len(revs))
	for _, r := range revs {
		d, c, err := s.GetNoteRevision(id, r.ID)
		if err != nil {
			return nil, err
		}
		plain := d.Content
		info := Note{Title: d.Title, Icon: d.Icon}
		if len(c) > 0 {
			raw, err := openPage(old, c, noteAAD(id), &info)
			if err != nil {
				return nil, errors.New("历史修订无法解密，已取消附件变更")
			}
			plain = string(raw)
		}
		out = append(out, NoteRevisionSyncRow{ID: r.ID, NoteID: id, Title: info.Title, Icon: info.Icon, Content: plain, Hash: r.Hash, Sealed: c})
	}
	return out, nil
}

// commitProtection 接收新版 locks（map[string]NoteLock，移除密码时为空）、plains（map[string]string，页面正文）和
// old、next（map[string][]byte，旧、新页面密钥）和 hideOption（可选 bool，隐藏标题和图标）。返回文件、修订或数据库错误，任何失败均保留原页面和原文件。
// 调用方持有 appendMu；assetMu 避免临时副本与并发上传、清理交错。文件变更采用新地址，永不覆盖旧地址。
func (m *Module) commitProtection(locks map[string]NoteLock, plains map[string]string, old, next map[string][]byte, hideOption ...bool) (err error) {
	assetMu.Lock()
	defer assetMu.Unlock()
	p := &attachmentMigration{dir: m.assetsDir, versions: map[string]time.Time{}, revisionCounts: map[string]int{}, headers: map[string][2]string{}}
	defer func() {
		if err != nil {
			p.rollback()
		}
	}()
	for id, body := range plains {
		current, e := m.st.GetNote(id)
		if e != nil {
			return e
		}
		if current.Locked {
			l, e := m.st.GetNoteLock(id)
			if e != nil {
				return e
			}
			if l == nil {
				return errLocked
			}
			raw, e := openPage(old[id], l.Sealed, lockAAD(id, l), current)
			if e != nil || string(raw) != body {
				return errors.New("加密页面已变化，请重新打开后再操作")
			}
		} else if current.Content != body {
			return errors.New("页面已变化，请重新打开后再操作")
		}
		// 新建保护范围可显式选择隐藏，改密和旧附件迁移默认继承每一页原有的选择。
		hide := current.HideMetadata
		if len(hideOption) > 0 {
			hide = hideOption[0]
		}
		if len(next[id]) == 0 {
			hide = false
		}
		if hide {
			p.headers[id] = [2]string{hiddenNoteTitle, ""}
		} else if current.HideMetadata {
			p.headers[id] = [2]string{current.Title, current.Icon}
		}
		p.versions[id] = current.UpdatedAt
		mapped := map[string]string{}
		body, e = p.rewrite(id, body, old[id], next[id], mapped)
		if e != nil {
			return e
		}
		plains[id] = body
		if l, ok := locks[id]; ok {
			l.Sealed, e = sealPage(next[id], id, body, current.Title, current.Icon, hide)
			l.AADID = ""
			if e != nil {
				return e
			}
			locks[id] = l
		}
		revs, e := m.st.readAssetRevisions(id, old[id])
		if e != nil {
			return e
		}
		p.revisionCounts[id] = len(revs)
		for _, r := range revs {
			text, e := p.rewrite(id, r.Content, old[id], next[id], mapped)
			if e != nil {
				return e
			}
			if text == r.Content && bytes.Equal(old[id], next[id]) && len(r.Sealed) > 0 && metadataSealed(r.Sealed) == hide {
				continue
			}
			r.Content = text
			r.Sealed = nil
			if len(next[id]) > 0 {
				r.Sealed, e = sealPage(next[id], id, text, r.Title, r.Icon, hide)
				if hide {
					r.Title, r.Icon = hiddenNoteTitle, ""
				}
				if e != nil {
					return e
				}
				r.Content = ""
			}
			p.revisions = append(p.revisions, r)
		}
	}
	if len(locks) > 0 {
		err = m.st.setNoteLocksWithAssets(locks, p)
	} else {
		err = m.st.clearNoteLocksWithAssets(plains, p)
	}
	if err != nil {
		return err
	}
	m.retirePrivateOriginals(p, next)
	for _, a := range p.staged {
		m.st.RecordSyncChange(SyncModNotes, "attachment", a.ID, false)
	}
	if ns, e := m.st.GetNotesSettings(); e == nil && ns.SyncRevisions {
		for _, r := range p.revisions {
			m.st.RecordSyncChange(SyncModNotes, "revision", r.ID, false)
		}
	}
	return nil
}

// write 在 tx（*sql.Tx，页面写事务）内核验页面和修订版本，写入元数据和修订。失败由外层回滚整批，无独立提交。
func (p *attachmentMigration) write(tx *sql.Tx) error {
	if p == nil {
		return nil
	}
	for id, want := range p.versions {
		// 单条修订使用原哈希比较，另核对数量，避免并发插入的快照留在旧密钥范围内。
		var count int
		if err := tx.QueryRow("SELECT COUNT(*) FROM notes_revisions WHERE note_id=?", id).Scan(&count); err != nil {
			return err
		}
		if count != p.revisionCounts[id] {
			return errors.New("处理附件期间历史版本数量变化，请重试")
		}
		var got time.Time
		if err := tx.QueryRow("SELECT updated_at FROM notes_pages WHERE id=?", id).Scan(&got); err != nil {
			return err
		}
		if !want.Equal(got) {
			return errors.New("页面在处理附件期间已变化，请重试")
		}
	}
	// 同一事务内变更公开列，读者只能看到完整旧页或完整新页，不出现标题已暴露但正文已锁定的中间状态。
	for id, h := range p.headers {
		if _, err := tx.Exec("UPDATE notes_pages SET title=?,icon=? WHERE id=?", h[0], h[1], id); err != nil {
			return err
		}
	}
	for _, a := range p.staged {
		now := time.Now().UTC()
		if _, err := tx.Exec(`INSERT INTO notes_attachments (id,note_id,filename,kind,mime_type,size_bytes,sha256,protection_scope,created_at,updated_at)
   VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET note_id=excluded.note_id,original_name='',updated_at=excluded.updated_at
   WHERE notes_attachments.protection_scope='plain' AND (notes_attachments.note_id='' OR notes_attachments.note_id=excluded.note_id)`, a.ID, a.NoteID, a.Filename, a.Kind, a.MimeType, a.SizeBytes, a.SHA256, a.ProtectionScope, now, now); err != nil {
			return err
		}
	}
	for _, r := range p.revisions {
		var gz, encrypted any
		size := len(r.Sealed)
		if size > 0 {
			encrypted = r.Sealed
		} else {
			var err error
			gz, err = gzipString(r.Content)
			if err != nil {
				return err
			}
			size = len([]rune(r.Content))
		}
		result, err := tx.Exec(`UPDATE notes_revisions SET title=?,icon=?,content_gz=?,sealed=?,size=?,hash=? WHERE note_id=? AND id=? AND hash=?`, r.Title, r.Icon, gz, encrypted, size, revisionHash(r.Content, r.Sealed), r.NoteID, r.ID, r.Hash)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return errors.New("历史版本发生变化，已取消迁移")
		}
	}
	return nil
}

// handleIsolateAttachment 校验请求 r（*http.Request）的会话并向 w（http.ResponseWriter）输出明文遗留清单或迁移结果。
// 无返回值。只处理当前已解锁页面，变更须回传预览版本；网络外链仅报告，不自动删除或下载。
func (m *Module) handleIsolateAttachment(w http.ResponseWriter, r *http.Request) {
	var in struct {
		NoteID    string    `json:"note_id"`
		Preview   bool      `json:"preview"`
		UpdatedAt time.Time `json:"updated_at"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, 400, err)
		return
	}
	appendMu.Lock()
	defer appendMu.Unlock()
	n, err := m.st.GetNote(in.NoteID)
	if err != nil {
		writeLockErr(w, err)
		return
	}
	if !n.Locked || n.DeletedAt != nil {
		writeLockErr(w, errLocked)
		return
	}
	text, key, err := m.noteContent(r, n)
	if err != nil {
		writeLockErr(w, err)
		return
	}
	revs, err := m.st.readAssetRevisions(n.ID, key)
	if err != nil {
		writeLockErr(w, err)
		return
	}
	files := map[string]bool{}
	external := 0
	// 预览与执行都核对历史，避免只保护当前页面却遗漏过去版本中的引用。
	for _, v := range append(revs, NoteRevisionSyncRow{Content: text}) {
		for _, f := range localAssets(v.Content) {
			if !protectedAssetNameRe.MatchString(f) {
				files[f] = true
			}
		}
		external += len(externalURLRe.FindAllString(v.Content, -1))
	}
	names := make([]string, 0, len(files))
	for f := range files {
		names = append(names, f)
	}
	slices.Sort(names)
	if in.Preview {
		httpx.WriteJSON(w, 200, map[string]any{"files": names, "updated_at": n.UpdatedAt, "external_count": external})
		return
	}
	if !in.UpdatedAt.Equal(n.UpdatedAt) || len(files) == 0 {
		httpx.WriteErr(w, 409, errors.New("页面已变化或没有待迁移附件，请重新预览"))
		return
	}
	l, err := m.st.GetNoteLock(n.ID)
	if err != nil || l == nil {
		writeLockErr(w, errLocked)
		return
	}
	keys := map[string][]byte{n.ID: key}
	if err := m.commitProtection(map[string]NoteLock{n.ID: *l}, map[string]string{n.ID: text}, keys, keys); err != nil {
		writeLockErr(w, err)
		return
	}
	m.indexSealedNote(n.ID, key)
	m.changed(n.ID)
	httpx.WriteJSON(w, 200, map[string]any{"migrated": len(files)})
}

// maySharePlainAsset 判断 filename（string，普通附件文件名）是否可通过普通路由、同步和备份公开。
// 返回允许标记和查询错误。即使私有原件还处在清理保护期内，旧链接也不得继续提供读取入口。
// 仅在发现加锁归属时检查共享引用；未加锁的普通页面、回收站及其明文历史仍可合法使用同一原件。
func (s *Store) maySharePlainAsset(filename string) (bool, error) {
	if protectedAssetNameRe.MatchString(filename) {
		return false, nil
	}
	var guarded bool
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM notes_attachments a JOIN notes_pages n ON n.id=a.note_id
  WHERE a.filename=? AND a.protection_scope='plain' AND n.lock_iter>0)`, filename).Scan(&guarded)
	if err != nil {
		// 旧数据库在附件迁移完成前尚无元信息，保留已有普通附件的读取能力。
		if isMissingTableErr(err) {
			return true, nil
		}
		return false, err
	}
	if !guarded {
		return true, nil
	}
	target := localAssetPrefix + filename
	var shared bool
	if err = s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM notes_pages WHERE lock_iter=0 AND instr(content,?)>0)", target).Scan(&shared); err != nil || shared {
		return shared, err
	}
	rows, err := s.db.Query(`SELECT r.content_gz FROM notes_revisions r JOIN notes_pages n ON n.id=r.note_id
  WHERE n.lock_iter=0 AND r.sealed IS NULL AND r.content_gz IS NOT NULL`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var gz []byte
		if err := rows.Scan(&gz); err != nil {
			return false, err
		}
		body, e := gunzipBytes(gz)
		if e != nil {
			return false, e
		}
		if strings.Contains(body, target) {
			return true, nil
		}
	}
	return false, rows.Err()
}

// protectIncoming 将写入目标页 id（string）的 body（string）中的普通引用转为受保护副本。
// source 是已授权读取的来源页（string），key 是共同会话密钥（[]byte）。返回改写正文及错误。
// 只复制实际新增的引用。当前页已有密文无需重复读写，新页恢复时必须重新绑定认证数据，禁止跨页共用受保护文件名。
func (m *Module) protectIncoming(source, id, body string, key []byte) (string, error) {
	if len(key) == 0 {
		return "", errLocked
	}
	mapped := map[string]string{}
	for _, name := range localAssets(body) {
		protected := protectedAssetNameRe.MatchString(name)
		if protected && source == id {
			continue
		}
		if !protected {
			allowed, err := m.st.maySharePlainAsset(name)
			if err != nil {
				return "", err
			}
			if !allowed {
				return "", errors.New("原附件地址已失效，请重新选择原件或先迁移旧附件")
			}
		}
		raw, err := m.readAsset(name)
		if err != nil {
			return "", fmt.Errorf("附件 %s 不可用，请先下载原件", name)
		}
		if protected {
			raw, err = openProtectedAsset(source, name, key, raw)
			if err != nil {
				return "", err
			}
		}
		a, err := m.saveLocalAsset(id, filepath.Ext(name), "", raw, key)
		if err != nil {
			return "", err
		}
		mapped[name] = a.Filename
	}
	for name, replacement := range mapped {
		body = strings.ReplaceAll(body, localAssetPrefix+name, localAssetPrefix+replacement)
	}
	if len(body) > maxNoteContent {
		return "", errors.New("加密附件地址后正文超过 4 MB")
	}
	return body, nil
}

// retirePrivateOriginals 清除已被加密副本完全替代的普通源文件。参数 plan 是已提交的迁移，keys 为当前页密钥表。
// 不返回错误：提交后不可回退已有正文。任何归属不明、索引缺失、并发变化或删除失败均保留原文件及审计记录。
// 调用方持有 assetMu，避免与本机上传及清理交错；此处只处理本次保护范围变更，不向云端发送缓存删除。
func (m *Module) retirePrivateOriginals(plan *attachmentMigration, keys map[string][]byte) {
	candidates := map[string]NoteAttachment{}
	for _, a := range plan.staged {
		if a.ProtectionScope == "plain" && len(keys[a.NoteID]) > 0 {
			candidates[a.Filename] = a
		}
	}
	if len(candidates) == 0 {
		return
	}
	// 当前页面及历史均已提交。先记录其引用，确保同一原件仍被老版加密页面使用时不会误删。
	for id := range plan.versions {
		if len(keys[id]) > 0 {
			m.indexSealedNote(id, keys[id])
		}
	}
	texts, err := m.st.ListSealedNoteTexts("")
	if err != nil {
		return
	}
	registered, err := m.st.sealedAssets()
	if err != nil {
		return
	}
	for _, t := range texts {
		if !t.Known {
			return
		}
		for _, name := range strings.Split(registered[sealedHash(t.Sealed)], ",") {
			delete(candidates, name)
		}
	}
	for name, a := range candidates {
		shared, e := m.st.maySharePlainAsset(name)
		if e != nil || shared {
			continue
		}
		current, e := m.st.GetAttachment(a.ID)
		if e != nil || current.SHA256 != a.SHA256 || current.NoteID != a.NoteID {
			continue
		}
		// 内容寻址以外的旧文件不能靠名字判断。删除前再次核对字节，确认不是在提交期间换入的其他原件。
		path := filepath.Join(m.assetsDir, name)
		if e := verifyAttachmentFile(path, a.SizeBytes, a.SHA256); e == nil {
			_ = os.Remove(path)
		}
	}
}
