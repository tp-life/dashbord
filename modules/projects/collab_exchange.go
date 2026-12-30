// 议题交换按次预览和确认。预览只在请求期间组装，断线后重读两端，不在同步、备份恢复或重试中调用平台写接口。
package projects

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"dashbord/modules/projects/domain/issue"
	"dashbord/modules/projects/domain/repository"
	"github.com/go-chi/chi/v5"
)

// issueSave 是仓储私有的写入依据。客户端只能指定方向，不能直接指定来源、字段值和版本。
type issueSave struct {
	projectVersion time.Time
	link           *issue.Binding
	labels         []string
}

// issueRequest 首次只提交稳定键，确认必须带回两端当前预览。外部写入和本地验收分别征得同意。
type issueRequest struct {
	ImportID      string        `json:"import_id"`
	Token         string        `json:"token"`
	Creating      bool          `json:"creating"`
	Choices       issue.Choices `json:"choices"`
	ConfirmRemote bool          `json:"confirm_remote"`
	Accepted      bool          `json:"accepted"`
}

// issuePreview 只含用户核对所需的字段。凭据、数字长 ID 和平台响应头均不返回浏览器。
type issuePreview struct {
	ImportID    string            `json:"import_id"`
	IssueNumber int               `json:"issue_number"`
	Token       string            `json:"token"`
	Provider    string            `json:"provider"`
	Account     string            `json:"account"`
	Writable    bool              `json:"writable"`
	URL         string            `json:"url"`
	Local       *issue.Fields     `json:"local,omitempty"`
	Remote      issue.Fields      `json:"remote"`
	Number      int               `json:"task_number,omitempty"`
	Acceptance  string            `json:"acceptance,omitempty"`
	Changes     map[string]string `json:"changes"`
}

// exchangeView 接收 p（当前项目）、rr（解析后的来源）、item（平台值）、task（可空的原任务），
// 返回比较结果，无外部错误。版本摘要绑定当前账号和任务版本，任意一方变化均需重新预览。
func exchangeView(p *Project, rr ResolvedRemote, item RemoteIssue, task *Task) issuePreview {
	view := issuePreview{ImportID: item.ImportID, IssueNumber: item.Number, Provider: rr.Provider, Account: rr.AccountName, Writable: rr.Authed && rr.Token != "", URL: item.WebURL,
		Remote: issue.Fields{Title: item.Title, Body: item.Body, Labels: item.Labels, State: item.State}}
	var version time.Time
	if task != nil {
		work := task.details()
		body := task.Description
		// 只对旧导入器写出的完整前缀做兼容处理。普通链接或任意前缀都不能决定绑定，也不会被截短。
		if work.Issue == nil || work.Issue.Base["body"].Revision == 0 {
			prefix := fmt.Sprintf("来源 Issue #%d：%s", item.Number, item.WebURL)
			if body == prefix {
				body = ""
			} else {
				body = strings.TrimPrefix(body, prefix+"\n\n")
			}
		}
		state := issue.State(task.Status, task.EndReason)
		view.Local = &issue.Fields{Title: task.Title, Body: body, Labels: issue.Labels(work.IssueLabels), State: state}
		view.Acceptance = work.Acceptance
		view.Number, version = task.Number, task.UpdatedAt
		view.Changes = work.Issue.Compare(*view.Local, view.Remote)
	}
	// 摘要只作为过期保护，权限来自当前平台连接。账号密钥仅在内存参与版本比较，换密钥必须重新预览。
	data, _ := json.Marshal([]any{p.ID, p.UpdatedAt, version, item.UpdatedAt, rr.AccountID, rr.Username, rr.TokenSource, rr.Token, rr.BaseURL, rr.ViaProxy, rr.RepoPath, view})
	hash := sha256.Sum256(data)
	view.Token = hex.EncodeToString(hash[:])
	return view
}

// exchangeOrigin 在 ctx（请求上下文）下核对 project（项目键）、rr（已解析平台）、num（议题编号）与 key（稳定键）。
// 返回仓库接口、议题值或错误。仓库重建、编号重用和平台删除都不能让原任务变成另一个议题的目标。
func (m *Module) exchangeOrigin(ctx context.Context, project string, rr ResolvedRemote, num int, key string) (string, RemoteIssue, error) {
	endpoint, repo, err := m.issueRepoIdentity(ctx, rr, true)
	if err != nil {
		return "", RemoteIssue{}, err
	}
	item, err := m.issueDetails(ctx, rr, endpoint, num, true)
	if err != nil {
		return "", RemoteIssue{}, err
	}
	item.ImportID = repository.IssueTaskID(project, rr.Provider, rr.BaseURL, repo, item.ID)
	if item.ImportID == "" || item.ImportID != key {
		return "", RemoteIssue{}, errors.New("仓库或议题身份已改变，请刷新议题列表")
	}
	return endpoint, item, nil
}

