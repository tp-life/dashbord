package books

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
)

// Book file storage (docs/plans/books.md):
//
// Local: <data>/books/files/<sha[:2]>/<sha>, content-addressed (temp file + rename). Files found in
// the watched library folder are indexed in place (book_files.local_path) and never copied.
// Remote: sealed with the sync key at blobs/books/<sha> (AAD = object key), uploaded automatically
// when the local upload switch is on and the bucket stays under 90% of the sync quota. Downloads only
// happen when the user asks (POST /api/books/{id}/download); nothing is fetched automatically.
// GC: local copies of books removed from the shelf go after 7 days; remote objects only when no book
// in the synced data set references them and they are older than 30 days.

const (
	remotePrefix    = "blobs/books/"
	localOrphanTTL  = 7 * 24 * time.Hour
	remoteOrphanTTL = 30 * 24 * time.Hour
	workerFirstRun  = 20 * time.Second
	workerEvery     = 5 * time.Minute
	remoteGCEvery   = 24 * time.Hour
	maxBookBytes    = 1 << 30 // 1 GiB per file
	maxWatchFiles   = 5000
	quotaHeadroom   = 0.9
)

func remoteKey(sha string) string { return remotePrefix + sha }

func validSHA(sha string) bool {
	if len(sha) != 64 {
		return false
	}
	_, err := hex.DecodeString(sha)
	return err == nil && strings.ToLower(sha) == sha
}

func (m *Module) fileDir() string { return filepath.Join(m.DataDir, "books", "files") }

func (m *Module) storedPath(sha string) string { return filepath.Join(m.fileDir(), sha[:2], sha) }

func isRegular(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

// localPath returns where this device keeps the file: the managed copy or the watched-folder path.
func (m *Module) localPath(sha string) (string, bool) {
	if !validSHA(sha) {
		return "", false
	}
	if p := m.storedPath(sha); isRegular(p) {
		return p, true
	}
	if f, err := m.st.GetBookFile(sha); err == nil && f.LocalPath != "" && isRegular(f.LocalPath) {
		return f.LocalPath, true
	}
	return "", false
}

// storeStream copies src into the managed store and returns its hash and size.
func (m *Module) storeStream(src io.Reader) (string, int64, error) {
	if err := os.MkdirAll(m.fileDir(), 0o700); err != nil {
		return "", 0, err
	}
	tmp, err := os.CreateTemp(m.fileDir(), ".upload-*")
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(src, maxBookBytes+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", 0, fmt.Errorf("保存文件失败: %w", err)
	}
	if n > maxBookBytes {
		return "", 0, errors.New("文件超过 1 GB 上限")
	}
	if n == 0 {
		return "", 0, errors.New("文件为空")
	}
	sha := hex.EncodeToString(h.Sum(nil))
	dst := m.storedPath(sha)
	if !isRegular(dst) {
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return "", 0, err
		}
		if err := os.Rename(tmp.Name(), dst); err != nil {
			return "", 0, err
		}
	}
	return sha, n, nil
}

func fileHead(p string) []byte {
	f, err := os.Open(p)
	if err != nil {
		return nil
	}
	defer f.Close()
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	return head[:n]
}

// errNotBook is returned for files that are neither EPUB nor PDF.
var errNotBook = fmt.Errorf("%w: 只支持 EPUB 和 PDF 文件", store.ErrBookInvalid)

// registerBook adds a shelf entry for a file at p (already stored or indexed in place).
func (m *Module) registerBook(sha string, size int64, p, name, source string) (*store.Book, bool, error) {
	format := sniffFormat(fileHead(p))
	if format != "epub" && format != "pdf" {
		if format == "zip" && strings.EqualFold(filepath.Ext(name), ".epub") {
			format = "epub"
		} else {
			return nil, false, errNotBook
		}
	}
	localPath := ""
	if source == "watch" {
		localPath = p
	}
	if err := m.st.RegisterBookFile(sha, source, localPath); err != nil {
		return nil, false, err
	}
	meta := readMeta(p, format)
	b, created, err := m.st.ImportBook(store.Book{
		FileSHA256: sha, Format: format, FileName: filepath.Base(name), Size: size, Title: meta.Title, Author: meta.Author,
		Language: meta.Language, Publisher: meta.Publisher, Pages: meta.Pages, OriginDevice: m.deviceName(),
	})
	if err != nil {
		return nil, false, err
	}
	m.kickWorker()
	return b, created, nil
}

// importReader stores an uploaded / downloaded stream and adds it to the shelf.
func (m *Module) importReader(src io.Reader, name, source string) (*store.Book, bool, error) {
	sha, n, err := m.storeStream(src)
	if err != nil {
		return nil, false, err
	}
	b, created, err := m.registerBook(sha, n, m.storedPath(sha), name, source)
	if errors.Is(err, errNotBook) {
		// Keep the store clean when the file is not a book (unless a book already uses it).
		if !m.st.ReferencedBookFiles()[sha] {
			_ = os.Remove(m.storedPath(sha))
			_ = m.st.DeleteBookFileRow(sha)
		}
	}
	return b, created, err
}

