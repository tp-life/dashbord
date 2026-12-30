// 任务草稿只接受新建或带原版本的编辑。协议没有通用 URL、HTTP 方法或执行动作，不能用于补跑脚本、发布或删除。
package projects

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"dashbord/modules/projects/domain/board"
	"github.com/google/uuid"
)

// draftTaskInput 只接收任务表单的可编辑字段。关联通过项目内稳定标识核对，不允许携带运行态或回收字段。
type draftTaskInput struct {
	// 缺省沿用旧归属，显式空串解除，避免旧表单覆盖另一端分配。
	EndReason         string                `json:"end_reason,omitempty"`
	IterationChoice   *string               `json:"iteration_id,omitempty"`
	DevelopmentEdit   []string              `json:"development_edit"`
	DependencyEdit    *board.DependencyEdit `json:"dependency_edit,omitempty"`
	Work              *board.Work           `json:"work,omitempty"`
	ConfirmUnfinished []board.Pending       `json:"confirm_unfinished,omitempty"`
	TaskType          board.TaskType        `json:"task_type"`
	Title             string                `json:"title"`
	Description       string                `json:"description"`
	Status            string                `json:"status"`
	Priority          int                   `json:"priority"`
	MilestoneID       string                `json:"milestone_id"`
	DueAt             *time.Time            `json:"due_at"`
	AllDay            bool                  `json:"all_day"`
	RemindMinutes     int                   `json:"remind_minutes"`
}

// taskDraftRequest 的新建意图以操作号和项目共同确定任务标识。编辑必须同时提供旧任务标识和首次读取的版本。
type taskDraftRequest struct {
	Scope              string         `json:"scope"`
	Operation          string         `json:"operation_id"`
	Project            string         `json:"project_id"`
	Target             string         `json:"task_id"`
	MilestoneOperation string         `json:"milestone_operation_id,omitempty"`
	Expected           *time.Time     `json:"expected_updated_at"`
	Input              draftTaskInput `json:"input"`
}

// readPlanDraft 读取 r（已授权请求）到 dst（特定草稿指针），并按 scope（该结构的范围字段地址）核对当前用户。
// 通过时返回 true，身份或格式失败直接写入 w 并返回 false。拒绝未定义字段和尾随内容，不能附带任意执行指令。
func (m *Module) readPlanDraft(w http.ResponseWriter, r *http.Request, dst any, scope *string) bool {
	current, ok := m.requestDraftScope(w, r)
	if !ok {
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
		writeErr(w, 400, errors.New("计划草稿格式无效"))
		return false
	}
	if *scope != current.ID {
		writeErr(w, 409, errors.New("当前工作区与草稿不符，请返回原工作区"))
		return false
	}
	return true
}

// validDraftTarget 接收操作号、项目、目标标识和可选时间版本，返回是否为完整新建或编辑意图，无错误。
// 不能让编辑在缺少目标标识后退化成独立新建，原版本也不允许使用零时间。
func validDraftTarget(operation, project, target string, expected *time.Time) bool {
	op, err := uuid.Parse(operation)
	return err == nil && op != uuid.Nil && strings.TrimSpace(project) != "" &&
		((target == "" && expected == nil) || (strings.TrimSpace(target) != "" && expected != nil && !expected.IsZero()))
}

// handleTaskDraft 接收 w（响应写入器）和 r（草稿请求），无返回值。范围失效或版本冲突返回 409。
// 只在真实变更后刷新，重复确认不会重新分配编号、更新完成时间或写入同步队列。
func (m *Module) handleTaskDraft(w http.ResponseWriter, r *http.Request) {
	var req taskDraftRequest
	if !m.readPlanDraft(w, r, &req, &req.Scope) {
		return
	}
	if !validDraftTarget(req.Operation, req.Project, req.Target, req.Expected) {
		writeErr(w, 400, errors.New("任务草稿缺少有效操作号、项目或原任务版本"))
		return
	}
	saved, changed, err := m.st.saveTaskDraft(req)
	if err != nil {
		storeErr(w, err)
		return
	}
	if changed {
		m.planChanged(fmt.Sprintf("保存任务 #%d", saved.Number))
	}
	writeJSON(w, 200, map[string]any{"scope": req.Scope, "operation_id": req.Operation, "task": saved})
}

// saveTaskDraft 以 req（通过身份和信封校验的任务草稿）执行一次写入，返回任务、是否写入或版本、登记错误。
// 编辑仅在当前值完全符合原请求时允许补发回执。真正的修改仍由仓储在事务内重新核对原版本和归属。
func (s *Store) saveTaskDraft(req taskDraftRequest) (*Task, bool, error) {
	in := req.Input
	milestone, resolveErr := s.resolveDraftMilestone(req.Project, in.MilestoneID, req.MilestoneOperation)
	if resolveErr != nil {
		return nil, false, resolveErr
	}
	t := Task{DevelopmentEdit: in.DevelopmentEdit, EndReason: in.EndReason, IterationChoice: in.IterationChoice, DependencyEdit: in.DependencyEdit, Work: in.Work, ConfirmUnfinished: in.ConfirmUnfinished, ProjectID: req.Project, TaskType: in.TaskType, Title: in.Title, Description: in.Description, Status: in.Status, Priority: in.Priority,
		MilestoneID: milestone, DueAt: in.DueAt, AllDay: in.AllDay, RemindMinutes: in.RemindMinutes}
	var saved *Task
	var changed bool
	var err error
	if req.Target == "" {
		saved, changed, err = s.createTaskOnce(t, req.Operation)
	} else {
		prior, readErr := s.taskRow(req.Target)
		if readErr != nil {
			return nil, false, readErr
		}
		if prior.ProjectID != req.Project {
			return nil, false, errTaskConflict
		}
		// 离线期间他端可能已取消。完成与取消共享兼容状态，不能误把不同决定识别成上次成功的提交。
		if prior.Status == TaskDone && t.Status == TaskDone && prior.EndReason != t.EndReason {
			return nil, false, errTaskConflict
		}
		if err = s.validateTask(&t, prior); err != nil {
			return nil, false, err
		}
		if sameTaskInput(*prior, t) {
			saved = prior
		} else {
			saved, err = s.updateTask(req.Target, t, req.Expected)
			changed = err == nil
		}
	}
	if err != nil {
		return nil, false, err
	}
	// 上次可能已经提交任务但尚未登记出站。补发成功回执之前补齐未完成的登记，禁止仅按正文相同清除浏览器草稿。
	if !changed {
		if err = s.recoverPendingChanges(saved.ID); err != nil {
			return nil, false, errors.New("任务已写入，等待同步登记，请稍后重试")
		}
	}
	return saved, changed, nil
}

// sameTaskInput 接收 a、b（两个已规范化的任务），返回可编辑内容是否完全相同，无错误。
// 不以本机编号、时间戳或关联提交判断用户输入，两次相同意图可安全复用已经生成的回执。
func sameTaskInput(a, b Task) bool {
	return a.details().Same(b.details()) && a.ProjectID == b.ProjectID && a.Title == b.Title && a.Description == b.Description && a.TaskType == b.TaskType && a.Status == b.Status && a.EndReason == b.EndReason && a.Priority == b.Priority && a.MilestoneID == b.MilestoneID && sameTime(a.DueAt, b.DueAt) && a.AllDay == b.AllDay && a.RemindMinutes == b.RemindMinutes
}
