// 源码阅读负责核实本机已导入的项目。该定位请求只存在于本次打开过程，不会创建仓库、改绑目录或同步路径。
package codelab

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// readerTarget 仅接受提交内的位置，实际目录由本机授权能力取得，不能由前端指定。
type readerTarget struct {
	ProjectID string `json:"project_id"`
	Head      string `json:"head"`
	File      string `json:"file"`
	Line      int    `json:"line"`
}

var errReaderTarget = errors.New("本机文件与提交或阅读范围不符，请检查项目绑定和文件改动")

// boundReader 输入 ref（授权项目）、repos（本模块的仓库快照）与 target（定位），返回唯一匹配的本机仓库或空值。
// 仅使用已有项目绑定，多个结果不能由列表顺序决定，目录不同、子目录越界或失效均不自动修复。
func boundReader(ref ProjectRef, repos []CodelabRepo, target readerTarget) string {
	if ref.ID != target.ProjectID || ref.LocalDir == "" || target.ProjectID == "" {
		return ""
	}
	root, err := os.Stat(ref.LocalDir)
	if err != nil || !root.IsDir() {
		return ""
	}
	id := ""
	for _, repo := range repos {
		if repo.Source != "project" || repo.ProjectID != ref.ID || repo.LocalDir == "" {
			continue
		}
		if repo.Subdir != "" && !strings.HasPrefix(target.File, strings.TrimSuffix(repo.Subdir, "/")+"/") {
			continue
		}
		info, err := os.Stat(repo.LocalDir)
		if err != nil || !os.SameFile(root, info) {
			continue
		}
		if id != "" {
			return ""
		}
		id = repo.ID
	}
	return id
}

// checkReaderFile 输入 dir（授权根目录）和 target（相对路径、行号与完整提交），返回文件不存在、行号越界或版本不符错误。
// 阅读器显示本机文本，项目页显示提交内容。必须核对实际 blob，拒绝符号链接、未提交修改及无法精确定位的行。
func checkReaderFile(dir string, target readerTarget) error {
	const maxSize = 512 << 10
	if target.Line < 1 || (len(target.Head) != 40 && len(target.Head) != 64) || strings.ContainsAny(target.File, "\\\r\n\x00") {
		return errReaderTarget
	}
	full, rel, err := resolveSafeRepoPath(dir, target.File)
	if err != nil || filepath.ToSlash(rel) != target.File {
		return errReaderTarget
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return errReaderTarget
	}
	root, err = filepath.Abs(root)
	if err != nil || full != filepath.Join(root, rel) {
		return errReaderTarget
	}
	info, err := os.Stat(full)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxSize {
		return errReaderTarget
	}
	if runGitQuick(dir, "rev-parse", "--verify", "HEAD^{commit}") != target.Head {
		return errReaderTarget
	}
	// 以当前提交为唯一来源。显式路径参数和字面匹配避免特殊文件名扩展到其他条目。
	entry := runGitQuick(dir, "--literal-pathspecs", "--no-replace-objects", "ls-tree", "-z", target.Head, "--", target.File)
	meta, name, ok := strings.Cut(entry, "\t")
	fields := strings.Fields(meta)
	if !ok || name != target.File+"\x00" || len(fields) != 3 || (fields[0] != "100644" && fields[0] != "100755") {
		return errReaderTarget
	}
	if runGitQuick(dir, "hash-object", "--no-filters", "--", target.File) != fields[2] {
		return errReaderTarget
	}
	f, err := os.Open(full)
	if err != nil {
		return errReaderTarget
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil || len(data) == 0 || len(data) > maxSize || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return errReaderTarget
	}
	if target.Line > 1+bytes.Count(bytes.TrimSuffix(data, []byte("\n")), []byte("\n")) {
		return errReaderTarget
	}
	return nil
}

// handleProjectReader 接收 w（响应）及 r（只读定位请求），无返回值。拒绝无权限、失效或超出范围的定位。
// 仅查询本模块仓库快照，无需写事务或锁；跨模块调用与文件检查均在数据库查询之外，不保留本机地址。
func (m *Module) handleProjectReader(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	var in readerTarget
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&in) != nil || in.ProjectID == "" || in.File == "" {
		writeJSON(w, 400, map[string]string{"error": "缺少项目或源码位置"})
		return
	}
	refs, err := m.localProjects(r.Context(), in.ProjectID)
	if err != nil || len(refs) != 1 {
		writeJSON(w, 403, map[string]string{"error": "项目不可用或未授权本机源码访问"})
		return
	}
	repos, err := m.Store.ListCodelabRepos()
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "读取本机仓库失败"})
		return
	}
	id := boundReader(refs[0], repos, in)
	if id != "" && checkReaderFile(refs[0].LocalDir, in) != nil {
		writeJSON(w, 409, map[string]string{"error": errReaderTarget.Error()})
		return
	}
	writeJSON(w, 200, map[string]string{"repo_id": id})
}
