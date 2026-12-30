// 架构决策只引用已关联主笔记的本项目任务。创建时校验选中版本，笔记复核时按相同范围重新解析。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

const decisionTasksV1 = "projects.decision_tasks.v1"

// decisionPick 是用户在本项目时间线看到的任务身份和版本，不接收标题、编号或其他项目的路由。
type decisionPick struct {
	ID string    `json:"id"`
	At time.Time `json:"at"`
}

// decisionScope 用主笔记与项目双向限定允许解析的标识，不能用它列举目录下的其他项目或任务。
type decisionScope struct {
	Project string   `json:"project"`
	Parent  string   `json:"parent_id"`
	IDs     []string `json:"ids"`
}

// decisionTask 是一次只读投影，任务详情、描述、人员与交付信息不跨模块传递。
type decisionTask struct {
	ID     string    `json:"id"`
	Number int       `json:"number"`
	Title  string    `json:"title"`
	At     time.Time `json:"at"`
}

// decisionTasks 接收 ctx（请求上下文）与 scope（项目、主笔记和有序任务标识），返回同序摘要或统一拒绝错误。
// 先限制数量，再在同一只读快照中核对每项的项目归属和目录绑定。无需写锁，任一失效不返回部分标题。
func (s *Store) decisionTasks(ctx context.Context, scope decisionScope) ([]decisionTask, error) {
	if scope.Parent == "" || len(scope.IDs) == 0 || len(scope.IDs) > 12 {
		return nil, broker.ErrCapabilityDenied
	}
	project, err := uuid.Parse(scope.Project)
	if err != nil || project == uuid.Nil || project.String() != scope.Project {
		return nil, broker.ErrCapabilityDenied
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	seen := map[string]bool{}
	tasks := make([]decisionTask, 0, len(scope.IDs))
	for _, id := range scope.IDs {
		key, err := uuid.Parse(id)
		if err != nil || key == uuid.Nil || key.String() != id || seen[id] {
			return nil, broker.ErrCapabilityDenied
		}
		seen[id] = true
		item := decisionTask{ID: id}
		err = tx.QueryRowContext(ctx, `SELECT t.number,t.title,t.updated_at FROM projects_live_tasks t
   JOIN projects_live_items p ON p.id=t.project_id WHERE t.id=? AND p.id=? AND p.note_id=?`, id, scope.Project, scope.Parent).Scan(&item.Number, &item.Title, &item.At)
		if err != nil || item.At.IsZero() {
			return nil, broker.ErrCapabilityDenied
		}
		tasks = append(tasks, item)
	}
	return tasks, ctx.Err()
}

// readDecisionTasks 接收 ctx（宿主上下文）、caller（可信调用身份）和 arg（本地 JSON），返回标题摘要字节或授权错误。
// 仅内置笔记可发起，禁止插件、远端接口或模型工具用任务标识直接反查项目内容。
func (m *Module) readDecisionTasks(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	raw, ok := arg.(json.RawMessage)
	var scope decisionScope
	if !caller.Internal || caller.Kind != module.KindBuiltin || caller.ID != "notes" || !ok || len(raw) > 4096 || !decodeProjectMessage(raw, &scope) {
		return nil, broker.ErrCapabilityDenied
	}
	rows, err := m.st.decisionTasks(ctx, scope)
	if err != nil {
		return nil, broker.ErrCapabilityDenied
	}
	return json.Marshal(rows)
}

// decisionIDs 接收 ctx（请求上下文）、project、parent（两个稳定标识）及 picks（带时间的人工选择）。
// 返回可写入普通草稿的标识，选择过期则拒绝全部。跨模块只发送标识，版本仅用于本次创建前校验。
func (s *Store) decisionIDs(ctx context.Context, project, parent string, picks []decisionPick) ([]string, error) {
	if len(picks) == 0 || len(picks) > 12 {
		return nil, broker.ErrCapabilityDenied
	}
	scope := decisionScope{Project: project, Parent: parent}
	for _, pick := range picks {
		scope.IDs = append(scope.IDs, pick.ID)
	}
	tasks, err := s.decisionTasks(ctx, scope)
	if err != nil {
		return nil, err
	}
	for i, row := range tasks {
		if !row.At.Equal(picks[i].At) {
			return nil, broker.ErrCapabilityDenied
		}
	}
	return scope.IDs, nil
}
