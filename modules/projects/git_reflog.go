// 本机恢复记录只显示提交和引用信息，仓库路径与原始日志不进入数据库。找回内容使用完整对象号，新建分支不切换工作树。
package projects

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// historyEntry 区分仓库共享的恢复引用、工作树独立的 HEAD 移动记录和当前历史，避免把日志序号当作稳定标识。
type historyEntry struct {
	Source  string    `json:"source"`
	Ref     string    `json:"ref"`
	OID     string    `json:"oid"`
	Subject string    `json:"subject"`
	At      time.Time `json:"at"`
}

// historyRows 接收 raw（Git 四字段输出）、source（记录类型），返回可直接展示的本机记录。
// Reflog 使用引用移动时间，恢复引用使用创建时写入名称的时间，不能误用旧提交的作者时间。
func historyRows(raw []byte, source string) []historyEntry {
	rows := []historyEntry{}
	for _, line := range strings.Split(string(raw), "\n") {
		f := strings.SplitN(line, "\x00", 4)
		if len(f) != 4 || validSHA(f[0]) != nil || len(f[0]) != 40 && len(f[0]) != 64 {
			continue
		}
		ref, date := f[1], f[2]
		if source == "reflog" {
			_, stamp, ok := strings.Cut(ref, "@{")
			if !ok {
				continue
			}
			parts := strings.Fields(strings.TrimSuffix(stamp, "}"))
			if len(parts) == 0 {
				continue
			}
			date = parts[0]
			ref = "HEAD@{" + strconv.Itoa(len(rows)) + "}"
		}
		sec, err := strconv.ParseInt(date, 10, 64)
		if err != nil {
			continue
		}
		at := time.Unix(sec, 0).UTC()
		if source == "saved" {
			suffix, ok := strings.CutPrefix(ref, historyPrefix)
			if !ok {
				continue
			}
			stamp, _, _ := strings.Cut(suffix, "-")
			if created, err := time.Parse("20060102T150405Z", stamp); err == nil {
				at = created
			}
		}
		rows = append(rows, historyEntry{Source: source, Ref: ref, OID: f[0], Subject: gitDiagnostic(f[3]), At: at})
	}
	return rows
}

// handleHistoryList 接收 w（本机响应流）、r（项目历史查询），无返回值。单类记录不可用时仍展示其余恢复来源。
// 不使用 --all，以免把其他工作树的临时引用或储藏混入当前分支。日志已过期时不能承诺找回未提交文件。
func (m *Module) handleHistoryList(w http.ResponseWriter, r *http.Request) {
	_, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), readTimeout)
	defer cancel()
	root, _, err := gitWriteScope(ctx, dir)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	raw, err := runGit(ctx, root, "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=no")
	if err != nil {
		writeErr(w, 409, errors.New("无法核对本机分支"))
		return
	}
	status := parseStatus(raw)
	rows := []historyEntry{}
	warnings := []string{}
	saved, err := runGit(ctx, root, "for-each-ref", "--sort=-refname", "--format=%(objectname)%00%(refname)%00%(committerdate:unix)%00%(subject)", historyPrefix)
	if err != nil {
		warnings = append(warnings, "无法读取本机恢复引用")
	} else {
		rows = append(rows, historyRows(saved, "saved")...)
	}
	if status.HeadSHA != "" {
		// 读取具体提交的历史，期间分支移动不会改变这一页的起点。写入仍以独立预览和重新核对为准。
		log, err := runGit(ctx, root, "log", "-100", "--format=%H%x00%x00%ct%x00%s", status.HeadSHA, "--")
		if err != nil {
			warnings = append(warnings, "无法读取当前提交历史")
		} else {
			rows = append(rows, historyRows(log, "commit")...)
		}
		events, err := runGit(ctx, root, "reflog", "show", "-100", "--date=unix", "--format=%H%x00%gD%x00%ct%x00%gs", "HEAD")
		if err != nil {
			warnings = append(warnings, "HEAD 日志不可用，请核对是否启用了 Reflog")
		} else {
			rows = append(rows, historyRows(events, "reflog")...)
		}
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, map[string]any{"rows": rows, "warnings": warnings, "head": status.HeadSHA, "branch": status.Branch})
}
