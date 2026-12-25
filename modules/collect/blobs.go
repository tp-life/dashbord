package collect

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tp-life/workbench/httpx"

	"github.com/go-chi/chi/v5"
)

// ErrBlobNotFound is returned by BlobStore.Get when a remote blob object does not exist.
var ErrBlobNotFound = errors.New("blob not found")

// BlobObject describes one object stored in the remote encrypted blob bucket.
type BlobObject struct {
	Key          string
	LastModified time.Time
}

// BlobStore is an encrypted remote object store for optional collect file sync.
// Implementations handle envelope encryption/decryption transparently using the host sync key.
type BlobStore interface {
	Head(ctx context.Context, key string) error
	Get(ctx context.Context, key string) ([]byte, error)
	Put(ctx context.Context, key string, plaintext []byte) error
	Delete(ctx context.Context, key string) error
	List(ctx context.Context, prefix string) ([]BlobObject, error)
}

// BlobChannel opens the host's encrypted remote blob store when sync + collect are active.
type BlobChannel interface {
	OpenBlobStore(ctx context.Context) (BlobStore, error)
}

// File content storage.
//
// Local: <data>/collect/blobs/<sha[:2]>/<sha>, content-addressed, written via temp file + rename.
// Optional sync: sealed with the sync key into the sync bucket at blobs/collect/<sha> (AAD = object
// key); never in the outbox or snapshots. Downloads are on demand (or automatic below a size limit).
// GC: unreferenced local files go after 7 days; remote objects only when no item in the synced
// data set references them and they are older than 30 days.

const (
	remoteBlobPrefix = "blobs/collect/"
	localOrphanTTL   = 7 * 24 * time.Hour
	remoteOrphanTTL  = 30 * 24 * time.Hour
	workerFirstRun   = 30 * time.Second
	workerEvery      = 3 * time.Minute
	remoteGCEvery    = 24 * time.Hour
)

func remoteBlobKey(sha string) string { return remoteBlobPrefix + sha }

func (m *Module) blobPath(sha string) string {
	return filepath.Join(m.blobDir(), sha[:2], sha)
}

func (m *Module) hasLocal(sha string) bool {
	st, err := os.Stat(m.blobPath(sha))
	return err == nil && st.Mode().IsRegular()
}

func validSHA(sha string) bool {
	if len(sha) != 64 {
		return false
	}
	_, err := hex.DecodeString(sha)
	return err == nil && strings.ToLower(sha) == sha
}

// handleUpload streams a multipart "file" part to disk while hashing it.
func (m *Module) handleUpload(w http.ResponseWriter, r *http.Request) {
	cfg := m.st.GetCollectLocalSettings()
	limit := int64(cfg.UploadMaxMB) << 20
	r.Body = http.MaxBytesReader(w, r.Body, limit+(1<<20))
	mr, err := r.MultipartReader()
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("需要 multipart 上传"))
		return
	}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("读取上传失败: %w", err))
			return
		}
		if part.FormName() != "file" {
			_ = part.Close()
			continue
		}
		name := filepath.Base(strings.ReplaceAll(part.FileName(), "\\", "/"))
		if name == "." || name == "/" {
			name = ""
		}
		ctype := part.Header.Get("Content-Type")
		if ctype == "" || ctype == "application/octet-stream" {
			if t := mime.TypeByExtension(filepath.Ext(name)); t != "" {
				ctype = t
			}
		}
		b, err := m.storeBlob(part, name, ctype, limit)
		_ = part.Close()
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
		m.kickWorker()
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"blob": b, "kind": kindForMIME(b.MIME)})
		return
	}
	httpx.WriteErr(w, http.StatusBadRequest, errors.New("没有收到文件"))
}

func kindForMIME(ct string) string {
	switch {
	case strings.HasPrefix(ct, "audio/"):
		return CollectKindAudio
	case strings.HasPrefix(ct, "video/"):
		return CollectKindVideo
	}
	return CollectKindFile
}

