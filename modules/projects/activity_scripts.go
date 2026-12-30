// 脚本检索只投影本机控制台仍保留的运行，不访问脚本定义、工作树、日志文件或平台。宿主按控制台能力限制专用入口。
package projects

import (
	"context"
	"database/sql"
	"net/http"
	"strings"

	"dashbord/modules/projects/domain/script"
)

// handleScriptActivity 接收 w（响应）和 r（受项目脚本能力保护的请求），无返回值。非法来源与权限错误由统一分页入口处理。
func (m *Module) handleScriptActivity(w http.ResponseWriter, r *http.Request) {
	m.serveActivity(w, r, true)
}

// scriptActivityOwner 是本次查询使用的可见项目和本机目录。绑定仅供后端对比，不能进入分页游标。
type scriptActivityOwner struct {
	name, binding string
}

// scriptActivityOwners 接收 ctx（限时上下文）、id（入口项目）及 scope（检索范围），返回当前可见的绑定或读取错误。
// 同一只读事务判断组成员和目录，不加写锁。必须先释放数据库资源再等待运行索引，避免与启动、回收操作形成锁顺序依赖。
func (s *Store) scriptActivityOwners(ctx context.Context, id, scope string) (map[string]scriptActivityOwner, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	filter, arg, err := activityFilter(tx, id, scope)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT p.id,p.name,p.local_dir FROM projects_live_items p WHERE p.local_dir<>'' AND `+filter, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	owners := map[string]scriptActivityOwner{}
	for rows.Next() {
		var project string
		var row scriptActivityOwner
		if err := rows.Scan(&project, &row.name, &row.binding); err != nil {
			return nil, err
		}
		owners[project] = row
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return owners, tx.Commit()
}

// scriptActivity 接收 ctx（限时上下文）、id（起点项目）和 req（单来源检索），返回已授权的至多一页及一条探测项。
// 只在索引锁内复制不可变指针。进程结束和输出写入都需要单次运行锁，不得在索引锁内做文字过滤或数据库读取。
func (m *Module) scriptActivity(ctx context.Context, id string, req activityRequest) ([]activityItem, error) {
	pos, err := req.position(id)
	if err != nil {
		return nil, err
	}
	owners, err := m.st.scriptActivityOwners(ctx, id, req.Scope)
	if err != nil {
		return nil, err
	}
	var runs []*ScriptRun
	m.runs.mu.Lock()
	for project, owner := range owners {
		for _, run := range m.runs.list[project] {
			if run != nil && run.ProjectID == project && run.binding == owner.binding && !run.Workflow && run.WorkflowOwner == "" && run.ID != "" && m.runs.byID[run.ID] == run {
				runs = append(runs, run)
			}
		}
	}
	m.runs.mu.Unlock()
	query := strings.ToLower(req.Query)
	out := make([]activityItem, 0, activityPageSize+2)
	for _, run := range runs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// 只复制展示所需状态。标题、检索与排序使用同一版，进程结束不会同时生成一条开始和一条完成记录。
		run.mu.Lock()
		fact := script.RunActivity{Name: run.Name, Status: run.Status, LocalCI: run.LocalCI, Started: run.StartedAt, Finished: run.FinishedAt, TimedOut: run.TimedOut}
		run.mu.Unlock()
		title, at, ok := fact.Summary()
		if !ok || req.From != nil && at.Before(*req.From) || req.To != nil && !at.Before(*req.To) || query != "" && !strings.Contains(strings.ToLower(title), query) {
			continue
		}
		item := activityItem{ID: run.ID, Project: run.ProjectID, Name: owners[run.ProjectID].name, Title: title, At: &at}
		out = insertTimedActivity(out, pos, item)
	}
	if len(out) == 0 {
		return out, nil
	}
	// 内存与 SQLite 无共同事务。返回前再检查这页涉及的所有项目和运行，范围变化或记录淘汰后要求重新读取，不能返回旧摘要。
	current, err := m.st.scriptActivityOwners(ctx, id, req.Scope)
	if err != nil {
		return nil, err
	}
	m.runs.mu.Lock()
	defer m.runs.mu.Unlock()
	for _, item := range out {
		run := m.runs.byID[item.ID]
		if current[item.Project] != owners[item.Project] || run == nil || run.ProjectID != item.Project || run.binding != current[item.Project].binding {
			return nil, ErrNotFound
		}
	}
	return out, nil
}
