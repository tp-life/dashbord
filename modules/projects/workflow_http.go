// 工作流接口把便携定义和本机调度分开，列表、同步和恢复只读数据，绝不隐式预检或启动任务。
package projects

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"time"

	"dashbord/modules/projects/domain/script"
	"github.com/go-chi/chi/v5"
)

// workflowRequest 只接收稳定身份、用户看到的版本、可选续办来源、各步骤的本次输入和批准。设备路径仅用于匹配已登记工作树，不直接访问。
type workflowRequest struct {
	Inputs   map[string]profileRuntime `json:"inputs,omitempty"`
	ID       string                    `json:"id"`
	Version  string                    `json:"version"`
	Previous string                    `json:"previous,omitempty"`
	Token    string                    `json:"token,omitempty"`
}

// workflowItem 将版本及当前分支投影给编辑器。已移除版本仍需保留，方便与离线变更核对及恢复。
type workflowItem struct {
	ID       string                `json:"id"`
	Heads    []string              `json:"heads"`
	Versions []workflowItemVersion `json:"versions"`
}

// workflowItemVersion 只暴露编辑器需要的便携字段，历史版本不获得执行许可。
type workflowItemVersion struct {
	ID   string           `json:"id"`
	Flow *script.Workflow `json:"flow"`
}

// workflowRunView 只用于本机历史响应。能否从中断记录续办由当前读取推导，不写入检查点、同步或备份。
type workflowRunView struct {
	workflowRecord
	ResumeBlocked bool `json:"resume_blocked,omitempty"`
}

// workflowView 接收 record（从本机读取的独立检查点）和 flow（该次执行的确切版本，可为空），返回脱敏记录，无异常。
// 必须在清除进程号之前判断是否丢失回执。旧版本已清理时不按名称推断步骤类型，启动端仍会核对原版本。
func (m *Module) workflowView(record workflowRecord, flow *script.Workflow) workflowRunView {
	view := workflowRunView{workflowRecord: record}
	// 步骤集合是映射。复制后再脱敏，避免同一次请求的其他核对误把已记录的进程号当作丢失。
	view.Steps = maps.Clone(record.Steps)
	if !record.Active && flow != nil {
		for _, step := range flow.Steps {
			row := record.Steps[step.Key]
			if step.ReadySeconds > 0 || !row.missingProcessReceipt() {
				continue
			}
			view.ResumeBlocked = true
			row.State = "unknown"
			row.Message = "未保存启动回执，命令可能已执行。请先核对本机进程和产物"
			view.Steps[step.Key] = row
		}
	}
	for key, row := range view.Steps {
		row.Input, row.Output, row.PID = "", "", 0
		// 重启和日志淘汰都会使原运行句柄失效。只在锁内查找当前句柄，不按历史进程号重新建立关联。
		m.runs.mu.Lock()
		current := m.runs.byID[row.Run]
		m.runs.mu.Unlock()
		if current == nil || current.ProjectID != row.Project {
			row.Run = ""
		}
		if record.State == "interrupted" && row.State == "checking" {
			row.State = "skipped"
			row.Message = "复核期间中断，未启动命令"
		}
		if record.State == "interrupted" && row.State == "running" {
			row.State = "unknown"
			row.Message = "宿主中断，续办时重新核对进程"
			if row.Cleanup != "" {
				row.Message = "宿主中断，请先到本机服务核对实例"
			}
		}
		view.Steps[key] = row
	}
	return view
}

// handleWorkflows 接收 w（HTTP 响应）、r（所属项目），返回工作流版本、同组候选和本机最近记录，无 Go 返回值。
// 历史查询先关闭游标再读取单项，防止单连接宿主自锁。浏览器不接收进程标识、文件摘要或变量摘要。
func (m *Module) handleWorkflows(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner := chi.URLParam(r, "id")
	if !m.st.projectVisible(owner) {
		writeErr(w, 404, ErrNotFound)
		return
	}
	versions, err := readRevisions(m.st.db, owner, "", "workflow")
	if err != nil {
		storeErr(w, err)
		return
	}
	items := []workflowItem{}
	// 版本摘要已包含项目与流程标识。复用本轮查询的定义，避免每条历史再读库或套用新版步骤。
	definitions := make(map[string]*script.Workflow, len(versions))
	for len(versions) > 0 {
		n := 1
		for n < len(versions) && versions[n].WorkflowID == versions[0].WorkflowID {
			n++
		}
		item := workflowItem{ID: versions[0].WorkflowID, Heads: script.Heads(versions[:n])}
		for _, v := range versions[:n] {
			version := v.ID()
			definitions[version] = v.Flow
			item.Versions = append(item.Versions, workflowItemVersion{version, v.Flow})
		}
		items = append(items, item)
		versions = versions[n:]
	}
	choices, err := m.st.workflowChoices(owner)
	if err != nil {
		storeErr(w, err)
		return
	}
	rows, err := m.st.db.Query("SELECT id FROM projects_workflow_runs WHERE project_id=? ORDER BY updated_at DESC,id LIMIT 20", owner)
	if err != nil {
		storeErr(w, err)
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			storeErr(w, err)
			return
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		storeErr(w, err)
		return
	}
	rows.Close()
	runs := []workflowRunView{}
	for _, id := range ids {
		result, err := m.workflowHistory(owner, id)
		if err != nil {
			storeErr(w, err)
			return
		}
		runs = append(runs, m.workflowView(result, definitions[result.Version]))
	}
	writeJSON(w, 200, map[string]any{"items": items, "choices": choices, "runs": runs})
}