// importLocalCopy copies a file that lives elsewhere on this device (a 收藏 file) into the store.
func (m *Module) importLocalCopy(p, name, source string) (*store.Book, bool, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	return m.importReader(f, name, source)
}

// ---------------------------------------------------------------- remote channel

func (m *Module) channel(ctx context.Context) (syncer.Backend, []byte, error) {
	if m.Blobs == nil {
		return nil, nil, errors.New("多端同步不可用")
	}
	return m.Blobs.ModuleBlobChannel(ctx, store.SyncModBooks)
}

func (m *Module) upload(ctx context.Context, be syncer.Backend, key []byte, sha string) error {
	objKey := remoteKey(sha)
	if _, err := be.Head(ctx, objKey); err == nil {
		return nil
	}
	p, ok := m.localPath(sha)
	if !ok {
		return errors.New("本机没有这个文件")
	}
	plain, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(plain)
	if hex.EncodeToString(sum[:]) != sha {
		return errors.New("本机文件已变化（哈希不一致）")
	}
	sealed, err := syncer.Seal(key, objKey, plain)
	if err != nil {
		return err
	}
	return be.Put(ctx, objKey, sealed, "application/octet-stream")
}

// pull downloads, decrypts and verifies one file (single-flight per sha). Only called on request.
func (m *Module) pull(ctx context.Context, sha, origin string) error {
	if _, ok := m.localPath(sha); ok {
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
		if _, ok := m.localPath(sha); ok {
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
	if origin == "" {
		origin = "其他设备"
	}
	be, key, err := m.channel(ctx)
	if err != nil {
		return fmt.Errorf("此文件只在 %s 上：%v", origin, err)
	}
	objKey := remoteKey(sha)
	sealed, err := be.Get(ctx, objKey)
	if errors.Is(err, syncer.ErrNotFound) {
		f := false
		_ = m.st.SetBookFileState(sha, nil, &f)
		return fmt.Errorf("此文件只在 %s 上（对方还没有上传，或关闭了书籍文件上传）", origin)
	}
	if err != nil {
		return fmt.Errorf("从同步存储下载失败: %w", err)
	}
	plain, err := syncer.Open(key, objKey, sealed)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(plain)
	if hex.EncodeToString(sum[:]) != sha {
		return errors.New("文件内容校验失败（哈希不一致）")
	}
	if _, _, err := m.storeStream(bytes.NewReader(plain)); err != nil {
		return err
	}
	_ = m.st.RegisterBookFile(sha, "pull", "")
	t := true
	return m.st.SetBookFileState(sha, &t, &t)
}

// ---------------------------------------------------------------- watched folder

func isBookName(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".epub" || ext == ".pdf"
}

func hashFile(p string) (string, int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// scanWatchDir indexes EPUB / PDF files under the watched folder in place. A file is re-hashed only
// when its size or mtime changed since the last scan (cached in memory).
func (m *Module) scanWatchDir(ctx context.Context) (added int) {
	dir := m.st.GetBooksLocalSettings().WatchDir
	if dir == "" || !m.localFSAllowed() {
		return 0
	}
	if strings.HasPrefix(dir, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, dir[2:])
		}
	}
	seen := map[string]bool{}
	count := 0
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil {
			if d != nil && d.IsDir() && p != dir {
				return fs.SkipDir
			}
			return ctx.Err()
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") && p != dir {
				return fs.SkipDir
			}
			return nil
		}
		if !isBookName(d.Name()) || count >= maxWatchFiles {
			return nil
		}
		count++
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxBookBytes {
			return nil
		}
		seen[p] = true
		sig := fmt.Sprintf("%d/%d", info.Size(), info.ModTime().UnixNano())
		m.watchMu.Lock()
		cached, ok := m.watchCache[p]
		m.watchMu.Unlock()
		if ok && cached.sig == sig {
			return nil
		}
		sha, n, err := hashFile(p)
		if err != nil {
			return nil
		}
		m.watchMu.Lock()
		m.watchCache[p] = watchEntry{sig: sig, sha: sha}
		m.watchMu.Unlock()
		if _, created, err := m.registerBook(sha, n, p, d.Name(), "watch"); err == nil && created {
			added++
		}
		return nil
	})
	// Files that disappeared from the folder: forget the in-place path (the book stays on the shelf).
	files, _ := m.st.ListBookFiles()
	for _, f := range files {
		if f.LocalPath != "" && !seen[f.LocalPath] && !isRegular(f.LocalPath) {
			_ = m.st.ClearBookFilePath(f.SHA256)
		}
	}
	return added
}

// ---------------------------------------------------------------- background worker