func (m *Module) storeBlob(src io.Reader, name, ctype string, limit int64) (*CollectBlob, error) {
	if err := os.MkdirAll(m.blobDir(), 0o700); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(m.blobDir(), ".upload-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(src, limit+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, fmt.Errorf("保存文件失败: %w", err)
	}
	if n > limit {
		return nil, fmt.Errorf("文件超过 %d MB 上限（可在收藏设置中调整）", limit>>20)
	}
	if n == 0 {
		return nil, errors.New("文件为空")
	}
	sha := hex.EncodeToString(h.Sum(nil))
	dst := m.blobPath(sha)
	if !m.hasLocal(sha) {
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return nil, err
		}
		if err := os.Rename(tmp.Name(), dst); err != nil {
			return nil, err
		}
	}
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	if err := m.st.RegisterCollectBlob(CollectBlob{SHA256: sha, Name: name, MIME: ctype, Size: n}); err != nil {
		return nil, err
	}
	return m.st.GetCollectBlob(sha)
}

// handleBlob serves a file (Range supported for media seeking); pulls it from the sync bucket first
// when only metadata is here.
func (m *Module) handleBlob(w http.ResponseWriter, r *http.Request) {
	sha := chi.URLParam(r, "sha")
	if !validSHA(sha) {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("无效的文件哈希"))
		return
	}
	b, err := m.st.GetCollectBlob(sha)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !m.hasLocal(sha) {
		if err := m.pull(r.Context(), sha); err != nil {
			httpx.WriteJSON(w, http.StatusNotFound, map[string]any{"error": err.Error(), "metadata_only": true})
			return
		}
	}
	f, err := os.Open(m.blobPath(sha))
	if err != nil {
		writeErr(w, err)
		return
	}
	defer f.Close()
	st, _ := f.Stat()
	ctype := b.MIME
	if ctype == "" || ctype == "application/octet-stream" {
		// Snapshot images pulled on another device may only have a placeholder registry row.
		head := make([]byte, 512)
		n, _ := io.ReadFull(f, head)
		_, _ = f.Seek(0, io.SeekStart)
		ctype = http.DetectContentType(head[:n])
	}
	// Uploaded content is untrusted: never let it script this origin.
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self' data:; media-src 'self'; style-src 'unsafe-inline'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if strings.Contains(ctype, "html") || strings.Contains(ctype, "svg") || strings.Contains(ctype, "javascript") || strings.Contains(ctype, "xml") {
		ctype = "text/plain; charset=utf-8"
	}
	w.Header().Set("Content-Type", ctype)
	disp := "inline"
	if r.URL.Query().Get("download") == "1" {
		disp = "attachment"
	}
	if b.Name != "" {
		w.Header().Set("Content-Disposition", mime.FormatMediaType(disp, map[string]string{"filename": b.Name}))
	}
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	http.ServeContent(w, r, "", st.ModTime(), f)
}

func (m *Module) handlePullBlob(w http.ResponseWriter, r *http.Request) {
	sha := chi.URLParam(r, "sha")
	if !validSHA(sha) {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("无效的文件哈希"))
		return
	}
	if err := m.pull(r.Context(), sha); err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	b, _ := m.st.GetCollectBlob(sha)
	m.changed("下载收藏文件")
	httpx.WriteJSON(w, http.StatusOK, b)
}

