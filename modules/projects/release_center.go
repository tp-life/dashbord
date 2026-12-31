// 项目发布中心管理项目自己的版本意图，只读本机发布回执。打开页面不访问 Git、远端平台、部署实例或执行队列。
package projects

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"time"

	"dashbord/modules/projects/domain/release"
	"github.com/go-chi/chi/v5"
)

// releaseEntry 是一条不可变计划的本机投影。核实时间属于当前设备，不能作为跨设备版本顺序或实例实际版本。
type releaseEntry struct {
	ID       string       `json:"id"`
	Plan     release.Plan `json:"plan"`
	State    string       `json:"state"`
	Local    bool         `json:"local"`
	Remote   bool         `json:"remote"`
	Platform string       `json:"platform,omitempty"`
	Verified string       `json:"verified_at,omitempty"`
	Conflict bool         `json:"conflict,omitempty"`
}

// releaseCenter 区分没有计划、证据损坏和某一条计划的详情。未选中的说明不下发，避免历史正文放大列表载荷。
type releaseCenter struct {
	ProjectID  string         `json:"project_id"`
	Entries    []releaseEntry `json:"entries"`
	Unreadable int            `json:"unreadable"`
	Selected   string         `json:"selected,omitempty"`
}

// readReleaseCenter 接收 ctx（请求上下文）、project（项目标识）、selected（可选的详情标识），返回只读列表或查询错误。
// 一条语句同时核对可见项目、计划和本机回执，使用 SQLite 同一快照，无需长事务。计划身份与回执目标双重校验，
// 避免在同步乱序、旧设备已有不同内容或恢复后把其他计划的执行结果误作本计划成功。
func (s *Store) readReleaseCenter(ctx context.Context, project, selected string) (releaseCenter, error) {
	var result releaseCenter
	// 这里只读取一个项目。回调拿到同一快照中核对完冲突的完整列表，空项目与不存在的项目分别处理。
	err := scanReleaseCenters(ctx, s.db, "p.id=?1", project, selected, func(_, _ string, center releaseCenter) { result = center })
	if err == nil && result.Entries == nil {
		return result, ErrNotFound
	}
	return result, err
}

