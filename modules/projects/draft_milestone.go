// 里程碑草稿与任务草稿共享当前宿主的身份校验，依赖只使用同一项目中明确登记的新建操作号。
package projects

import (
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
)

// milestoneDraftRequest 仅接收里程碑表单和编辑时看到的版本。排序、回收批次和已提醒时间不接受浏览器写入。
type milestoneDraftRequest struct {
	Scope     string     `json:"scope"`
	Operation string     `json:"operation_id"`
	Project   string     `json:"project_id"`
	Target    string     `json:"milestone_id"`
	Expected  *time.Time `json:"expected_updated_at"`
	Input     struct {
		Title         string     `json:"title"`
		Description   string     `json:"description"`
		DueAt         *time.Time `json:"due_at"`
		Weight        *int       `json:"weight,omitempty"`
		Done          bool       `json:"done"`
		RemindMinutes int        `json:"remind_minutes"`
	} `json:"input"`
}

// draftMilestoneID 通过 project（原项目标识）和 operation（新建操作 UUID）计算稳定身份，返回标识或格式错误。
// 任务依赖与里程碑保存共用这一映射。与新建任务分开命名，即使操作号相同也不能改绑到另一个项目。
func draftMilestoneID(project, operation string) (string, error) {
	op, err := uuid.Parse(operation)
	if err != nil || op == uuid.Nil {
		return "", errors.New("里程碑操作标识无效")
	}
	return uuid.NewSHA1(op, []byte("projects.milestone.v1/"+project)).String(), nil
}

// handleMilestoneDraft 接收 w（响应）和 r（已鉴权的手动提交请求），无返回值。
// 复用持久化层的版本检查和幂等创建，只有真实写入发布一次计划刷新，失败时不得让客户端误清草稿。
func (m *Module) handleMilestoneDraft(w http.ResponseWriter, r *http.Request) {
	var req milestoneDraftRequest
	if !m.readPlanDraft(w, r, &req, &req.Scope) {
		return
	}
	if !validDraftTarget(req.Operation, req.Project, req.Target, req.Expected) {
		writeErr(w, 400, errors.New("里程碑草稿缺少有效操作号、项目或原版本"))
		return
	}
	in := req.Input
	ms := Milestone{ProjectID: req.Project, Title: in.Title, Description: in.Description, DueAt: in.DueAt, Done: in.Done, Weight: in.Weight, RemindMinutes: in.RemindMinutes}
	id := req.Target
	if req.Expected != nil {
		ms.UpdatedAt = *req.Expected
	} else {
		var err error
		id, err = draftMilestoneID(req.Project, req.Operation)
		if err != nil {
			storeErr(w, err)
			return
		}
	}
	saved, changed, err := m.st.saveMilestone(id, ms, req.Target == "", true)
	if err != nil {
		storeErr(w, err)
		return
	}
	if changed {
		m.planChanged("保存里程碑：" + saved.Title)
	}
	writeJSON(w, 200, map[string]any{"scope": req.Scope, "operation_id": req.Operation, "milestone": saved})
}

// resolveDraftMilestone 接收 project（任务归属）、id（已有里程碑）和 operation（待确认里程碑的新建操作号）。
// 返回可以写入任务的真实稳定标识或依赖错误。只做一次本机可见性预检，实际任务事务仍复核归属和回收状态。
func (s *Store) resolveDraftMilestone(project, id, operation string) (string, error) {
	if operation == "" {
		return id, nil
	}
	if id != "" {
		return "", errors.New("里程碑不能同时指定记录和待确认草稿")
	}
	resolved, err := draftMilestoneID(project, operation)
	if err != nil {
		return "", err
	}
	// 业务行已经提交但登记失败时不能放行子任务。按同一个视图快照同时确认项目、可见性和本机登记状态。
	var ready bool
	if err = s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM projects_live_milestones
 WHERE id=? AND project_id=? AND recycle_pending_at IS NULL)`, resolved, project).Scan(&ready); err != nil {
		return "", err
	}
	if !ready {
		return "", errDraftDependency
	}
	return resolved, nil
}

var errDraftDependency = errors.New("依赖的里程碑尚未确认或已经移除，请先核对原项目的里程碑")
