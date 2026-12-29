// 部署配置的受权 HTTP 协议由项目模块提供。宿主认证及项目开关同时作用于 v1 和旧客户端的兼容地址。
package projects

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
)

var errDeploymentChanged = errors.New("项目已变化，请刷新后重新编辑部署配置")

// deploymentForm 接收 p（*Project，已读取的非空项目），返回编辑表单，无异常。
// 编辑端比发布执行器多读简介和版本，仍不暴露仓库状态、账号、标签、笔记或外部链接。
func deploymentForm(p *Project) map[string]any {
	fields := deploymentFields(p)
	fields["description"] = p.Description
	fields["created_at"] = p.CreatedAt
	fields["updated_at"] = p.UpdatedAt
	return fields
}

// handleListProjects 接收旧版列表请求 r（*http.Request），向 w（http.ResponseWriter）返回历史项目格式。
// 无返回值，读取失败返回 500。
func (m *Module) handleListProjects(w http.ResponseWriter, r *http.Request) { m.listServices(w, false) }

// handleDeploymentList 处理 v1 列表请求 r（*http.Request），向 w（http.ResponseWriter）返回配置，失败写入 500，无返回值。
func (m *Module) handleDeploymentList(w http.ResponseWriter, r *http.Request) {
	m.listServices(w, true)
}

// listServices 依据 v1（bool）选择响应格式，写入 w（http.ResponseWriter），无返回值。存储错误映射到 500。
func (m *Module) listServices(w http.ResponseWriter, v1 bool) {
	list, err := m.st.ListDeployProjects()
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if !v1 {
		writeJSON(w, 200, list)
		return
	}
	out := make([]map[string]any, 0, len(list))
	for i := range list {
		out = append(out, deploymentForm(&list[i]))
	}
	writeJSON(w, 200, out)
}

// handleCreateProject 接收旧请求 r（*http.Request），向 w（http.ResponseWriter）返回完整项目或错误，无返回值。
func (m *Module) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	m.saveService(w, r, false, true)
}

// handleUpdateProject 接收旧请求 r（*http.Request），仅允许带版本的名称与描述补丁。向 w 返回项目或升级提示，无返回值。
func (m *Module) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	m.saveService(w, r, false, false)
}

// handleDeploymentCreate 接收新建请求 r（*http.Request），向 w（http.ResponseWriter）返回配置或错误，无返回值。
func (m *Module) handleDeploymentCreate(w http.ResponseWriter, r *http.Request) {
	m.saveService(w, r, true, true)
}

// handleDeploymentUpdate 接收版本化编辑请求 r（*http.Request），向 w（http.ResponseWriter）写入结果或版本错误，无返回值。
func (m *Module) handleDeploymentUpdate(w http.ResponseWriter, r *http.Request) {
	m.saveService(w, r, true, false)
}

// saveService 处理请求 r（*http.Request），v1 和 create（bool）区分协议与操作，向 w（http.ResponseWriter）返回响应。
// 无返回值。无效请求返回 400，目标失效返回 404，版本缺失或过期分别返回 428、409，存储失败返回 500。
func (m *Module) saveService(w http.ResponseWriter, r *http.Request, v1, create bool) {
	var raw json.RawMessage
	if !decode(w, r, &raw) {
		return
	}
	var in Project
	if err := json.Unmarshal(raw, &in); err != nil {
		writeErr(w, 400, errors.New("项目配置格式错误"))
		return
	}
	var saved *Project
	var err error
	status := http.StatusOK
	if create {
		if strings.TrimSpace(in.Name) == "" {
			writeErr(w, 400, errors.New("服务名称不能为空"))
			return
		}
		// 该入口只创建发布模板。账号选择由项目设置单独处理，外部表单不得替用户绑定凭据。
		if v1 {
			in.Kind = ProjectKindDeploy
			in.GitAccountID = ""
		}
		saved, err = m.st.CreateProject(in)
		status = http.StatusCreated
	} else {
		id := chi.URLParam(r, "id")
		if in.ID != "" && in.ID != id {
			writeErr(w, 400, errors.New("项目标识不匹配"))
			return
		}
		if in.UpdatedAt.IsZero() {
			writeErr(w, http.StatusPreconditionRequired, errors.New("缺少项目版本，请升级客户端并重新读取项目"))
			return
		}
		// 仅用快照填充缺省字段。提交仍在写事务中再次比较该版本，期间发生修改一律要求重新编辑。
		current, readErr := m.st.GetProject(id)
		if readErr != nil {
			storeErr(w, readErr)
			return
		}
		if !current.UpdatedAt.Equal(in.UpdatedAt) {
			writeErr(w, http.StatusConflict, errDeploymentChanged)
			return
		}
		patch, patchErr := deploymentPatch(*current, raw, v1)
		if patchErr != nil {
			code := http.StatusBadRequest
			if errors.Is(patchErr, errLegacyProjectForm) {
				code = http.StatusConflict
			}
			writeErr(w, code, patchErr)
			return
		}
		mode := legacyText
		if v1 {
			mode = enableDeployment
		}
		saved, err = m.st.saveDeploymentConfig(id, patch, mode)
	}
	if err != nil {
		switch {
		case errors.Is(err, ErrNotFound):
			writeErr(w, http.StatusNotFound, err)
		case errors.Is(err, errDeploymentChanged):
			writeErr(w, http.StatusConflict, err)
		default:
			writeErr(w, http.StatusInternalServerError, err)
		}
		return
	}
	m.changed("项目部署配置已保存")
	if v1 {
		writeJSON(w, status, deploymentForm(saved))
		return
	}
	writeJSON(w, status, saved)
}