// handleIssueExchange 接收 w（响应流）、r（预览或确认请求），无返回值。失败仅返回脱敏提示，不重放外部写操作。
// 项目操作锁只协调本机协作动作。平台访问不占数据库连接，最终持久化在单一事务内校验项目和任务版本。
func (m *Module) handleIssueExchange(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	var in issueRequest
	if !decode(w, r, &in) {
		return
	}
	num, err := strconv.Atoi(chi.URLParam(r, "number"))
	if err != nil || num <= 0 || in.ImportID == "" {
		writeErr(w, 400, errors.New("缺少议题身份或编号"))
		return
	}
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	if p.Archived {
		writeErr(w, 409, errors.New("请先恢复已归档的项目"))
		return
	}
	if in.Token != "" {
		release, ok := m.acquireProjectOp(w, p, "核对议题")
		if !ok {
			return
		}
		defer release()
	}
	ctx := r.Context()
	rr := m.resolveProjectRemote(ctx, p)
	endpoint, item, err := m.exchangeOrigin(ctx, p.ID, rr, num, in.ImportID)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	// 项目引用的账号配置可以独立于项目版本变化。读取期间若改绑，不能再显示旧账号的正文或用它创建任务。
	if !m.collabConnectionCurrent(ctx, p, rr) {
		writeErr(w, 409, errIssueConnection)
		return
	}
	task, err := m.st.readTaskRowContext(ctx, in.ImportID, true)
	if err != nil && !errors.Is(err, ErrNotFound) {
		storeErr(w, err)
		return
	}
	if task != nil && (task.ProjectID != p.ID || task.life != nil && task.life.RecycledAt != nil) {
		writeErr(w, 409, errors.New("原任务已回收或归属改变，请核对原任务"))
		return
	}
	view := exchangeView(p, rr, item, task)
	if in.Token == "" {
		writeJSON(w, 200, view)
		return
	}
	// 新建回执丢失后只返回现有任务，不能把原导入选择重新应用到本地编辑。
	if task != nil && in.Creating {
		writeJSON(w, 200, map[string]any{"task": task, "existed": true})
		return
	}
	if in.Token != view.Token || in.Creating != (task == nil) {
		writeErr(w, 409, errors.New("平台、账号或本地任务已变化，请重新比较"))
		return
	}
	local := issue.Fields{State: "open", Labels: []string{}}
	if task == nil {
		task = &Task{ID: in.ImportID, ProjectID: p.ID, Status: TaskTodo, AllDay: true, RemindMinutes: NoReminder}
	} else {
		local = *view.Local
	}
	plan, err := issue.Resolve(local, view.Remote, in.Choices, in.Creating)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	task.Status, err = plan.TaskStatus(task.Status, task.EndReason, view.Acceptance, in.Accepted)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	task.Title = plan.Local.Title
	// 旧导入的来源行已迁到独立字段。只有用户选择正文时才移除该行，使保存后的正文与核对结果相同。
	if in.Choices["body"] != "" {
		task.Description = plan.Local.Body
	}
	link := issue.Binding{Key: in.ImportID, Number: num, URL: item.WebURL}
	prior := task.details().Issue
	// 提前验证预期共同版本，避免在已知本地输入无效时仍发起平台写入。
	binding, err := prior.Confirm(link, plan.Local, plan.Remote, in.Choices)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	if len(plan.Push) > 0 {
		if !in.ConfirmRemote || !view.Writable {
			writeErr(w, 403, errors.New("写回平台需要可用账号和单独确认"))
			return
		}
		method, target, payload, err := m.issueWriteRequest(ctx, rr, endpoint, num, plan)
		if err != nil {
			writeErr(w, 400, err)
			return
		}
		// 查询标签可能耗时。发出外部写入前再读来源和两个本地版本，避免长时间预览覆盖新编辑。
		_, fresh, err := m.exchangeOrigin(ctx, p.ID, rr, num, in.ImportID)
		if err != nil {
			writeErr(w, 409, err)
			return
		}
		live, err := m.st.readTaskRowContext(ctx, task.ID, false)
		if err != nil || live.ProjectID != p.ID || exchangeView(p, rr, fresh, live).Token != in.Token {
			writeErr(w, 409, errors.New("写回前发现版本已变化，请重新比较"))
			return
		}
		saved, err := m.sendIssueUpdate(ctx, p, rr, fresh, method, target, payload)
		if err != nil {
			if errors.Is(err, errIssueConnection) {
				writeErr(w, 409, err)
			} else {
				writeErr(w, 502, err)
			}
			return
		}
		link.URL = saved.WebURL
		binding, err = prior.Confirm(link, plan.Local, exchangeView(p, rr, saved, nil).Remote, in.Choices)
		if err != nil {
			writeErr(w, 409, err)
			return
		}
	}
	source := &issueSave{projectVersion: p.UpdatedAt, link: binding, labels: plan.Local.Labels}
	created := false
	if in.Creating {
		task, created, err = m.st.insertTask(*task, taskCreateMode{issueProjectVersion: &p.UpdatedAt, issueSource: source})
	} else {
		task, err = m.st.persistEditedTask(task.ID, *task, &task.UpdatedAt, nil, source)
	}
	if err != nil {
		if len(plan.Push) > 0 {
			writeErr(w, 409, errors.New("平台已更新，本地版本未保存，请重新比较，避免重复写回"))
			return
		}
		storeErr(w, err)
		return
	}
	if created || !in.Creating {
		m.planChanged(fmt.Sprintf("核对了议题 #%d 和任务 #%d", num, task.Number))
	}
	writeJSON(w, 200, map[string]any{"task": task, "existed": in.Creating && !created})
}

