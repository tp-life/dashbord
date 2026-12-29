// 笔记原件通过宿主加密对象通道独立传输。分片与校验以文件密文为准，始终隔离不同笔记的保护范围。
// 分片缓存、进度、固定及本机可用状态属于设备运行状态，不写入页面或同步载荷。
package notes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/syncer"
)

const blobPartSize = 2 << 20

// blobPrefix 为 a（附件元数据）生成隔离的内容地址。返回对象前缀或非法路径、摘要、范围错误。
// 文件名从不作为远端路径。保护副本只允许使用对应笔记声明的范围，禁止旧明文隔离副本进入传输队列。
func blobPrefix(a NoteAttachment) (string, error) {
	digest, err := hex.DecodeString(a.SHA256)
	if err != nil || len(digest) != sha256.Size || a.SizeBytes <= 0 || a.SizeBytes > maxAttachmentBytes+(1<<16) || a.ExternalURL != "" {
		return "", errors.New("附件缺少有效内容摘要或长度超限")
	}
	if a.ProtectionScope == "plain" {
		if !assetNameRe.MatchString(a.Filename) || !strings.HasPrefix(a.Filename, a.SHA256[:24]+".") {
			return "", errors.New("普通附件文件名与内容标识不一致")
		}
	} else if a.NoteID == "" || a.ProtectionScope != ProtectedScopeForNote(a.NoteID) || !protectedAssetNameRe.MatchString(a.Filename) || !strings.HasPrefix(a.Filename, "prot_"+a.SHA256[:24]+".") {
		return "", errors.New("请先解锁笔记并迁移旧附件")
	}
	return "blobs/notes/v1/" + SHA256Hex([]byte(a.ProtectionScope)) + "/" + a.SHA256 + "/", nil
}

// transferPart 使用 ctx（请求上下文）传输 store（加密通道）中的 key（分片路径）。
// buf 为预定长度的字节缓冲，upload 为真时优先复用相同分片。返回网络、取消或内容校验错误。
// 整块核对后才跳过，避免断线留下损坏的分片。重试复用同一地址，下一次请求可以从完整分片继续。
func transferPart(ctx context.Context, store *syncer.SealedBlobStore, key string, buf []byte, upload bool) error {
	var last error
	for i := 0; i < 3; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(i) * 250 * time.Millisecond):
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		raw, err := store.Get(ctx, key)
		if upload && (errors.Is(err, syncer.ErrNotFound) || err == nil && SHA256Hex(raw) != SHA256Hex(buf)) {
			if err = store.Put(ctx, key, buf); err == nil {
				raw, err = store.Get(ctx, key)
			}
		}
		if err != nil {
			last = err
			continue
		}
		if len(raw) != len(buf) || upload && SHA256Hex(raw) != SHA256Hex(buf) {
			return errors.New("分片回读校验失败")
		}
		if !upload {
			copy(buf, raw)
		}
		return nil
	}
	return last
}

// verifyBlobSource 在上传前读取 f（只读文件）并校验 a（当前附件）的完整摘要、内容地址和保护格式。
// 返回本机损坏或保护范围错误。整文件预检必须发生在首个网络写入前，避免上传错误关联的明文。
func verifyBlobSource(f *os.File, a NoteAttachment) error {
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(f, a.SizeBytes+1))
	if err != nil || n != a.SizeBytes || hex.EncodeToString(hash.Sum(nil)) != a.SHA256 {
		return errors.New("本机附件损坏，已阻止传输")
	}
	header := make([]byte, len(protectedAssetMagic))
	_, _ = f.ReadAt(header, 0)
	if bytes.Equal(header, []byte(protectedAssetMagic)) != (a.ProtectionScope != "plain") {
		return errors.New("原件保护状态与清单不符")
	}
	return nil
}

