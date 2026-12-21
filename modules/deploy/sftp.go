package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tp-life/dashbord/modules/hostkit/sshkit"

	"github.com/go-chi/chi/v5"
	"github.com/pkg/sftp"
)

const (
	sftpMaxReadBytes   = 2 * 1024 * 1024 // 2 MB text editor limit
	sftpMaxUploadBytes = 512 << 20       // 512 MB streaming upload cap
)

type sftpOnlyReader struct {
	io.Reader
}

// SFTPEntry describes one directory item returned by /sftp/list.
type SFTPEntry struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	Mode      string `json:"mode"`
	Perm      string `json:"perm"`
	ModTime   string `json:"mod_time"`
	IsDir     bool   `json:"is_dir"`
	IsSymlink bool   `json:"is_symlink"`
	Type      string `json:"type"` // dir | file | symlink
}

var protectedSFTPRoots = map[string]bool{
	"/":             true,
	"/bin":          true,
	"/boot":         true,
	"/dev":          true,
	"/etc":          true,
	"/home":         true,
	"/lib":          true,
	"/lib64":        true,
	"/opt":          true,
	"/proc":         true,
	"/root":         true,
	"/run":          true,
	"/sbin":         true,
	"/srv":          true,
	"/sys":          true,
	"/tmp":          true,
	"/usr":          true,
	"/var":          true,
	"/Users":        true,
	"/System":       true,
	"/Library":      true,
	"/Applications": true,
	"/private":      true,
}

// ResolveSFTPPath normalizes a user-provided remote path against the remote user's home directory.
func ResolveSFTPPath(raw, home string) (string, error) {
	if strings.ContainsRune(raw, 0) {
		return "", errors.New("路径包含非法字符")
	}
	h := strings.TrimSpace(home)
	if h == "" {
		h = "/"
	} else {
		h = path.Clean(h)
	}
	p := strings.TrimSpace(raw)
	if p == "" || p == "~" {
		return h, nil
	}
	if strings.HasPrefix(p, "~/") {
		p = path.Join(h, strings.TrimPrefix(p, "~/"))
	} else if !strings.HasPrefix(p, "/") {
		p = path.Join(h, p)
	}
	clean := path.Clean(p)
	if !strings.HasPrefix(clean, "/") {
		clean = "/" + clean
	}
	return clean, nil
}

// ValidateSFTPDeletePath prevents accidental deletion of "/", "$HOME", ancestors of "$HOME",
// or top-level system directories.
func ValidateSFTPDeletePath(target, home string) error {
	resolved, err := ResolveSFTPPath(target, home)
	if err != nil {
		return err
	}
	cleanHome := ""
	if strings.TrimSpace(home) != "" {
		cleanHome = path.Clean(strings.TrimSpace(home))
	}
	if protectedSFTPRoots[resolved] {
		return fmt.Errorf("禁止删除受保护的系统目录: %s", resolved)
	}
	if cleanHome != "" && resolved == cleanHome {
		return fmt.Errorf("禁止删除用户家目录: %s", resolved)
	}
	if cleanHome != "" && strings.HasPrefix(cleanHome, resolved+"/") {
		return fmt.Errorf("禁止删除家目录的上级路径: %s", resolved)
	}
	return nil
}

// IsLikelyBinary detects binary content so the inline text editor refuses to corrupt non-text files.
func IsLikelyBinary(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	sample := data
	truncated := false
	if len(sample) > 8192 {
		sample = sample[:8192]
		truncated = true
	}
	if truncated {
		for i := 0; i < 3 && len(sample) > 0 && !utf8.Valid(sample); i++ {
			sample = sample[:len(sample)-1]
		}
	}
	controlCount := 0
	for _, b := range sample {
		if b == 0 {
			return true
		}
		if b < 0x20 && b != '\t' && b != '\n' && b != '\r' && b != '\f' && b != '\b' {
			controlCount++
		}
	}
	if !utf8.Valid(sample) {
		return true
	}
	return float64(controlCount)/float64(len(sample)) > 0.10
}

func (s *Server) dialSFTP(ctx context.Context, hostID string) (*sshkit.Client, *sftp.Client, string, func(), error) {
	host, err := s.Store.GetHost(hostID)
	if err != nil {
		return nil, nil, "", nil, errors.New("未找到目标机器")
	}
	return s.ensureSFTPPool().Acquire(ctx, host)
}

