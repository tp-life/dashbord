// 源码阅读负责核实本机已导入的项目。该定位请求只存在于本次打开过程，不会创建仓库、改绑目录或同步路径。
package codelab

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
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

// readerBinding 是单次定位使用的本机快照。目录身份用于识别同路径换仓，不返回给调用者，也不纳入同步或备份。
type readerBinding struct {
	repo CodelabRepo
	root os.FileInfo
}

// readerRepos 接收 ctx（context.Context，定位期限）与 project（string，已授权项目标识），返回该项目全部本机阅读绑定或查询错误。
// 一次只读语句取得本模块的路径和阅读范围，不访问项目表、不加写锁。任何扫描失败都必须中止，不能漏掉重复绑定。
func (s *Store) readerRepos(ctx context.Context, project string) ([]CodelabRepo, error) {
	rows, err := s.db().QueryContext(ctx, `SELECT r.id, r.subdir, l.local_dir, l.source, l.project_id
		FROM codelab_repo_local l JOIN codelab_repos r ON r.id=l.repo_id
		WHERE l.source='project' AND l.project_id=?`, project)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var repos []CodelabRepo
	for rows.Next() {
		var repo CodelabRepo
		if err := rows.Scan(&repo.ID, &repo.Subdir, &repo.LocalDir, &repo.Source, &repo.ProjectID); err != nil {
			return nil, err
		}
		repos = append(repos, repo)
	}
	return repos, rows.Err()
}

// resolveReader 接收 ctx（context.Context，限时请求）与 target（readerTarget，项目及位置），返回唯一绑定或权限、查询错误。
// 未导入和重复导入都返回空绑定。先通过公开能力核对项目，释放数据库游标后再检查目录，避免跨能力调用占用数据库连接。
func (m *Module) resolveReader(ctx context.Context, target readerTarget) (readerBinding, error) {
	refs, err := m.localProjects(ctx, target.ProjectID)
	if err != nil || len(refs) != 1 || ctx.Err() != nil || !m.localAllowed() {
		return readerBinding{}, errReaderAccess
	}
	repos, err := m.Store.readerRepos(ctx, target.ProjectID)
	if err != nil {
		return readerBinding{}, err
	}
	id := boundReader(refs[0], repos, target)
	if id == "" {
		return readerBinding{}, nil
	}
	root, err := os.Stat(refs[0].LocalDir)
	if err != nil || !root.IsDir() {
		return readerBinding{}, errReaderTarget
	}
	for _, repo := range repos {
		if repo.ID == id {
			return readerBinding{repo: repo, root: root}, nil
		}
	}
	return readerBinding{}, errReaderTarget
}

var errReaderAccess = errors.New("项目不可用或未授权本机源码访问")

// readerHead 接收 ctx（context.Context，请求期限）、dir 和 head（string，本机目录及完整提交号）。
// 返回当前检出是否仍为所选提交。Git 错误、取消及版本不符均按失效处理，不接受历史提交代替当前版本。
func readerHead(ctx context.Context, dir, head string) bool {
	raw, err := traceGit(ctx, dir, 128, "rev-parse", "--verify", "HEAD^{commit}")
	return err == nil && strings.TrimSpace(string(raw)) == head
}

// readerText 接收 ctx（context.Context，整个打开过程的期限）、dir（string，本机阅读目录）和 target（readerTarget，提交位置）。
// 返回固定提交的文本或定位错误。复用本模块受限 Git 读取，取消请求即停止子进程，不从远端补取缺失对象。
func readerText(ctx context.Context, dir string, target readerTarget) ([]byte, error) {
	const maxSize = 512 << 10
	if target.Line < 1 || !traceSHA.MatchString(target.Head) || strings.ContainsAny(target.File, "\\\r\n\x00") {
		return nil, errReaderTarget
	}
	// 先验证当前检出和路径，不允许借历史对象号或路径归一化扩大读取范围。
	_, rel, err := resolveSafeRepoPath(dir, target.File)
	if err != nil || filepath.ToSlash(rel) != target.File || !readerHead(ctx, dir, target.Head) {
		return nil, errReaderTarget
	}
	data, err := traceFile(ctx, dir, target.Head, target.File)
	if err != nil || len(data) == 0 || len(data) > maxSize || target.Line > 1+bytes.Count(bytes.TrimSuffix(data, []byte("\n")), []byte("\n")) {
		return nil, errReaderTarget
	}
	return data, nil
}

// projectReader 接收 ctx（context.Context，受 HTTP 取消控制）和 in（readerTarget，所选提交位置）。
// 返回阅读仓库标识，未导入返回空串。版本、权限、目录或阅读范围变动时拒绝返回旧标识，不自动重试或切换到其他绑定。
func (m *Module) projectReader(ctx context.Context, in readerTarget) (string, error) {
	before, err := m.resolveReader(ctx, in)
	if err != nil || before.repo.ID == "" {
		return "", err
	}
	data, err := readerText(ctx, before.repo.LocalDir, in)
	if err != nil {
		return "", err
	}
	// 读取提交对象期间可能撤权、重绑或回收。重新经能力解析，不用先前的路径绕过授权，
	// 再用同一次读取的完整文本比对当前文件，避免核对摘要与读取行号时看到两个不同版本。
	after, err := m.resolveReader(ctx, in)
	if err != nil {
		return "", err
	}
	if after.repo.ID != before.repo.ID || after.repo.LocalDir != before.repo.LocalDir ||
		after.repo.Subdir != before.repo.Subdir || !os.SameFile(before.root, after.root) {
		return "", errReaderTarget
	}
	if !readerHead(ctx, after.repo.LocalDir, in.Head) || !traceReadable(after.repo.LocalDir, in.File, data) {
		return "", errReaderTarget
	}
	if ctx.Err() != nil || !m.localAllowed() {
		return "", errReaderAccess
	}
	return after.repo.ID, nil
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
	// 两轮目录解析和本机 Git 共用一个短于前端调用期限的预算，避免各步骤独立计时导致迟到打开。
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	id, err := m.projectReader(ctx, in)
	switch {
	case errors.Is(err, errReaderAccess):
		writeJSON(w, 403, map[string]string{"error": errReaderAccess.Error()})
	case errors.Is(err, errReaderTarget):
		writeJSON(w, 409, map[string]string{"error": errReaderTarget.Error()})
	case err != nil:
		writeJSON(w, 500, map[string]string{"error": "读取本机仓库失败"})
	default:
		writeJSON(w, 200, map[string]string{"repo_id": id})
	}
}