// releaseRows 允许发布中心和活动查询在各自的连接或只读事务上复用同一条核对语句。
type releaseRows interface {
	// QueryContext 接收取消上下文、固定查询和绑定值，返回可迭代行或查询错误，由调用者关闭行集。
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// scanReleaseCenters 接收 ctx（请求上下文）、db（读取器）、filter（内部可见范围 SQL）、arg（范围值）、
// selected（可选计划）和 visit（接收项目标识、名称及核实结果的回调）。返回读取错误，失败须丢弃所有部分结果。
// 单条语句按项目归并，避免跨项目逐一查库或把两个项目同名版本误判为冲突。回调只使用内存，不能嵌套取连接。
func scanReleaseCenters(ctx context.Context, db releaseRows, filter, arg, selected string, visit func(string, string, releaseCenter)) error {
	rows, err := db.QueryContext(ctx, `SELECT p.id,p.name,v.id,v.payload,r.target_key,coalesce(r.local_tag,0),coalesce(r.remote_tag,0),
 coalesce(r.platform,''),coalesce(r.verified_at,'')
 FROM projects_live_items p LEFT JOIN projects_release_plans v ON v.project_id=p.id
 LEFT JOIN projects_release_receipts r ON r.plan_id=v.id
 WHERE `+filter+` ORDER BY p.id,v.id,r.target_key`, arg)
	if err != nil {
		return err
	}
	defer rows.Close()
	var result releaseCenter
	var project, name string
	var versions map[string]string
	var conflicts map[string]bool
	// 无参数和返回值。在同一项目的全部计划均已检查后标记冲突，后出现的异提交不能遗漏此前的计划。
	flush := func() {
		if result.Entries == nil {
			return
		}
		for i := range result.Entries {
			row := &result.Entries[i]
			row.Conflict = conflicts[releaseDigest("projects.release.receipt.v1", row.Plan.Target, row.Plan.Version)]
		}
		visit(project, name, result)
	}
	for rows.Next() {
		var owner, label string
		var id, raw, key sql.NullString
		var item releaseEntry
		if err := rows.Scan(&owner, &label, &id, &raw, &key, &item.Local, &item.Remote, &item.Platform, &item.Verified); err != nil {
			return err
		}
		if result.Entries == nil || owner != project {
			flush()
			project, name = owner, label
			result = releaseCenter{ProjectID: owner, Entries: []releaseEntry{}}
			versions = map[string]string{}
			conflicts = map[string]bool{}
		}
		if !id.Valid {
			continue
		}
		plan, err := decodeReleasePlan(id.String, []byte(raw.String))
		if err != nil || plan.ProjectID != project {
			result.Unreadable++
			continue
		}
		item.ID, item.Plan = id.String, plan
		target := releaseDigest("projects.release.receipt.v1", plan.Target, plan.Version)
		if previous, ok := versions[target]; ok && previous != plan.SHA {
			conflicts[target] = true
		}
		versions[target] = plan.SHA
		item.State = plan.Progress(item.Local, item.Remote, item.Platform)
		// 首次核实本地标签后才会创建回执。已存在但没有本地证据的行与左连接未命中不同，不能显示为从未执行。
		// 重复关联或归属错误的回执也不能靠顺序决定结果。仅将问题条目退回未知，仍允许核对便携正文。
		duplicate := len(result.Entries) > 0 && result.Entries[len(result.Entries)-1].ID == item.ID
		if duplicate || key.Valid && (key.String != target || !item.Local) || item.State == "unknown" {
			item.State, item.Local, item.Remote, item.Platform, item.Verified = "unknown", false, false, "", ""
		}
		if selected == item.ID {
			result.Selected = item.ID
		} else {
			item.Plan.Notes = ""
		}
		if duplicate {
			result.Entries[len(result.Entries)-1] = item
		} else {
			result.Entries = append(result.Entries, item)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	flush()
	return ctx.Err()
}

// handleReleaseCenter 接收 w（http.ResponseWriter）与 r（*http.Request，含项目身份及可选详情），无返回值。
// 参数错误、项目不可见、查询失败分别返回 400、404、500。历史只依赖可见项目，仓库或部署模块缺失不影响读取。
func (m *Module) handleReleaseCenter(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	window := m.platformWindow(r)
	// 空选择只读摘要，合法但已删除的计划仍可返回列表。不能丢弃损坏的参数或从多个选择中猜测应下发的正文。
	query, err := url.ParseQuery(r.URL.RawQuery)
	selected := query.Get("plan")
	if err != nil || len(query["plan"]) > 1 || selected != "" && (len(selected) != 64 || !reviewSHA.MatchString(selected)) {
		writeErr(w, http.StatusBadRequest, errors.New("版本计划标识无效，请重新选择"))
		return
	}
	center, err := m.st.readReleaseCenter(r.Context(), chi.URLParam(r, "id"), selected)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			writeErr(w, 404, ErrNotFound)
		} else {
			writeErr(w, 500, errors.New("本机版本计划暂时不可读"))
		}
		return
	}
	if !window.current(m, r) {
		writeErr(w, http.StatusConflict, errPlatformDispatchDenied)
		return
	}
	writeJSON(w, 200, center)
}

// handleSaveReleaseIntent 接收 w（响应）与 r（绑定预览的完整计划），无返回值。此入口只能确认版本意图。
// 与发布执行使用同一项目及仓库互斥，避免两个窗口同时确认不同目标。只核对本机提交和标签，不调用任何创建或推送步骤。
func (m *Module) handleSaveReleaseIntent(w http.ResponseWriter, r *http.Request) {
	window := m.platformWindow(r)
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	in, ok := readReleaseRequest(w, r, p.ID)
	if !ok {
		return
	}
	unlock, ok := m.acquireGitOperation(w, r, p, "保存版本计划")
	if !ok {
		return
	}
	defer unlock()
	// 保存只做短时本机检查，随请求取消。遇到超时由用户刷新核对登记结果，不能后台补发执行。
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	in.access = releaseAccess{window: window, request: r}
	if _, _, _, err := m.prepareReleaseIntent(ctx, dir, p, in); err != nil {
		writeErr(w, 409, err)
		return
	}
	writeJSON(w, 200, map[string]string{"id": in.Plan.ID(), "request_id": in.RequestID, "project_id": p.ID, "target": in.Target, "sha": in.SHA, "tag": in.Version})
}
