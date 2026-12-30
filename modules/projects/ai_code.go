// 助手单文件选材基于已获准的提交。候选只读取树差异，用户明确选择后才读取对象；路径、选择与原文都不写入同步或备份。
package projects

import (
	"bytes"
	"context"
	"net/http"
	"strings"

	"dashbord/modules/projects/domain/disclosure"
	"github.com/go-chi/chi/v5"
)

// assistantFile 是本机文件选择器的最小投影。两端对象只在服务端本次读取期间使用，不能由客户端提供。
type assistantFile struct {
	Key           string `json:"key"`
	Path          string `json:"path"`
	Status        string `json:"status"`
	before, after string
}

// assistantFiles 接收 ctx（限定时长的上下文）、dir（真实根目录）及 item（当前会话核实的提交）。
// 返回有界的可选普通文件或范围错误。合并提交没有唯一父版本，浅克隆边界也不应被当成新增整个仓库。
func assistantFiles(ctx context.Context, dir string, item assistantCommitItem) ([]assistantFile, error) {
	data, err := readAIGit(ctx, dir, "--no-replace-objects", "rev-list", "--parents", "-1", item.ID, "--")
	parents := strings.Fields(string(data))
	if err != nil || len(parents) == 0 || parents[0] != item.ID || len(parents) > 2 {
		return nil, errAIContext
	}
	args := []string{"--no-replace-objects", "diff-tree", "--no-commit-id", "-r", "--raw", "-z", "--no-abbrev", "--no-renames", "--no-ext-diff", "--no-textconv"}
	if len(parents) == 1 {
		shallow, e := readAIGit(ctx, dir, "rev-parse", "--is-shallow-repository")
		if e != nil || strings.TrimSpace(string(shallow)) != "false" {
			return nil, errAIContext
		}
		args = append(args, "--root")
	} else {
		if !assistantObjectID(parents[1]) {
			return nil, errAIContext
		}
		args = append(args, parents[1])
	}
	raw, err := readAIGit(ctx, dir, append(args, item.ID, "--")...)
	if err != nil {
		return nil, errAIContext
	}
	files := []assistantFile{}
	for len(raw) > 0 {
		header, rest, ok := bytes.Cut(raw, []byte{0})
		name, tail, done := bytes.Cut(rest, []byte{0})
		fields := strings.Fields(string(header))
		if !ok || !done || len(fields) != 5 || !strings.HasPrefix(fields[0], ":") || !assistantObjectID(fields[2]) || !assistantObjectID(fields[3]) {
			return nil, errAIContext
		}
		raw = tail
		path := string(name)
		old, newMode := fields[0][1:], fields[1]
		// 类型变化、符号链接和子模块不能作为文件读取。只改权限的记录没有正文差异，避免误授权整份源码。
		if !ordinaryGitSide(old) || !ordinaryGitSide(newMode) || fields[2] == fields[3] || !disclosure.AllowedSource(path) {
			continue
		}
		entry := assistantFile{Path: path, Status: fields[4], before: fields[2], after: fields[3]}
		switch entry.Status {
		case "A":
			entry.before = ""
		case "D":
			entry.after = ""
		case "M":
		default:
			continue
		}
		// 标识绑定任务版本、提交、完整相对路径和双端对象。即便同名文件内容相同，也不能跨会话范围复用。
		entry.Key = timelineHash([]string{"assistant-file/v1", item.Revision, item.ID, path, entry.Status, entry.before, entry.after})
		files = append(files, entry)
		if len(files) > 200 {
			return nil, errAIContext
		}
	}
	return files, nil
}

// assistantBlob 接收 ctx（限时上下文）、dir（已核实根目录）、id（树清单中的普通文件对象）。
// 返回完整文本或统一错误。Git 仅按对象读取，不解析用户路径，不跟随符号链接，也不执行工作树过滤器。
func assistantBlob(ctx context.Context, dir, id string) (string, error) {
	if !assistantObjectID(id) {
		return "", errAIContext
	}
	raw, err := readAIGit(ctx, dir, "--no-replace-objects", "cat-file", "blob", id)
	if err != nil {
		return "", errAIContext
	}
	return disclosure.SourceText(raw)
}