// GET /api/hosts/{id}/sftp/list?path=
func (s *Server) handleSFTPList(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	_, sc, home, release, err := s.dialSFTP(r.Context(), hostID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer release()

	dir, err := ResolveSFTPPath(r.URL.Query().Get("path"), home)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	infos, err := sc.ReadDir(dir)
	if err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("读取目录 %s 失败: %w", dir, err))
		return
	}

	entries := make([]SFTPEntry, 0, len(infos))
	for _, info := range infos {
		name := info.Name()
		full := path.Join(dir, name)
		isSymlink := info.Mode()&os.ModeSymlink != 0
		isDir := info.IsDir()
		typ := "file"
		if isDir {
			typ = "dir"
		} else if isSymlink {
			typ = "symlink"
			if st, sErr := sc.Stat(full); sErr == nil && st.IsDir() {
				isDir = true
			}
		}
		entries = append(entries, SFTPEntry{
			Name:      name,
			Path:      full,
			Size:      info.Size(),
			Mode:      info.Mode().String(),
			Perm:      fmt.Sprintf("%04o", info.Mode().Perm()),
			ModTime:   info.ModTime().UTC().Format(time.RFC3339),
			IsDir:     isDir,
			IsSymlink: isSymlink,
			Type:      typ,
		})
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})

	parent := ""
	if dir != "/" {
		parent = path.Dir(dir)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":    dir,
		"parent":  parent,
		"home":    home,
		"entries": entries,
	})
}

// GET /api/hosts/{id}/sftp/download?path=
func (s *Server) handleSFTPDownload(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	rawPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if rawPath == "" {
		writeErr(w, http.StatusBadRequest, errors.New("缺少文件路径"))
		return
	}
	_, sc, home, release, err := s.dialSFTP(r.Context(), hostID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer release()

	target, err := ResolveSFTPPath(rawPath, home)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	st, err := sc.Stat(target)
	if err != nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("文件不存在或无权访问: %w", err))
		return
	}
	if st.IsDir() {
		writeErr(w, http.StatusBadRequest, errors.New("暂不支持直接下载目录，请选择具体文件"))
		return
	}
	f, err := sc.Open(target)
	if err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("打开远端文件失败: %w", err))
		return
	}
	defer f.Close()

	name := path.Base(target)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q; filename*=UTF-8''%s", name, url.PathEscape(name)))
	if st.Size() >= 0 {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", st.Size()))
	}
	w.WriteHeader(http.StatusOK)
	// f.WriteTo leverages pkg/sftp's concurrent read workers when UseConcurrentReads(true) is enabled.
	_, _ = io.CopyBuffer(w, f, make([]byte, 256*1024))
}

// GET /api/hosts/{id}/sftp/read?path=
func (s *Server) handleSFTPRead(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	rawPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if rawPath == "" {
		writeErr(w, http.StatusBadRequest, errors.New("缺少文件路径"))
		return
	}
	_, sc, home, release, err := s.dialSFTP(r.Context(), hostID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer release()

	target, err := ResolveSFTPPath(rawPath, home)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	st, err := sc.Stat(target)
	if err != nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("读取文件信息失败: %w", err))
		return
	}
	if st.IsDir() {
		writeErr(w, http.StatusBadRequest, errors.New("不能以文本方式打开目录"))
	}
	if st.Size() > sftpMaxReadBytes {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("文件过大（%.2f MB），在线文本查看/编辑上限为 2 MB，请使用下载", float64(st.Size())/(1024*1024)))
		return
	}
	f, err := sc.Open(target)
	if err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("打开文件失败: %w", err))
		return
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, sftpMaxReadBytes+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("读取文件失败: %w", err))
		return
	}
	if len(data) > sftpMaxReadBytes {
		writeErr(w, http.StatusBadRequest, errors.New("文件超过 2 MB 上限，无法在线编辑"))
		return
	}
	if IsLikelyBinary(data) {
		writeErr(w, http.StatusBadRequest, errors.New("检测到二进制文件，拒绝在线文本编辑，请使用下载功能"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"path":     target,
		"name":     path.Base(target),
		"size":     len(data),
		"mode":     st.Mode().String(),
		"perm":     fmt.Sprintf("%04o", st.Mode().Perm()),
		"mod_time": st.ModTime().UTC().Format(time.RFC3339),
		"content":  string(data),
	})
}

