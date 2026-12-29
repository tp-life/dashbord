package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/pkg/sftp"

	"dashbord/modules/hostkit/sftpkit"
	"dashbord/modules/hostkit/sshkit"
)

const (
	sftpMaxReadBytes   = sftpkit.MaxReadBytes
	sftpMaxUploadBytes = sftpkit.MaxUploadBytes
)

// SFTPEntry 兼容复用 hostkit/sftpkit 的条目定义。
type SFTPEntry = sftpkit.Entry

// ResolveSFTPPath 规范化远端路径。
func ResolveSFTPPath(raw, home string) (string, error) {
	return sftpkit.ResolvePath(raw, home)
}

// ValidateSFTPDeletePath 校验待删除或移动的目标路径。
func ValidateSFTPDeletePath(target, home string) error {
	return sftpkit.ValidateDeletePath(target, home)
}

// IsLikelyBinary 检测字节切片是否为二进制内容。
func IsLikelyBinary(data []byte) bool {
	return sftpkit.IsLikelyBinary(data)
}

func (s *Server) dialSFTP(ctx context.Context, hostID string) (*sshkit.Client, *sftp.Client, string, func(), error) {
	host, err := s.Store.GetHost(hostID)
	if err != nil {
		return nil, nil, "", nil, errors.New("未找到目标机器")
	}
	return s.ensureSFTPPool().Acquire(ctx, host.Connection())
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

	res, err := sftpkit.ListDir(sc, r.URL.Query().Get("path"), home)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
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

	target, err := sftpkit.ResolvePath(rawPath, home)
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

	res, err := sftpkit.ReadFile(sc, rawPath, home, sftpMaxReadBytes)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// PUT /api/hosts/{id}/sftp/write
func (s *Server) handleSFTPWrite(w http.ResponseWriter, r *http.Request) {
	hostID := chi.URLParam(r, "id")
	var body struct {
		Path            string `json:"path"`
		Content         string `json:"content"`
		Backup          bool   `json:"backup"`
		ExpectedVersion string `json:"expected_version"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, sftpMaxReadBytes*2+64*1024)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("请求过大或格式错误（文件内容上限 2 MB）"))
		return
	}
	_, sc, home, release, err := s.dialSFTP(r.Context(), hostID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer release()

	res, err := sftpkit.WriteFile(sc, home, sftpkit.WriteOptions{
		Path:            body.Path,
		Content:         body.Content,
		Backup:          body.Backup,
		ExpectedVersion: body.ExpectedVersion,
		MaxBytes:        sftpMaxReadBytes,
	})
	if err != nil {
		if errors.Is(err, sftpkit.ErrVersionConflict) {
			writeErr(w, http.StatusConflict, err)
			return
		}
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"path":      res.Path,
		"size":      res.Size,
		"perm":      res.Perm,
		"mod_time":  res.ModTime,
		"version":   res.Version,
		"backed_up": res.BackedUp,
	})
}

// POST /api/hosts/{id}/sftp/upload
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
	uploaded := make([]sftpkit.UploadItem, 0, 4)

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

		dir, dErr := sftpkit.ResolvePath(rawDir, home)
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

		var written int64
		counting := &countingReader{r: part, n: &written}

		dst, createErr := sc.Create(dest)
		if createErr == nil {
			n, copyErr := dst.ReadFrom(sftpkit.OnlyReader{Reader: counting})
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
			uploaded = append(uploaded, sftpkit.UploadItem{Name: base, Path: dest, Size: n})
			continue
		}

		if streamErr := client.StreamReaderToRemoteFile(r.Context(), counting, 0, dest, "0644", nil); streamErr != nil {
			_ = part.Close()
			writeErr(w, http.StatusBadRequest, fmt.Errorf("创建远端文件 %s 失败: %w", dest, createErr))
			return
		}
		_ = part.Close()
		uploaded = append(uploaded, sftpkit.UploadItem{Name: base, Path: dest, Size: written})
	}

	if len(uploaded) == 0 {
		writeErr(w, http.StatusBadRequest, errors.New("未选择上传文件"))
		return
	}

	dir, _ := sftpkit.ResolvePath(rawDir, home)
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

	target, err := sftpkit.Mkdir(sc, home, body.Path, body.Dir, body.Name)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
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
	_, sc, home, release, err := s.dialSFTP(r.Context(), hostID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer release()

	from, to, err := sftpkit.Rename(sc, home, body.From, body.To)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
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
	_, sc, home, release, err := s.dialSFTP(r.Context(), hostID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	defer release()

	target, err := sftpkit.Delete(sc, home, body.Path, body.Recursive)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": target})
}