// issueWriteRequest 以 ctx（请求上下文）、rr（平台）、endpoint（仓库接口）、num（议题号）与 plan（已确认差异）构建单次请求。
// 返回方法、地址、最小载荷或不支持的组合错误。标签为整组替换，Gitea 独立接口必须单独确认，避免两个请求部分成功。
func (m *Module) issueWriteRequest(ctx context.Context, rr ResolvedRemote, endpoint string, num int, plan issue.Plan) (string, string, map[string]any, error) {
	method := http.MethodPatch
	target := endpoint + "/issues/" + strconv.Itoa(num)
	payload := map[string]any{}
	gitlab := rr.Provider == GitProviderGitLab
	if gitlab {
		method = http.MethodPut
	}
	for _, field := range plan.Push {
		switch field {
		case "title":
			payload["title"] = plan.Remote.Title
		case "body":
			if gitlab {
				payload["description"] = plan.Remote.Body
			} else {
				payload["body"] = plan.Remote.Body
			}
		case "state":
			if gitlab {
				action := "close"
				if plan.Remote.State == "open" {
					action = "reopen"
				}
				payload["state_event"] = action
			} else {
				payload["state"] = plan.Remote.State
			}
		case "labels":
			switch rr.Provider {
			case GitProviderGitea:
				if len(plan.Push) != 1 {
					return "", "", nil, errors.New("请单独确认 Gitea 标签，再核对其他字段")
				}
				ids, err := m.issueLabelIDs(ctx, rr, endpoint, plan.Remote.Labels)
				if err != nil {
					return "", "", nil, err
				}
				method, target, payload["labels"] = http.MethodPut, target+"/labels", ids
			case GitProviderGitLab:
				for _, name := range plan.Remote.Labels {
					if strings.Contains(name, ",") {
						return "", "", nil, errors.New("GitLab 标签含逗号，无法安全写回")
					}
				}
				payload["labels"] = strings.Join(plan.Remote.Labels, ",")
			default:
				payload["labels"] = plan.Remote.Labels
			}
		}
	}
	return method, target, payload, nil
}

// issueLabelIDs 按 ctx（请求上下文）、rr（已固定凭据）、endpoint（仓库接口）与 names（完整标签名集合）查询 Gitea 数字标签。
// 返回与名称逐一对应的整数 ID 或错误。空集明确清空，分页设上限防止异常服务不断重复首屏，不猜测或创建缺失标签。
func (m *Module) issueLabelIDs(ctx context.Context, rr ResolvedRemote, endpoint string, names []string) ([]int64, error) {
	ids := make([]int64, 0, len(names))
	if len(names) == 0 {
		return ids, nil
	}
	found := map[string]int64{}
	for page := 1; page <= 20; page++ {
		data, status, err := m.platformRequest(ctx, rr, http.MethodGet, fmt.Sprintf("%s/labels?limit=50&page=%d", endpoint, page), nil, true)
		var rows []struct {
			ID   int64
			Name string
		}
		if err != nil || status != 200 || json.Unmarshal(data, &rows) != nil {
			return nil, errors.New("无法核实仓库标签")
		}
		if len(rows) == 0 {
			break
		}
		for _, row := range rows {
			if prev, ok := found[row.Name]; ok && prev != row.ID {
				return nil, errors.New("仓库标签重名，请先核对")
			}
			found[row.Name] = row.ID
		}
		ids = ids[:0]
		for _, name := range names {
			if id := found[name]; id > 0 {
				ids = append(ids, id)
			}
		}
		if len(ids) == len(names) {
			return ids, nil
		}
	}
	return nil, errors.New("未找到全部 Gitea 仓库标签，请先在平台核对名称")
}