// pull downloads, decrypts and verifies one blob from the sync bucket (single-flight per sha).
func (m *Module) pull(ctx context.Context, sha string) error {
	if m.hasLocal(sha) {
		return nil
	}
	m.pullMu.Lock()
	if ch, ok := m.pulling[sha]; ok {
		m.pullMu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
		if m.hasLocal(sha) {
			return nil
		}
		return errors.New("下载失败")
	}
	ch := make(chan struct{})
	m.pulling[sha] = ch
	m.pullMu.Unlock()
	defer func() {
		m.pullMu.Lock()
		delete(m.pulling, sha)
		m.pullMu.Unlock()
		close(ch)
	}()

	origin := "其他设备"
	if items := m.itemsForBlob(sha); len(items) > 0 {
		if d, _ := items[0].Meta["origin_device"].(string); d != "" {
			origin = d
		}
	}
	if m.Blobs == nil {
		return fmt.Errorf("此文件只在 %s 上（未开启文件同步）", origin)
	}
	be, err := m.Blobs.OpenBlobStore(ctx)
	if err != nil {
		return fmt.Errorf("此文件只在 %s 上：%v", origin, err)
	}
	objKey := remoteBlobKey(sha)
	plain, err := be.Get(ctx, objKey)
	if errors.Is(err, ErrBlobNotFound) {
		f := false
		_ = m.st.SetCollectBlobState(sha, nil, &f)
		return fmt.Errorf("此文件只在 %s 上（对方未开启文件同步或文件超过同步上限）", origin)
	}
	if err != nil {
		return fmt.Errorf("从同步存储下载失败: %w", err)
	}
	sum := sha256.Sum256(plain)
	if hex.EncodeToString(sum[:]) != sha {
		return errors.New("文件内容校验失败（哈希不一致）")
	}
	b, _ := m.st.GetCollectBlob(sha)
	name, ctype := "", ""
	if b != nil {
		name, ctype = b.Name, b.MIME
	}
	if _, err := m.storeBlob(bytes.NewReader(plain), name, ctype, int64(len(plain))); err != nil {
		return err
	}
	t := true
	return m.st.SetCollectBlobState(sha, &t, &t)
}

func (m *Module) itemsForBlob(sha string) []CollectItem {
	items, _ := m.st.ListCollectItemsByBlob(sha)
	return items
}

// handleFilesStatus summarizes local / remote presence (settings page).
func (m *Module) handleFilesStatus(w http.ResponseWriter, _ *http.Request) {
	blobs, err := m.st.ListCollectBlobs()
	if err != nil {
		writeErr(w, err)
		return
	}
	refs := m.st.ReferencedCollectBlobs()
	var local, remote, metaOnly int
	var localBytes int64
	for _, b := range blobs {
		if !refs[b.SHA256] {
			continue
		}
		if b.Local {
			local++
			localBytes += b.Size
		} else {
			metaOnly++
		}
		if b.Remote {
			remote++
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"local": local, "local_bytes": localBytes, "remote": remote, "metadata_only": metaOnly})
}

// ---------------------------------------------------------------- background worker

// Start runs the RSS migration once and the file maintenance loop until Stop.
func (m *Module) Start() {
	m.stopMu.Lock()
	if m.stop != nil {
		m.stopMu.Unlock()
		return
	}
	stop, done := make(chan struct{}), make(chan struct{})
	m.stop, m.done = stop, done
	m.stopMu.Unlock()

	go func() {
		defer close(done)
		if m.RSS != nil {
			if n, err := m.RSS.MigrateStarred(); err != nil {
				log.Printf("收藏：迁移阅读收藏失败: %v", err)
			} else if n > 0 {
				log.Printf("收藏：已从阅读迁移 %d 篇收藏文章", n)
				m.changed(fmt.Sprintf("从阅读迁移 %d 篇收藏", n))
			}
		}
		m.st.RebuildCollectIndexes()
		timer := time.NewTimer(workerFirstRun)
		defer timer.Stop()
		for {
			select {
			case <-stop:
				return
			case <-timer.C:
			case <-m.kick:
			}
			m.maintain(stop)
			timer.Reset(workerEvery)
		}
	}()
}

// Stop halts the maintenance loop; Start may be called again.
func (m *Module) Stop() {
	m.stopLinkCheck()
	m.stopMu.Lock()
	stop, done := m.stop, m.done
	m.stop, m.done = nil, nil
	m.stopMu.Unlock()
	if stop != nil {
		close(stop)
		<-done
	}
}

func (m *Module) kickWorker() {
	select {
	case m.kick <- struct{}{}:
	default:
	}
}