// transferAttachment 按 ctx（请求上下文）执行 a（附件）的 action（上传、下载或释放）。
// 返回检查失败、传输或本机存储错误。一个实例串行处理，最多等待两分钟，取消时保留可验证的已下载分片。
func (m *Module) transferAttachment(ctx context.Context, a NoteAttachment, action string) error {
	if m.blobSlot == nil || m.blobOpen == nil {
		return errors.New("本机原件传输服务未初始化")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	select {
	case m.blobSlot <- struct{}{}:
		defer func() { <-m.blobSlot }()
	case <-ctx.Done():
		return ctx.Err()
	}
	ns, err := m.st.GetNotesSettings()
	if err != nil {
		return err
	}
	if !ns.SyncAttachments || m.blobOpen == nil {
		return errors.New("请先在同步设置开启笔记附件原件同步")
	}
	prefix, err := blobPrefix(a)
	if err != nil {
		return err
	}
	if a.ProtectionScope == "plain" {
		ok, err := m.st.maySharePlainAsset(a.Filename)
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("加密页的旧明文副本禁止传输")
		}
	}
	store, err := m.blobOpen(ctx, SyncModNotes)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(m.assetsDir, 0700); err != nil {
		return err
	}
	file := filepath.Join(m.assetsDir, a.Filename)
	upload := action == "upload"
	release := action == "release"
	if !upload && !release && action != "download" {
		return errors.New("未知的附件操作")
	}
	if release && (!a.BlobSynced || a.OfflinePinned) {
		return errors.New("只能释放已同步且未固定的本机副本")
	}
	// 使用独立的临时目录隔离未完成文件。分片只在完整校验后通过原子硬链接成为可打开的附件。
	partial := filepath.Join(m.assetsDir, ".partial")
	if err := os.MkdirAll(partial, 0700); err != nil {
		return err
	}
	temp := filepath.Join(partial, SHA256Hex([]byte(prefix)))
	if st, err := os.Lstat(partial); err != nil || !st.IsDir() {
		return errors.New("非法分片目录")
	}
	if st, err := os.Lstat(temp); err == nil && !st.Mode().IsRegular() {
		return errors.New("非法分片文件")
	}
	var f *os.File
	if upload || release {
		st, e := os.Lstat(file)
		if e != nil {
			return e
		}
		if !st.Mode().IsRegular() || st.Size() != a.SizeBytes {
			return errors.New("本机附件不是预期原件")
		}
		f, err = os.Open(file)
	} else {
		f, err = os.OpenFile(temp, os.O_CREATE|os.O_RDWR, 0600)
	}
	if err != nil {
		return err
	}
	defer f.Close()
	if upload || release {
		if err = verifyBlobSource(f, a); err != nil {
			return err
		}
	}
	if upload {
		// 按宿主配额扣除已存在的分片，超额时仍允许下载和释放，正文走独立通道。
		cfg, err := m.st.wb.GetSyncSettings()
		if err != nil {
			return err
		}
		usage, err := syncer.ComputeUsage(ctx, store.Backend(), cfg.QuotaMB)
		if err != nil {
			return err
		}
		if usage.TotalBytes+a.SizeBytes > usage.QuotaBytes {
			current, err := store.List(ctx, prefix)
			if err != nil {
				return err
			}
			for _, part := range current {
				usage.TotalBytes -= part.Size
			}
			if usage.TotalBytes+a.SizeBytes > usage.QuotaBytes {
				return errors.New("同步空间不足，已保留本机原件")
			}
		}
	}
	hash := sha256.New()
	for offset := int64(0); offset < a.SizeBytes; offset += blobPartSize {
		if err := ctx.Err(); err != nil {
			return err
		}
		buf := make([]byte, min(int64(blobPartSize), a.SizeBytes-offset))
		key := fmt.Sprintf("%s%06d", prefix, offset/blobPartSize)
		if upload {
			if _, err = f.ReadAt(buf, offset); err != nil {
				return err
			}
		}
		// 临时文件只顺序写入，失败的尾部分片会在下次被覆盖。最后的完整摘要防止复用损坏缓存。
		cached := false
		if !upload && !release {
			n, _ := f.ReadAt(buf, offset)
			cached = n == len(buf)
		}
		if !cached {
			if err = transferPart(ctx, store, key, buf, upload); err != nil {
				return err
			}
			if !upload && !release {
				if _, err = f.WriteAt(buf, offset); err != nil {
					return err
				}
			}
		}
		if offset == 0 && bytes.HasPrefix(buf, []byte(protectedAssetMagic)) != (a.ProtectionScope != "plain") {
			if !upload && !release {
				_ = os.Remove(temp)
			}
			return errors.New("附件明密文状态错误")
		}
		hash.Write(buf)
	}
	if hex.EncodeToString(hash.Sum(nil)) != a.SHA256 {
		if !upload && !release {
			_ = os.Remove(temp)
		}
		return errors.New("原件校验失败，未覆盖本机文件")
	}
	if !upload && !release {
		if err = f.Truncate(a.SizeBytes); err != nil {
			return err
		}
		if err = f.Sync(); err != nil {
			return err
		}
		if err = f.Close(); err != nil {
			return err
		}
	}
	// 传输期间可能改密、撤销固定或收到其他设备的元信息。安装前重新核对身份并阻止同名覆盖。
	assetMu.Lock()
	defer assetMu.Unlock()
	cur, err := m.st.GetAttachment(a.ID)
	if err != nil || cur.SHA256 != a.SHA256 || cur.Filename != a.Filename || cur.ProtectionScope != a.ProtectionScope {
		return errors.New("附件已变更，请刷新清单")
	}
	if release {
		var pinned int
		if err := m.st.db.QueryRow("SELECT count(*) FROM notes_attachments WHERE filename=? AND offline_pinned=1", a.Filename).Scan(&pinned); err != nil {
			return err
		}
		if cur.OfflinePinned || pinned > 0 {
			return errors.New("附件已固定")
		}
		if err = f.Close(); err != nil {
			return err
		}
		if err := os.Remove(file); err != nil {
			return err
		}
		// 已释放的图片不应被下一轮自动下载立即还原。保留云端存在标记，按需访问仍可取回。
		return nil
	}
	if !upload {
		if err = os.Link(temp, file); err != nil && !os.IsExist(err) {
			return err
		}
		if err != nil {
			return errors.New("本机已有同名文件，未覆盖")
		}
		_ = os.Remove(temp)
	}
	// 仅改变本机派生标记，不改业务版本或发出同步变化。条件更新避免旧回执污染新版本。
	_, err = m.st.db.Exec("UPDATE notes_attachments SET blob_synced=1 WHERE id=? AND sha256=?", a.ID, a.SHA256)
	return err
}