// PUT /api/hosts/{id}/sftp/write
func (s *Server) handleSFTPWrite(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	var body struct {
		Path    string `json:"path"`
		Content string `json:"content"`
		Backup  bool   `json:"backup"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, sftpMaxReadBytes*2+64*1024)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("请求过大或格式错误（文件内容上限 2 MB）"))
		return
	}
	if len(body.Content) > sftpMaxReadBytes {
		writeErr(w, http.StatusBadRequest, errors.New("文件内容超过 2 MB 上限"))
		return
	}
	if strings.TrimSpace(body.Path) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("文件路径不能为空"))
		return
	}

	_, sc, home, release, err := s.dialSFTP(r.Context(), hostID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer release()

	target, err := ResolveSFTPPath(body.Path, home)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	origMode := os.FileMode(0o644)
	existed := false
	if st, statErr := sc.Stat(target); statErr == nil {
		if st.IsDir() {
			writeErr(w, http.StatusBadRequest, errors.New("目标路径是目录，不能覆盖写入"))
			return
		}
		origMode = st.Mode().Perm()
		existed = true
	}

	backedUp := false
	if body.Backup && existed {
		if src, openErr := sc.Open(target); openErr == nil {
			origBytes, readErr := io.ReadAll(io.LimitReader(src, sftpMaxReadBytes+1))
			_ = src.Close()
			if readErr == nil && len(origBytes) <= sftpMaxReadBytes {
				bakPath := target + ".bak"
				if bak, createErr := sc.OpenFile(bakPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC); createErr == nil {
					_ = sc.Chmod(bakPath, origMode)
					_, bwErr := bak.Write(origBytes)
					bcErr := bak.Close()
					if bwErr == nil && bcErr == nil {
						backedUp = true
					}
				}
			}
		}
	}

	data := []byte(body.Content)
	tmp := target + fmt.Sprintf(".dashbord-tmp-%d", time.Now().UnixNano())
	if f, err := sc.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC); err == nil {
		_ = sc.Chmod(tmp, origMode)
		_, wErr := f.Write(data)
		cErr := f.Close()
		if wErr != nil || cErr != nil {
			_ = sc.Remove(tmp)
			if wErr != nil {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("写入文件失败: %w", wErr))
			} else {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("关闭文件失败: %w", cErr))
			}
			return
		}
		if rErr := sc.PosixRename(tmp, target); rErr != nil {
			_ = sc.Remove(tmp)
			if err := writeDirectSFTP(sc, target, data, origMode, existed); err != nil {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("保存文件失败: %w", err))
				return
			}
		}
	} else {
		if err := writeDirectSFTP(sc, target, data, origMode, existed); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("保存文件失败: %w", err))
			return
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"path":      target,
		"size":      len(data),
		"perm":      fmt.Sprintf("%04o", origMode),
		"backed_up": backedUp,
	})
}

func writeDirectSFTP(sc *sftp.Client, target string, data []byte, mode os.FileMode, existed bool) error {
	f, err := sc.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if !existed {
		_ = sc.Chmod(target, mode)
	}
	return nil
}

// POST /api/hosts/{id}/sftp/upload
// Streams multipart parts end-to-end without buffering the whole payload onto local disk first,
// using SSH stdin streaming (with automatic fallback to 64-way concurrent pipelined SFTP).
func (s *Server) handleSFTPUpload(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	r.Body = http.MaxBytesReader(w, r.Body, sftpMaxUploadBytes)

	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("解析上传表单失败: %w", err))
		return
	}

	client, sc, home, release, err := s.dialSFTP(r.Context(), hostID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer release()

	rawDir := strings.TrimSpace(r.URL.Query().Get("path"))

	type uploadedItem struct {
		Name string `json:"name"`
		Path string `json:"path"`
		Size int64  `json:"size"`
	}
	uploaded := make([]uploadedItem, 0, 4)

	for {
		part, pErr := mr.NextPart()
		if pErr == io.EOF {
			break
		}
		if pErr != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("读取上传数据流失败: %w", pErr))
			return
		}

		formName := part.FormName()
		fileName := part.FileName()
		if fileName == "" {
			if formName == "path" {
				valBytes, _ := io.ReadAll(io.LimitReader(part, 4096))
				if v := strings.TrimSpace(string(valBytes)); v != "" {
					rawDir = v
				}
			}
			_ = part.Close()
			continue
		}

		dir, dErr := ResolveSFTPPath(rawDir, home)
		if dErr != nil {
			_ = part.Close()
			writeErr(w, http.StatusBadRequest, dErr)
			return
		}

		base := path.Base(strings.ReplaceAll(fileName, "\\", "/"))
		if base == "" || base == "." || base == ".." || base == "/" {
			_ = part.Close()
			writeErr(w, http.StatusBadRequest, fmt.Errorf("非法文件名: %s", fileName))
			return
		}
		dest := path.Join(dir, base)

		// Count bytes streamed from HTTP request body
		var written int64
		counting := &countingReader{r: part, n: &written}

		// Try raw SSH streaming first (maximum throughput over high-RTT / jump-host links); if it fails
		// before reading (e.g. restricted shell or permission issue), or if bytes were not consumed, fall back to pipelined SFTP.
		dst, createErr := sc.Create(dest)
		if createErr == nil {
			// Force pkg/sftp's 64-worker concurrent pipelined ReadFrom path (bypassing WriterTo)
			n, copyErr := dst.ReadFrom(sftpOnlyReader{Reader: counting})
			_ = part.Close()
			closeErr := dst.Close()
			if copyErr != nil {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("上传 %s 失败: %w", base, copyErr))
				return
			}
			if closeErr != nil {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("保存 %s 失败: %w", base, closeErr))
				return
			}
			uploaded = append(uploaded, uploadedItem{Name: base, Path: dest, Size: n})
			continue
		}

		// Fallback if SFTP Create failed (e.g. parent dir missing): try SSH stream which runs mkdir -p
		if streamErr := client.StreamReaderToRemoteFile(r.Context(), counting, 0, dest, "0644", nil); streamErr != nil {
			_ = part.Close()
			writeErr(w, http.StatusBadRequest, fmt.Errorf("创建远端文件 %s 失败: %w", dest, createErr))
			return
		}
		_ = part.Close()
		uploaded = append(uploaded, uploadedItem{Name: base, Path: dest, Size: written})
	}

	if len(uploaded) == 0 {
		writeErr(w, http.StatusBadRequest, errors.New("未选择上传文件"))
		return
	}

	dir, _ := ResolveSFTPPath(rawDir, home)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"dir":      dir,
		"uploaded": uploaded,
	})
}

type countingReader struct {
	r io.Reader
	n *int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 && c.n != nil {
		*c.n += int64(n)
	}
	return n, err
}

// POST /api/hosts/{id}/sftp/mkdir
func (s *Server) handleSFTPMkdir(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	var body struct {
		Path string `json:"path"`
		Dir  string `json:"dir"`
		Name string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	_, sc, home, release, err := s.dialSFTP(r.Context(), hostID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer release()

	rawTarget := strings.TrimSpace(body.Path)
	if rawTarget == "" {
		name := strings.TrimSpace(body.Name)
		if name == "" || name == "." || name == ".." || strings.Contains(name, "/") {
			writeErr(w, http.StatusBadRequest, errors.New("目录名称不合法"))
			return
		}
		baseDir, err := ResolveSFTPPath(body.Dir, home)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		rawTarget = path.Join(baseDir, name)
	}
	target, err := ResolveSFTPPath(rawTarget, home)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := sc.MkdirAll(target); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("创建目录 %s 失败: %w", target, err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "path": target})
}

// POST /api/hosts/{id}/sftp/rename
func (s *Server) handleSFTPRename(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	var body struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	if strings.TrimSpace(body.From) == "" || strings.TrimSpace(body.To) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("源路径和目标路径不能为空"))
		return
	}
	_, sc, home, release, err := s.dialSFTP(r.Context(), hostID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer release()

	from, err := ResolveSFTPPath(body.From, home)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	to, err := ResolveSFTPPath(body.To, home)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := ValidateSFTPDeletePath(from, home); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("禁止移动受保护路径: %w", err))
		return
	}
	if err := sc.PosixRename(from, to); err != nil {
		if err2 := sc.Rename(from, to); err2 != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("重命名失败: %w", err2))
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "from": from, "to": to})
}

// POST /api/hosts/{id}/sftp/delete
func (s *Server) handleSFTPDelete(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	var body struct {
		Path      string `json:"path"`
		Recursive bool   `json:"recursive"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	if strings.TrimSpace(body.Path) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("删除路径不能为空"))
		return
	}
	_, sc, home, release, err := s.dialSFTP(r.Context(), hostID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer release()

	target, err := ResolveSFTPPath(body.Path, home)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := ValidateSFTPDeletePath(target, home); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	st, err := sc.Lstat(target)
	if err != nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("路径不存在: %w", err))
		return
	}
	if st.IsDir() && st.Mode()&os.ModeSymlink == 0 {
		if body.Recursive {
			if err := sftpRemoveAll(sc, target, 0); err != nil {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("删除目录失败: %w", err))
				return
			}
		} else {
			if err := sc.RemoveDirectory(target); err != nil {
				writeErr(w, http.StatusBadRequest, fmt.Errorf("删除目录失败（如目录非空请开启递归删除）: %w", err))
				return
			}
		}
	} else {
		if err := sc.Remove(target); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("删除文件失败: %w", err))
			return
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": target})
}

func sftpRemoveAll(sc *sftp.Client, dir string, depth int) error {
	if depth > 32 {
		return errors.New("目录层级过深，已中止递归删除")
	}
	entries, err := sc.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		child := path.Join(dir, e.Name())
		if e.IsDir() && e.Mode()&os.ModeSymlink == 0 {
			if err := sftpRemoveAll(sc, child, depth+1); err != nil {
				return err
			}
		} else {
			if err := sc.Remove(child); err != nil {
				return err
			}
		}
	}
	return sc.RemoveDirectory(dir)
}