// maintain reconciles local flags, uploads / auto-downloads content and collects garbage.
func (m *Module) maintain(stop <-chan struct{}) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	m.purgeExpired(time.Now())
	blobs, err := m.st.ListCollectBlobs()
	if err != nil {
		return
	}
	refs, complete := m.st.ReferencedCollectBlobsChecked()
	cfg := m.st.GetCollectLocalSettings()
	changed := false

	// 1. Reconcile machine-local presence with the disk (after restores, manual deletes …) and local GC.
	now := time.Now()
	for i := range blobs {
		b := &blobs[i]
		has := m.hasLocal(b.SHA256)
		if has != b.Local {
			_ = m.st.SetCollectBlobState(b.SHA256, &has, nil)
			b.Local = has
		}
		if !refs[b.SHA256] && complete {
			since := m.st.CollectBlobOrphanSince(b.SHA256, now)
			if now.Sub(since) > localOrphanTTL {
				_ = os.Remove(m.blobPath(b.SHA256))
				_ = m.st.DeleteCollectBlobRow(b.SHA256)
				changed = true
			}
		} else if refs[b.SHA256] {
			m.st.ClearCollectBlobOrphan(b.SHA256)
		}
	}

	if m.Blobs == nil || ctx.Err() != nil {
		return
	}
	be, err := m.Blobs.OpenBlobStore(ctx)
	if err != nil {
		return
	}
	// 2. Upload local content when file sync is on.
	if cfg.SyncFiles {
		max := int64(cfg.SyncFileMaxMB) << 20
		for _, b := range blobs {
			if ctx.Err() != nil {
				return
			}
			if !refs[b.SHA256] || !b.Local || b.Remote || b.Size > max {
				continue
			}
			if err := m.upload(ctx, be, b.SHA256); err != nil {
				log.Printf("收藏：上传文件 %s 失败: %v", b.SHA256[:12], err)
				continue
			}
			t := true
			_ = m.st.SetCollectBlobState(b.SHA256, nil, &t)
			changed = true
		}
	}
	// 3. Auto-download small files referenced here but missing locally.
	if cfg.AutoDownloadMaxMB > 0 {
		max := int64(cfg.AutoDownloadMaxMB) << 20
		for _, b := range blobs {
			if ctx.Err() != nil {
				return
			}
			if refs[b.SHA256] && !b.Local && b.Size > 0 && b.Size <= max {
				if m.pull(ctx, b.SHA256) == nil {
					changed = true
				}
			}
		}
	}
	// 4. Remote GC (conservative, daily, only on devices with file sync on).
	if cfg.SyncFiles && complete && time.Since(m.lastGC) > remoteGCEvery {
		m.lastGC = time.Now()
		if n := m.remoteGC(ctx, be, refs); n > 0 {
			log.Printf("收藏：清理了同步存储中 %d 个无引用文件", n)
		}
	}
	if changed {
		m.changed("收藏文件状态更新")
	}
}

func (m *Module) upload(ctx context.Context, be BlobStore, sha string) error {
	objKey := remoteBlobKey(sha)
	if err := be.Head(ctx, objKey); err == nil {
		return nil
	}
	plain, err := os.ReadFile(m.blobPath(sha))
	if err != nil {
		return err
	}
	sum := sha256.Sum256(plain)
	if hex.EncodeToString(sum[:]) != sha {
		return errors.New("本机文件已损坏（哈希不一致）")
	}
	return be.Put(ctx, objKey, plain)
}

// remoteGC deletes bucket objects no synced item references and older than 30 days. It only runs
// when this device's collect sync is clean (nothing pending), so the local item set mirrors the
// synced data set.
func (m *Module) remoteGC(ctx context.Context, be BlobStore, refs map[string]bool) int {
	if pending, _ := m.st.wb.PendingOutboxCount(SyncModCollect); pending > 0 {
		return 0
	}
	objs, err := be.List(ctx, remoteBlobPrefix)
	if err != nil {
		return 0
	}
	n := 0
	for _, o := range objs {
		sha := strings.TrimPrefix(o.Key, remoteBlobPrefix)
		if !validSHA(sha) || refs[sha] || time.Since(o.LastModified) < remoteOrphanTTL {
			continue
		}
		if be.Delete(ctx, o.Key) == nil {
			f := false
			_ = m.st.SetCollectBlobState(sha, nil, &f)
			n++
		}
	}
	return n
}

// LocalFile returns the path of a file kept on this device (for the video workbench's speech-to-
// text, which reads 收藏 audio / video files directly).
func (m *Module) LocalFile(sha string) (string, bool) {
	if !validSHA(sha) || !m.hasLocal(sha) {
		return "", false
	}
	return m.blobPath(sha), true
}