// handleSaveWorkflow 接收 w（响应）、r（父版本与流程草稿），无返回值。新建或更新时检查依赖和成员，移除失效配置不要求引用仍可解析。
func (m *Module) handleSaveWorkflow(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID      string           `json:"id"`
		Parents []string         `json:"parents"`
		Flow    *script.Workflow `json:"flow"`
		Remove  bool             `json:"remove"`
	}
	if !decode(w, r, &in) {
		return
	}
	v := script.Revision{ProjectID: chi.URLParam(r, "id"), WorkflowID: in.ID, Parents: in.Parents, Flow: in.Flow}
	if !m.st.projectVisible(v.ProjectID) {
		writeErr(w, 404, ErrNotFound)
		return
	}
	if in.ID == "" || in.Remove != (in.Flow == nil) {
		writeErr(w, 400, errors.New("请指定工作流和保存或移除操作"))
		return
	}
	if err := v.Validate(); err != nil {
		writeErr(w, 400, err)
		return
	}
	if in.Flow != nil {
		if _, _, err := m.st.resolveWorkflow(v.ProjectID, *in.Flow); err != nil {
			writeErr(w, 409, err)
			return
		}
	}
	if err := m.st.saveRunProfile(v); err != nil {
		writeErr(w, 409, err)
		return
	}
	m.changed("项目工作流已更新")
	writeJSON(w, 200, map[string]string{"version": v.ID()})
}

// handleLaunchWorkflow 接收 w（响应）及 r（预检或一次性启动请求），无返回值。
// 限时核对声明文件，提交失败不自动重发；已启动的调度独立于页面连接，关闭窗口不会终止任务。
func (m *Module) handleLaunchWorkflow(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var req workflowRequest
	if !decode(w, r, &req) {
		return
	}
	if req.Token != "" {
		// 预检可能因临时文件缺失提前返回。确认失败也要销毁票据，不能等文件恢复后重放原请求。
		defer func() {
			m.workflows.mu.Lock()
			delete(m.workflows.tickets, req.Token)
			m.workflows.mu.Unlock()
		}()
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	owner := chi.URLParam(r, "id")
	plan, err := m.prepareWorkflow(ctx, owner, req)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	if ctx.Err() != nil {
		writeErr(w, 408, errors.New("预检超时，请重新核对"))
		return
	}
	// 文件和服务逐个核对可能耗时。若宿主已撤回命令权限，不签发预览，也不消费旧批准启动作业。
	if !m.scriptAccessAllowed() {
		writeErr(w, http.StatusForbidden, errors.New("命令执行权限已撤回，请重新核对"))
		return
	}
	token, err := m.workflows.authorize(plan, req.Token)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	if req.Token == "" {
		plan.Token = token
		// 差异只供人核对，附加在批准计算之后，不进入下一轮执行的确定性输入。
		plan.Differences = m.workflows.differences(plan)
		writeJSON(w, 200, map[string]any{"preview": plan.workflowPreview})
		return
	}
	id, err := m.startWorkflow(plan)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	writeJSON(w, 202, map[string]string{"run": id})
}

// handleCancelWorkflow 接收 w（响应）、r（项目和运行标识），无返回值。只向内存中归属一致的作业提交取消。
// 已结束或重启后的作业不得按历史 PID 操作，调用方需刷新并检查剩余步骤。
func (m *Module) handleCancelWorkflow(w http.ResponseWriter, r *http.Request) {
	// 取消只关闭本次作业上下文，不在锁内等待进程或服务退出。进入收尾后不再受理，以免对已交回的实例作出停止承诺。
	m.workflows.mu.Lock()
	job, ok := m.workflows.jobs[chi.URLParam(r, "run")]
	accepted := ok && job.owner == chi.URLParam(r, "id") && !job.finishing
	if accepted {
		job.cancel()
	}
	m.workflows.mu.Unlock()
	if !accepted {
		writeErr(w, 409, errors.New("运行已结束、正在收尾或不属于当前项目"))
		return
	}
	writeJSON(w, 202, map[string]bool{"requested": true})
}

// workflowEvidence 是从历史检查点提取的只读摘要。步骤只保留状态计数，不暴露跨项目命令、输入、输出、进程号或日志。
type workflowEvidence struct {
	Name   string         `json:"name"`
	State  string         `json:"state"`
	At     time.Time      `json:"at"`
	Totals map[string]int `json:"totals"`
}

// handleWorkflowEvidence 接收 w（响应流）、r（含项目与运行标识的请求），无返回值。
// 复用检查点的归属与进程存活核对。单条只读后再检查项目可见性，不跨数据库和进程索引持锁，失败统一返回不可用。
func (m *Module) handleWorkflowEvidence(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	owner, run := chi.URLParam(r, "id"), chi.URLParam(r, "run")
	item, err := m.workflowHistory(owner, run)
	if err != nil || !m.st.projectVisible(owner) {
		writeErr(w, http.StatusNotFound, ErrNotFound)
		return
	}
	out := workflowEvidence{Name: item.Name, State: item.State, At: item.At, Totals: map[string]int{}}
	for _, step := range item.Steps {
		out.Totals[step.State]++
	}
	writeJSON(w, http.StatusOK, out)
}