// Start runs the maintenance loop (watched folder, upload, cleanup) until Stop.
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
	changed := false
	if n := m.scanWatchDir(ctx); n > 0 {
		log.Printf("书架：从书库目录新增 %d 本书", n)
		changed = true
	}

	// 1. Reconcile local presence and clean up copies of books no longer on the shelf.
	refs := m.st.ReferencedBookFiles()
	files, _ := m.st.ListBookFiles()
	now := time.Now()
	for _, f := range files {
		_, has := m.localPath(f.SHA256)
		if has != f.Local {
			_ = m.st.SetBookFileState(f.SHA256, &has, nil)
			changed = true
		}
		if refs[f.SHA256] {
			m.orphanMu.Lock()
			delete(m.orphanSince, f.SHA256)
			m.orphanMu.Unlock()
			continue
		}
		m.orphanMu.Lock()
		since, ok := m.orphanSince[f.SHA256]
		if !ok {
			since = now
			m.orphanSince[f.SHA256] = now
		}
		m.orphanMu.Unlock()
		if now.Sub(since) > localOrphanTTL {
			_ = os.Remove(m.storedPath(f.SHA256)) // never touches watched-folder files
			_ = m.st.DeleteBookFileRow(f.SHA256)
		}
	}

	cfg := m.st.GetBooksLocalSettings()
	be, key, err := m.channel(ctx)
	if err != nil || ctx.Err() != nil {
		if changed {
			m.changed("书籍文件状态更新")
		}
		return
	}
	// 2. Upload local files (quota-aware: book files must never push the bucket into the sync circuit
	// breaker, which would pause every module's sync).
	if cfg.UploadFiles {
		limit := int64(cfg.MaxUploadMB) << 20
		used, quota := m.usage(ctx, be)
		files, _ = m.st.ListBookFiles()
		books, _ := m.st.ListBooks(store.BookFilter{})
		size := map[string]int64{}
		for _, b := range books {
			size[b.FileSHA256] = b.Size
		}
		skipped := map[string]bool{}
		defer func() {
			m.orphanMu.Lock()
			m.quotaSkipped = skipped
			m.orphanMu.Unlock()
		}()
		for _, f := range files {
			if ctx.Err() != nil {
				return
			}
			if !refs[f.SHA256] || !f.Local || f.Remote {
				continue
			}
			n := size[f.SHA256]
			if limit > 0 && n > limit {
				continue
			}
			if quota > 0 && float64(used+n) > float64(quota)*quotaHeadroom {
				skipped[f.SHA256] = true
				continue
			}
			if err := m.upload(ctx, be, key, f.SHA256); err != nil {
				log.Printf("书架：上传文件 %s 失败: %v", f.SHA256[:12], err)
				continue
			}
			used += n
			t := true
			_ = m.st.SetBookFileState(f.SHA256, nil, &t)
			changed = true
		}
	}
	// 3. Learn which files exist remotely (so other devices' uploads show as downloadable), and
	// conservative remote GC once a day.
	if objs, err := be.List(ctx, remotePrefix); err == nil {
		remote := map[string]bool{}
		for _, o := range objs {
			remote[strings.TrimPrefix(o.Key, remotePrefix)] = true
		}
		files, _ = m.st.ListBookFiles()
		known := map[string]bool{}
		for _, f := range files {
			known[f.SHA256] = true
			if remote[f.SHA256] != f.Remote {
				r := remote[f.SHA256]
				_ = m.st.SetBookFileState(f.SHA256, nil, &r)
				changed = true
			}
		}
		for sha := range refs {
			if remote[sha] && !known[sha] {
				t, f := true, false
				_ = m.st.SetBookFileState(sha, &f, &t)
				changed = true
			}
		}
		if cfg.UploadFiles && time.Since(m.lastGC) > remoteGCEvery {
			m.lastGC = time.Now()
			if pending, _ := m.st.ListSyncOutbox(store.SyncModBooks); len(pending) == 0 {
				n := 0
				for _, o := range objs {
					sha := strings.TrimPrefix(o.Key, remotePrefix)
					if !validSHA(sha) || refs[sha] || time.Since(o.LastModified) < remoteOrphanTTL {
						continue
					}
					if be.Delete(ctx, o.Key) == nil {
						n++
					}
				}
				if n > 0 {
					log.Printf("书架：清理了同步存储中 %d 个无引用的书籍文件", n)
				}
			}
		}
	}
	if changed {
		m.changed("书籍文件状态更新")
	}
}

// usage returns the bucket's used bytes and the configured quota (0 = unknown).
func (m *Module) usage(ctx context.Context, be syncer.Backend) (int64, int64) {
	cfg, err := m.st.GetSyncSettings()
	if err != nil {
		return 0, 0
	}
	rep, err := syncer.ComputeUsage(ctx, be, cfg.QuotaMB)
	if err != nil {
		return 0, 0
	}
	return rep.TotalBytes, int64(cfg.QuotaMB) << 20
}
