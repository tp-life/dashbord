// 项目资料草稿入口只允许修改项目自有资料与弱引用。校验引用使用本地端口和版本化能力，不能代替用户创建笔记、修改账号或执行 Git。
package projects

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"dashbord/modules/projects/domain/profile"
)

// projectDraftRequest 不嵌入完整项目或通用元数据，以便严格解码直接拒绝路径、部署、归档和执行配置。
type projectDraftRequest struct {
	Scope     string        `json:"scope"`
	Operation string        `json:"operation_id"`
	Project   string        `json:"project_id"`
	Expected  *time.Time    `json:"expected_updated_at"`
	Patch     profile.Patch `json:"patch"`
}

var (
	errDraftNoteUnavailable    = errors.New("暂时无法核对笔记，请确认笔记模块可用后重试")
	errDraftNoteDenied         = errors.New("当前无权关联这篇笔记，请核对访问权限或锁定状态")
	errDraftNoteMissing        = errors.New("原笔记不可用，请重新选择要关联的笔记")
	errDraftAccountUnavailable = errors.New("暂时无法核对 Git 平台账号，请稍后重试")
	errDraftAccountMissing     = errors.New("原 Git 平台账号不可用，请重新选择账号")
)

// handleProjectDraft 接收 w（响应）和 r（当前授权请求），无返回值。只返回原提交的规范化资料和版本。
// 响应中不得携带其他资料、部署参数、本机路径、账号配置或笔记内容，账本失败也不返回底层诊断信息。
func (m *Module) handleProjectDraft(w http.ResponseWriter, r *http.Request) {
	var req projectDraftRequest
	if !m.readPlanDraft(w, r, &req, &req.Scope) {
		return
	}
	if req.Expected == nil || !validDraftTarget(req.Operation, req.Project, req.Project, req.Expected) {
		writeErr(w, http.StatusBadRequest, errors.New("项目资料草稿缺少项目、操作号或原版本"))
		return
	}
	patch, err := req.Patch.Normalize()
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	req.Patch = patch
	at, changed, err := m.submitProjectDraft(r.Context(), req)
	if changed {
		m.changed("更新了项目资料")
	}
	if err != nil {
		switch {
		case errors.Is(err, profile.ErrConflict), errors.Is(err, errDraftNoteMissing), errors.Is(err, errDraftAccountMissing):
			writeErr(w, http.StatusConflict, err)
		case errors.Is(err, errDraftNoteDenied):
			writeErr(w, http.StatusForbidden, errDraftNoteDenied)
		case errors.Is(err, errDraftNoteUnavailable), errors.Is(err, errDraftAccountUnavailable):
			writeErr(w, http.StatusServiceUnavailable, err)
		case errors.Is(err, ErrNotFound), errors.Is(err, errRecyclePending):
			storeErr(w, err)
		default:
			writeErr(w, http.StatusInternalServerError, errors.New("项目资料暂时无法确认，请稍后重试"))
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"scope": req.Scope, "operation_id": req.Operation, "project_id": req.Project,
		"updated_at": at, "patch": patch, "modified": changed})
}

// submitProjectDraft 接收 ctx（请求上下文）和 req（已校验的资料意图），返回结果版本、实际写入标记和授权或存储错误。
// 只在新建或改变引用时检查目标。不可用或悬空的原引用不妨碍改名、补领回执或解除关联。
func (m *Module) submitProjectDraft(ctx context.Context, req projectDraftRequest) (time.Time, bool, error) {
	var approved profile.Patch
	if req.Patch.NoteID != nil || req.Patch.GitAccountID != nil {
		// 先结束单行读取再调用能力，避免在 SQLite 写事务或仓储锁内等待另一个所有者的响应。
		current, err := m.st.profileSnapshot(ctx, req.Project)
		if err != nil {
			return time.Time{}, false, err
		}
		approved, err = req.Patch.Delta(current, *req.Expected)
		if err != nil {
			return time.Time{}, false, err
		}
		if err = m.checkProfileReferences(ctx, approved.NoteID, approved.GitAccountID); err != nil {
			return time.Time{}, false, err
		}
	}
	return m.st.saveProjectDraft(ctx, req, approved)
}

// checkProfileReferences 接收 ctx（请求上下文）、note 和 account（实际变化的弱引用指针），返回目标不可用或无权错误。
// 在线与草稿入口共用。解除关联、默认账号和未变化的目标不需要访问外部资源，也不能在验证时发起认证探测。
func (m *Module) checkProfileReferences(ctx context.Context, note, account *string) error {
	if note != nil && *note != "" {
		if err := m.checkDraftNote(ctx, *note); err != nil {
			return err
		}
	}
	if account != nil && *account != "" && *account != BuiltinGitHubAccountID {
		// 只读取存在标记。宿主故障时保留草稿，不能把暂时无法访问误判为账号已被移除。
		found, err := m.st.accountExists(ctx, *account)
		if err != nil {
			return errDraftAccountUnavailable
		}
		if !found {
			return errDraftAccountMissing
		}
	}
	return nil
}

// checkDraftNote 通过 ctx（请求上下文）核对 id（string，稳定标识），返回不可用、拒绝或失效错误。
// 不申请标题、子项或摘要，不创建或追加笔记，重复确认不会产生外部写入。
func (m *Module) checkDraftNote(ctx context.Context, id string) error {
	_, err := m.lookupNote(ctx, noteLookup{ID: id})
	return err
}

// changedReference 接收输入 value（可选标识）与 current（原标识），返回实际更改的值或空指针，无异常。
// 显式清空与省略不同，只有从有值变为空值时才向仓储提交解绑。
func changedReference(value *string, current string) *string {
	if value == nil {
		return nil
	}
	next := strings.TrimSpace(*value)
	if next == current {
		return nil
	}
	return &next
}