// assistantExcerpt 接收 ctx（限时上下文）、dir（本机仓库）、file（已核对的清单项）及 sel（本次选择）。
// 返回授权文字或不可用错误。源码只读取新版本，差异必须核对双方文件，任一方不可读都不能退化成只发一侧。
func assistantExcerpt(ctx context.Context, dir string, file assistantFile, sel disclosure.CodeSelection) (string, error) {
	var before, after string
	var err error
	if file.after != "" {
		after, err = assistantBlob(ctx, dir, file.after)
		if err != nil {
			return "", errAIContext
		}
	}
	if sel.Mode == "code" {
		return sel.Extract(after)
	}
	if file.before != "" {
		before, err = assistantBlob(ctx, dir, file.before)
		if err != nil {
			return "", errAIContext
		}
	}
	if file.Status == "A" {
		return disclosure.WholeFileDiff(after, true)
	}
	if file.Status == "D" {
		return disclosure.WholeFileDiff(before, false)
	}
	// 两端均存在时直接比较已核对的对象，避免路径由文件变为目录时连同未授权子项一起输出。
	patch, err := readAIGit(ctx, dir, "--no-replace-objects", "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames", "--unified=0", "--inter-hunk-context=0", "--no-indent-heuristic", "--output-indicator-new=+", "--output-indicator-old=-", file.before, file.after, "--")
	if err != nil {
		return "", errAIContext
	}
	return disclosure.ShortDiff(patch)
}

// assistantFileEvidence 接收 ctx（限时上下文）、dir（真实目录）、items（已选提交）、sel（可选取材范围）。
// 返回仅供本机选择的列表或本次来源。列表必须恰好指定一个提交，问答必须在此前已勾选的提交中找到该文件。
func assistantFileEvidence(ctx context.Context, dir string, items []assistantCommitItem, sel *disclosure.CodeSelection) ([]assistantFile, *assistantSource, error) {
	if sel == nil && len(items) != 1 || sel != nil && sel.Validate() != nil {
		return nil, nil, errAIContext
	}
	for _, item := range items {
		if sel != nil && sel.Commit != item.ID {
			continue
		}
		files, err := assistantFiles(ctx, dir, item)
		if err != nil {
			return nil, nil, errAIContext
		}
		if sel == nil {
			return files, nil, nil
		}
		for _, file := range files {
			if file.Key != sel.File {
				continue
			}
			text, e := assistantExcerpt(ctx, dir, file, *sel)
			if e != nil {
				return nil, nil, errAIContext
			}
			return nil, &assistantSource{Kind: sel.Mode, ID: item.ID, Updated: item.At, Text: text, File: file.Path}, nil
		}
	}
	return nil, nil, errAIContext
}

// handleAssistantFiles 接收 w（HTTP 响应）和 r（项目、可选任务与单条提交），无返回值。仅返回本机候选，不创建外发确认。
// 候选也受项目停止代次约束。错误不包含命令、路径、原始文件名或旧版本，防止过期选择探测其他仓库。
func (m *Module) handleAssistantFiles(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Task   string                `json:"task_id"`
		Commit assistantCommitChoice `json:"commit"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	r, permit := m.readAssistantRequest(w, r, &in, "")
	if permit == nil {
		return
	}
	defer permit.release()
	id := chi.URLParam(r, "id")
	evidence, err := m.st.assistantGitSources(r.Context(), id, assistantInput{TaskID: in.Task, Commits: []assistantCommitChoice{in.Commit}}, true)
	if err != nil || evidence.files == nil || !permit.current(r, m) {
		writeErr(w, 409, errAIContext)
		return
	}
	writeJSON(w, 200, map[string]any{"items": evidence.files})
}
