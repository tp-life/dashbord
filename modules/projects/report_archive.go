// 归档资源只在本机按需核对。设备计数和读取时间都是可再生的运行态，不写项目、同步队列或备份。
package projects

import (
	"context"
	"errors"
	"net/http"
	"time"

	"dashbord/modules/projects/domain/report"
	"github.com/go-chi/chi/v5"
)

// archiveObservation 表示读取本机事实的时间，不代表服务最近一次探活或运行开始的时间。
// 按各自的路由只返回一个来源。未授权或获取失败时不能用零值替代该来源。
type archiveObservation struct {
	Project  string                 `json:"project"`
	Observed time.Time              `json:"observed"`
	Commands *report.ActiveCommands `json:"commands,omitempty"`
	Services *serviceCounts         `json:"services,omitempty"`
}

// archiveBinding 接收 ctx（context.Context，读取时限）、r（*http.Request，归档核对请求）、
// access（platformWindow，初始身份与周期）及 project（string，当前项目）。返回本机目录或访问失效错误。
// 单条只读语句同时取项目版本与目录，不加写锁。归档后仍可能有运行中的服务，不能排除已归档项目。
// 每次采样前后独立核对，避免跨服务调用持有数据库事务。版本只约束原窗口，权限仍由各自路由检查。
func (m *Module) archiveBinding(ctx context.Context, r *http.Request, access platformWindow, project string) (string, error) {
	versions := r.Header.Values("X-Project-Archive")
	if len(versions) != 1 || len(versions[0]) != 64 {
		return "", ErrNotFound
	}
	var binding string
	var updated time.Time
	err := m.st.db.QueryRowContext(ctx, "SELECT local_dir,updated_at FROM projects_live_items WHERE id=?", project).Scan(&binding, &updated)
	if err != nil || versions[0] != access.reportVersion(project, "archive", updated.UTC().Format(time.RFC3339Nano)) ||
		!access.current(m, r) || ctx.Err() != nil {
		return "", ErrNotFound
	}
	return binding, nil
}

// archiveActive 接收 ctx（context.Context，限时上下文）、project 和 binding（string，项目及原目录），返回命令统计或范围失效错误。
// 没有项目目录时无法确定本机进程归属，不能给出零运行的结论。读索引和数据库互不持锁等待。
func (m *Module) archiveActive(ctx context.Context, project, binding string) (report.ActiveCommands, error) {
	var workflows int
	if binding == "" {
		return report.ActiveCommands{}, ErrNotFound
	}
	// 只访问所属项目的运行索引。一个运行在多个入口可见时只计一次，淘汰或重绑前的对象不能混进结果。
	runs := map[string]*ScriptRun{}
	m.runs.mu.Lock()
	for _, run := range m.runs.list[project] {
		if run != nil && run.ID != "" && run.ProjectID == project && run.binding == binding && m.runs.byID[run.ID] == run {
			runs[run.ID] = run
		}
	}
	m.runs.mu.Unlock()
	facts := make([]report.CommandFact, 0, len(runs))
	for _, run := range runs {
		if err := ctx.Err(); err != nil {
			return report.ActiveCommands{}, err
		}
		// 运行结束时多个字段一起变化。持有单次运行锁提取最小事实，命令、参数与目录不进入领域快照。
		run.mu.Lock()
		fact := report.CommandFact{Status: run.Status, Started: !run.StartedAt.IsZero(), Finished: run.FinishedAt != nil, TimedOut: run.TimedOut,
			Step: run.Workflow || run.WorkflowOwner != "", OwnWorkflow: run.WorkflowOwner == project, Check: run.LocalCI != ""}
		run.mu.Unlock()
		facts = append(facts, fact)
	}
	// 只读当前调度器，历史检查点可能在进程退出后仍显示运行中。等待下一步骤的工作流也需纳入核对。
	m.workflows.mu.Lock()
	for _, job := range m.workflows.jobs {
		if job.owner == project {
			workflows++
		}
	}
	m.workflows.mu.Unlock()
	return report.CountActive(facts, workflows)
}

// handleArchiveActive 接收 w（响应）和 r（受脚本权限保护的只读请求），无返回值。
// 取样失败返回统一错误，不允许从错误正文还原失效的本机路径或进程。
func (m *Module) handleArchiveActive(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	access := m.platformWindow(r)
	id := chi.URLParam(r, "id")
	before, err := m.archiveBinding(ctx, r, access, id)
	if err == nil {
		counts, sampleErr := m.archiveActive(ctx, id, before)
		after, err := m.archiveBinding(ctx, r, access, id)
		if sampleErr == nil && err == nil && before == after {
			writeJSON(w, http.StatusOK, archiveObservation{Project: id, Observed: time.Now().UTC(), Commands: &counts})
			return
		}
	}
	writeErr(w, http.StatusConflict, errors.New("请核对本机项目绑定和运行状态并重新生成报告"))
}

// handleArchiveServices 接收 w（响应）和 r（受本机服务权限保护的只读请求），无返回值。
// 项目未绑定目录也可能关联服务。调用能力前后核对项目可见性，期间不持有数据库事务，不启动探活或重试。
func (m *Module) handleArchiveServices(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	access := m.platformWindow(r)
	id := chi.URLParam(r, "id")
	before, err := m.archiveBinding(ctx, r, access, id)
	if err == nil {
		counts := m.serviceSummary(ctx, id)
		after, err := m.archiveBinding(ctx, r, access, id)
		if counts != nil && err == nil && before == after && ctx.Err() == nil {
			writeJSON(w, http.StatusOK, archiveObservation{Project: id, Observed: time.Now().UTC(), Services: counts})
			return
		}
	}
	writeErr(w, http.StatusConflict, errors.New("无法核实关联服务，请检查项目范围和本机服务权限"))
}
