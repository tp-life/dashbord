// 研发概览按需核对这台设备上最后打开的项目与计划项。访问顺序留在浏览器，服务端不保存流水。
package projects

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"
)

var errResumeTarget = errors.New("项目或计划位置无效")

// resumeTarget 只接收稳定项目标识与可选计划引用。客户端传入的页签、命令、分支和路径不能作为执行请求。
type resumeTarget struct {
	ProjectID string `json:"project_id"`
	Ref       string `json:"ref"`
}

// resumeSummary 仅包含本次允许展示的定位信息。引用失效时不返回标题或原标识，运行统计缺席时明确返回空值。
type resumeSummary struct {
	ProjectID string         `json:"project_id"`
	Ref       string         `json:"ref,omitempty"`
	Title     string         `json:"title,omitempty"`
	Number    int            `json:"number,omitempty"`
	Done      bool           `json:"done"`
	Services  *serviceCounts `json:"services"`
}

// resumePosition 接收 ctx（请求上下文）和 target（项目及计划引用），返回当前可见的位置或格式、查询错误。
// 单条只读语句覆盖归档、回收和所属关系，不需事务或锁。按主键读取，不展开任务描述、命令、提交或部署配置。
func (s *Store) resumePosition(ctx context.Context, target resumeTarget) (resumeSummary, error) {
	var out resumeSummary
	kind, id, hasKind := strings.Cut(target.Ref, ":")
	if target.ProjectID == "" || len(target.ProjectID) > 128 || strings.TrimSpace(target.ProjectID) != target.ProjectID ||
		(target.Ref != "" && (!hasKind || (kind != "task" && kind != "milestone") || id == "" ||
			len(id) > 128 || strings.Contains(id, ":") || strings.TrimSpace(id) != id)) {
		return out, errResumeTarget
	}
	// 只允许同一项目下的活动记录。即使任务和里程碑恰好同号，也不会从错误类型命中。
	// 项目还在而引用已失效时保留项目入口，不能用同名计划或可重用的任务编号替代。
	var found bool
	err := s.db.QueryRowContext(ctx, `SELECT p.id, coalesce(t.title,m.title,''), coalesce(t.number,0),
		coalesce(t.status='done',m.done,0), (t.id IS NOT NULL OR m.id IS NOT NULL)
		FROM projects_live_items p
		LEFT JOIN projects_live_tasks t ON ?='task' AND t.id=? AND t.project_id=p.id
		LEFT JOIN projects_live_milestones m ON ?='milestone' AND m.id=? AND m.project_id=p.id
		WHERE p.id=? AND p.archived=0`, kind, id, kind, id, target.ProjectID).
		Scan(&out.ProjectID, &out.Title, &out.Number, &out.Done, &found)
	if errors.Is(err, sql.ErrNoRows) {
		return resumeSummary{}, ErrNotFound
	}
	if err != nil {
		return resumeSummary{}, err
	}
	if found {
		out.Ref = target.Ref
	}
	return out, nil
}

// handleResume 接收 w（HTTP 响应）和 r（鉴权请求），无返回值。请求无持久化副作用，错误不回显底层数据。
// 只为用户最后访问的一个项目查询运行统计。释放单连接后才调用可选能力，超时不重试，不影响其他概览内容。
func (m *Module) handleResume(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	var target resumeTarget
	if !decode(w, r, &target) {
		return
	}
	out, err := m.st.resumePosition(r.Context(), target)
	if errors.Is(err, ErrNotFound) || errors.Is(err, errResumeTarget) {
		storeErr(w, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, errors.New("暂时无法核对上次查看的位置"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	out.Services = m.serviceSummary(ctx, out.ProjectID)
	writeJSON(w, http.StatusOK, out)
}