// fetchMissingAsset 根据 name（受管文件名）按需取回缺失原件，ctx 取消时中止，返回查找或传输错误。
func (m *Module) fetchMissingAsset(ctx context.Context, name string) error {
	var id string
	if err := m.st.db.QueryRow("SELECT id FROM notes_attachments WHERE filename=? ORDER BY updated_at DESC LIMIT 1", name).Scan(&id); err != nil {
		return err
	}
	a, err := m.st.GetAttachment(id)
	if err != nil {
		return err
	}
	return m.transferAttachment(ctx, *a, "download")
}

// handleAttachmentTransfer 从 r（HTTP 请求）解析文件标识和动作，向 w 写入结果，无返回值。
// 每个请求只处理一个受管对象，前端逐项报告进度和失败，关闭弹窗时可取消剩余请求。
func (m *Module) handleAttachmentTransfer(w http.ResponseWriter, r *http.Request) {
	a, err := m.st.GetAttachment(chi.URLParam(r, "id"))
	if err == nil {
		err = m.transferAttachment(r.Context(), *a, chi.URLParam(r, "action"))
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// reconcileBlobs 在后台用 ctx 控制取消。无返回值，失败留待下一轮或手动重试，原件失败不影响正文同步。
// 仅自动下载图片和已固定对象。大文件按需读取，不把缺失副本误认成删除。
func (m *Module) reconcileBlobs(ctx context.Context) {
	ns, err := m.st.GetNotesSettings()
	if err != nil || !ns.SyncAttachments || m.blobOpen == nil {
		return
	}
	list, err := m.st.ListAllAttachmentsForSync()
	if err != nil {
		return
	}
	for _, a := range list {
		if ctx.Err() != nil {
			return
		}
		if a.ExternalURL != "" || a.Filename == "" {
			continue
		}
		_, err := os.Lstat(filepath.Join(m.assetsDir, filepath.Base(a.Filename)))
		if err == nil && !a.BlobSynced {
			_ = m.transferAttachment(ctx, a, "upload")
		} else if os.IsNotExist(err) && (a.OfflinePinned || (a.Kind == "image" && !a.BlobSynced)) {
			_ = m.transferAttachment(ctx, a, "download")
		}
	}
}
