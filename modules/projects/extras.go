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
	// 失败响应也禁止复用，避免按旧绑定恢复标题。
	w.Header().Set("Cache-Control", "private, no-store")
	project := chi.URLParam(r, "id")
	owner := m.windowReader(r)
	if owner == "" {
		writeErr(w, http.StatusForbidden, errors.New("无法确认当前资料访问身份"))
		return
	}
	binding, err := m.st.readNoteBinding(r.Context(), project)
	if err != nil {
		storeErr(w, err)
		return
	}
	id := binding.root
	status := "unlinked"
	var view noteProjection
	if id != "" {
		view, err = m.lookupNote(r.Context(), noteLookup{ID: id, Tree: true})
		// 笔记授权与项目绑定分属两个所有者，查询期间不得持有项目事务。旧根的目录和状态都不能投给新关联。
		if current, readErr := m.st.readNoteBinding(r.Context(), project); readErr != nil || current != binding {
			writeErr(w, http.StatusConflict, errors.New("项目主笔记已变化，请重新读取"))
			return
		}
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
	if r.Context().Err() != nil || m.windowReader(r) != owner {
		writeErr(w, http.StatusConflict, errors.New("访问身份已变化，请重新核对主笔记"))
		return
	}
	if view.Children == nil {
		view.Children = []ProjectNoteNode{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": status, "note_id": id, "project_id": project, "scope": binding.windowScope(project, owner), "root": view.Root, "children": view.Children,
	})
}

// batchPullOne 按 t（batchTarget，已确认目标）核实工作区，name（string）仅用于回执。
// ctx（context.Context）控制取消。返回 batchItemResult，状态漂移、占用或命令错误均只影响当前目标。
func (m *Module) batchPullOne(ctx context.Context, t batchTarget, name string) batchItemResult {
	res := batchItemResult{PullProof: t.PullProof, ID: t.ID, Name: name, UpdatedAt: t.UpdatedAt, Outcome: "skipped"}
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
	// 不同项目可能绑定同一公共仓库。等待后仍按原批准的快照重新核对分支及变更。
	release, err := m.lockGitWorkspace(ctx, p, true)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer release()
	plan, err := m.inspectPull(ctx, p, t)
	if errors.Is(err, errBatchRevoked) {
		res.Error = errBatchRevoked.Error()
		return res
	}
	if err != nil || plan.Proof != t.PullProof {
		res.Error = errBatchChanged.Error()
		return res
	}
	var execCfg *gitExecConfig
	if plan.remote != "." && p.GitAccountID != "" {
		viaProxy := false
		if p.GitAccountID != BuiltinGitHubAccountID {
			if acct, aerr := m.st.GetGitAccount(p.GitAccountID); aerr == nil {
				viaProxy = acct.ViaProxy
			}
		}
		execCfg, err = m.prepareGitExec(ctx, plan.address, p.GitAccountID, "", viaProxy)
		if execCfg != nil {
			defer execCfg.cleanup()
		}
	}
	if err == nil {
		err = m.fastForwardPull(ctx, p, t, plan, execCfg)
	}
	// 可能已经发出抓取或合入。失去执行权后不能再启动 Git 探测，保留本轮证明供核对，不进入重试。
	if errors.Is(err, errBatchRevoked) || !m.batchAuthorized(plan.access) {
		res.Outcome, res.Error = "unconfirmed", "操作期间权限已变化，请核对原仓库的跟踪引用与实际提交"
		return res
	}
	// 快进可能先写入再因钩子或超时返回错误。仅在复查仍是原来的干净分支和提交时提供重新预览入口。
	// 回执不直接暴露远端命令输出、凭据或本机目录。结果无法确认的仓库必须由用户单独核对。
	// 普通刷新会同步项目远端资料。批量快进只登记原目录的 Git 状态，换绑或失去回执时不写入新项目视图。
	fresh := m.batchCurrent(ctx, p.ID, plan.identity, plan.remote != ".")
	if fresh == nil {
		res.Outcome, res.Error = "unconfirmed", "仓库或绑定已变化，请核对原目录的实际提交"
		return res
	}
	checked := m.batchStatus(ctx, fresh)
	if checked == nil {
		res.Outcome, res.Error = "unconfirmed", "无法读取快进后的状态，请核对本机仓库"
		return res
	}
	if errors.Is(err, errBatchChanged) {
		res.Error = "上游、提交或工作目录已变化，请刷新后重新预览"
		return res
	}
	if err == nil && (checked.Error != "" || checked.Branch != t.Branch || checked.HeadSHA != plan.To || checked.Dirty()) {
		res.Outcome = "unconfirmed"
		res.Error = "命令已结束，实际提交或工作区状态与预期不同，请单独核对"
		return res
	}
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || !t.matchesPull(p, checked) {
			res.Outcome = "unconfirmed"
			res.Error = "拉取后状态已变化或暂不可读，请打开仓库核对"
		} else {
			res.Outcome = "failed"
			res.Error = "未能快进，请核对上游连接和账号权限后重新预览"
		}
		return res
	}
	res.Outcome = "success"
	res.OK = true
	res.Message = "快进拉取已完成"
	return res
}
