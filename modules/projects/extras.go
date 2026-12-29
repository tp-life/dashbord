// 项目关联笔记读取及批量拉取的单仓执行入口。
package projects

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
)

// ProjectNoteNode 是当前授权下可展示的单个目录节点，仅用于本次响应。
type ProjectNoteNode struct {
	ID        string    `json:"id"`
	ParentID  string    `json:"parent_id,omitempty"`
	Title     string    `json:"title"`
	Icon      string    `json:"icon,omitempty"`
	Depth     int       `json:"depth"`
	UpdatedAt time.Time `json:"updated_at"`
}

// handleNoteTree 接收 w（http.ResponseWriter）及 r（*http.Request），无返回值。
// 查询失败时返回项目错误。引用失效、无权和提供者不可用分开呈现，只有明确的空引用允许新建主笔记。
func (m *Module) handleNoteTree(w http.ResponseWriter, r *http.Request) {
	id, err := m.st.linkedNoteID(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	status := "unlinked"
	var view noteProjection
	if id != "" {
		view, err = m.lookupNote(r.Context(), noteLookup{ID: id, Tree: true})
		switch {
		case err == nil:
			status = "linked"
		case errors.Is(err, errDraftNoteDenied):
			status = "denied"
		case errors.Is(err, errDraftNoteMissing):
			status = "missing"
		default:
			status = "unavailable"
		}
	}
	if view.Children == nil {
		view.Children = []ProjectNoteNode{}
	}
	// 目录可能因锁定或权限变动立即失效，浏览器不应复用上一次授权下的响应。
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"status": status, "note_id": id, "root": view.Root, "children": view.Children,
	})
}

// batchPullOne 按 t（batchTarget，已确认目标）核实工作区，name（string）仅用于回执。
// ctx（context.Context）控制取消。返回 batchItemResult，状态漂移、占用或命令错误均只影响当前目标。
func (m *Module) batchPullOne(ctx context.Context, t batchTarget, name string) batchItemResult {
	res := batchItemResult{ID: t.ID, Name: name, UpdatedAt: t.UpdatedAt}
	// 与单仓操作共用互斥标记。排队期间仓库可能已切换，获取执行权后再检查实际工作区。
	m.opMu.Lock()
	if cur := m.busy[t.ID]; cur != "" {
		m.opMu.Unlock()
		res.Error = "正在执行 " + cur
		return res
	}
	m.busy[t.ID] = "pull"
	m.opMu.Unlock()
	// 无参清理函数释放项目占用标记，无返回值，错误与取消路径同样执行。
	defer func() {
		m.opMu.Lock()
		delete(m.busy, t.ID)
		m.opMu.Unlock()
	}()

	p, err := m.st.GetProject(t.ID)
	if err != nil || !t.matchesPull(p, p.Git) || ctx.Err() != nil {
		res.Error = errBatchChanged.Error()
		return res
	}
	dir := expandHome(p.LocalDir)
	status, err := gitStatus(ctx, dir)
	if err != nil || !t.matchesPull(p, &status.GitSnapshot) {
		res.Error = errBatchChanged.Error()
		return res
	}
	var execCfg *gitExecConfig
	if p.GitAccountID != "" {
		viaProxy := false
		if p.GitAccountID != BuiltinGitHubAccountID {
			if acct, aerr := m.st.GetGitAccount(p.GitAccountID); aerr == nil {
				viaProxy = acct.ViaProxy
			}
		}
		execCfg, err = m.prepareGitExec(ctx, p.RepoRemote, p.GitAccountID, "", viaProxy)
		if execCfg != nil {
			defer execCfg.cleanup()
		}
	}
	var out string
	if err == nil {
		out, err = gitRemoteOpWithExec(ctx, dir, "pull", execCfg)
	}
	m.Refresh(ctx, p)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	res.OK = true
	res.Message = lastLines(out, 1)
	if res.Message == "" {
		res.Message = "已是最新"
	}
	return res
}
