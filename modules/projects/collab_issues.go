// 外部议题导入仅向项目任务写入已确认的内容与稳定主键。平台查询和候选提示均为按需重建的临时信息。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"dashbord/modules/projects/domain/issue"

	"dashbord/modules/projects/domain/repository"
	"github.com/go-chi/chi/v5"
)

// platformRepoEndpoint 根据 rr（ResolvedRemote）返回平台仓库 API 的基础地址。
// 仅允许由已解析的平台配置构造请求，不向议题正文或浏览器传入的地址发送凭据。路径无效时返回错误。
func (m *Module) platformRepoEndpoint(rr ResolvedRemote) (string, error) {
	for _, part := range strings.Split(rr.RepoPath, "/") {
		if part == "" || part == "." || part == ".." {
			return "", errors.New("无效的仓库路径")
		}
	}
	switch rr.Provider {
	case GitProviderGitHub:
		path, err := ghRepoPath(rr.RepoPath)
		return m.githubAPIBase(rr) + path, err
	case GitProviderGitLab:
		return rr.BaseURL + "/api/v4/projects/" + url.PathEscape(rr.RepoPath), nil
	case GitProviderGitea:
		path, err := ghRepoPath(rr.RepoPath)
		return rr.BaseURL + "/api/v1" + path, err
	}
	return "", errors.New("未识别到仓库来源")
}

// issueRepository 取 ctx（context.Context）和 rr（ResolvedRemote）读取数字仓库 ID。
// 返回仓库 API 地址、稳定 ID 与错误。无法取得标识时不降级到路径或标题匹配。
func (m *Module) issueRepository(ctx context.Context, rr ResolvedRemote) (string, int64, error) {
	return m.issueRepoIdentity(ctx, rr, false)
}

// issueRepoIdentity 接收 ctx（上下文）、rr（解析后的来源）和 fixed（是否固定凭据且禁止跳转）。
// 返回 API 地址、数字仓库身份或脱敏错误。确认流程不得在访问失败时静默切换用户。
func (m *Module) issueRepoIdentity(ctx context.Context, rr ResolvedRemote, fixed bool) (string, int64, error) {
	endpoint, err := m.platformRepoEndpoint(rr)
	if err != nil {
		return "", 0, err
	}
	data, status, err := m.platformRequest(ctx, rr, http.MethodGet, endpoint, nil, fixed)
	if err != nil || status != http.StatusOK {
		return "", 0, errors.New("无法核对仓库身份，请检查平台权限")
	}
	var repo struct {
		ID int64 `json:"id"`
	}
	if json.Unmarshal(data, &repo) != nil || repo.ID <= 0 {
		return "", 0, errors.New("平台未提供有效的仓库标识")
	}
	return endpoint, repo.ID, nil
}

// markImportedIssues 就地标记 issues（[]RemoteIssue）的绑定状态。ctx 为 context.Context，project 为本地项目 ID，
// rr 为 ResolvedRemote。无法核验来源时保留只读行；单次只读快照不加写锁，数据库失败返回错误。
func (m *Module) markImportedIssues(ctx context.Context, project string, rr ResolvedRemote, issues []RemoteIssue) error {
	if len(issues) == 0 {
		return nil
	}
	_, repo, err := m.issueRepository(ctx, rr)
	if err != nil {
		return nil
	}
	byID := make(map[string]*RemoteIssue)
	byLine := make(map[string]*RemoteIssue)
	for i := range issues {
		item := &issues[i]
		item.ImportID = repository.IssueTaskID(project, rr.Provider, rr.BaseURL, repo, item.ID)
		if item.ImportID == "" || item.WebURL == "" {
			item.ImportID = ""
			continue
		}
		byID[item.ImportID] = item
		byLine[fmt.Sprintf("来源 Issue #%d：%s", item.Number, item.WebURL)] = item
	}
	// 历史任务只识别旧生成器写出的完整首行。普通正文中的超链接、前缀或手写编号都不能生成确认关系。
	rows, err := m.st.db.QueryContext(ctx, `SELECT id,number,CASE WHEN description LIKE '来源 Issue #%'
 THEN substr(description,1,instr(description||char(10),char(10))-1) ELSE '' END
 FROM projects_live_tasks WHERE project_id=?`, project)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, line string
		var number int
		if err := rows.Scan(&id, &number, &line); err != nil {
			return err
		}
		if item := byID[id]; item != nil {
			item.Imported = true
			item.Candidate = 0
		}
		if item := byLine[line]; item != nil && !item.Imported && (item.Candidate == 0 || number < item.Candidate) {
			item.Candidate = number
		}
	}
	return rows.Err()
}

// collabWebURL 过滤 raw（平台返回的字符串链接），返回可显示或写入任务的普通网页地址。
// 无异常。无法解析或协议不可信时返回空串，认证、签名和片段均不进入列表、任务或同步载荷。
func collabWebURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	u.User, u.RawQuery, u.Fragment, u.ForceQuery = nil, "", "", false
	return u.String()
}

// readIssue 在 ctx（context.Context）下从 rr（ResolvedRemote）的 endpoint（string，仓库 API）读取 num（int）指定议题。
// 返回仅供本地导入的 RemoteIssue，平台失败、错误编号、合并请求或缺失身份均返回错误。
func (m *Module) readIssue(ctx context.Context, rr ResolvedRemote, endpoint string, num int) (RemoteIssue, error) {
	return m.issueDetails(ctx, rr, endpoint, num, false)
}

// issueDetails 接收 ctx（上下文）、rr（平台来源）、endpoint（仓库接口）、num（议题号）与 fixed（严格读）。
// 返回规范化的议题或脱敏错误。旧导入允许缺失可选字段，逐项交换禁止把未提供的字段当成空值覆盖任务。
func (m *Module) issueDetails(ctx context.Context, rr ResolvedRemote, endpoint string, num int, fixed bool) (RemoteIssue, error) {
	data, status, err := m.platformRequest(ctx, rr, http.MethodGet, endpoint+"/issues/"+strconv.Itoa(num), nil, fixed)
	if err != nil || status != http.StatusOK {
		return RemoteIssue{}, errors.New("无法重新读取议题，请检查是否仍可访问")
	}
	var item struct {
		ID                       int64
		Number, IID              int
		Title, Body, Description string
		State                    string
		UpdatedAt                time.Time `json:"updated_at"`
		Labels                   json.RawMessage
		WebURL                   string           `json:"web_url"`
		HTMLURL                  string           `json:"html_url"`
		PullRequest              *json.RawMessage `json:"pull_request"`
	}
	if json.Unmarshal(data, &item) != nil || item.PullRequest != nil || item.ID <= 0 {
		return RemoteIssue{}, errors.New("平台未返回有效议题")
	}
	if rr.Provider == GitProviderGitLab {
		item.Number, item.Body, item.HTMLURL = item.IID, item.Description, item.WebURL
	}
	if item.Number != num {
		return RemoteIssue{}, errors.New("平台返回的议题编号不一致")
	}
	link := collabWebURL(item.HTMLURL)
	if link == "" {
		return RemoteIssue{}, errors.New("议题链接无效")
	}
	result := RemoteIssue{ID: item.ID, Number: num, Title: item.Title, Body: item.Body, WebURL: link, State: item.State, UpdatedAt: item.UpdatedAt}
	if !fixed {
		return result, nil
	}
	var raw map[string]json.RawMessage
	body := "body"
	if rr.Provider == GitProviderGitLab {
		body = "description"
	}
	if json.Unmarshal(data, &raw) != nil || raw[body] == nil || item.Title == "" || len(item.Labels) == 0 || item.Labels[0] != '[' || (item.State != "opened" && item.State != "open" && item.State != "closed") {
		return RemoteIssue{}, errors.New("议题字段不完整，已保留本地任务")
	}
	if item.State == "opened" {
		result.State = "open"
	}
	if rr.Provider == GitProviderGitLab {
		err = json.Unmarshal(item.Labels, &result.Labels)
	} else {
		var labels []struct{ Name string }
		err = json.Unmarshal(item.Labels, &labels)
		for _, label := range labels {
			result.Labels = append(result.Labels, label.Name)
		}
	}
	result.Labels = issue.Labels(result.Labels)
	if err != nil || issue.ValidateLabels(result.Labels) != nil {
		return RemoteIssue{}, errors.New("平台标签格式无法无损读取")
	}
	return result, nil
}

// handleCollabImportIssue 将 r（*http.Request）的预览标识与当前平台重新核对，向 w（http.ResponseWriter）返回任务。
// 无返回值。来源变更返回 409，平台访问失败返回 502，不可写时保留原任务。仅首次创建发布刷新事件。
func (m *Module) handleCollabImportIssue(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	if p.Archived {
		writeErr(w, 409, errors.New("请先恢复已归档的项目"))
		return
	}
	var in struct {
		ImportID string `json:"import_id"`
	}
	if !decode(w, r, &in) {
		return
	}
	num, err := strconv.Atoi(chi.URLParam(r, "number"))
	if err != nil || num <= 0 || in.ImportID == "" {
		writeErr(w, http.StatusBadRequest, errors.New("缺少有效议题和导入标识"))
		return
	}
	rr := m.resolveProjectRemote(r.Context(), p)
	endpoint, repo, err := m.issueRepository(r.Context(), rr)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	item, err := m.readIssue(r.Context(), rr, endpoint, num)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	id := repository.IssueTaskID(p.ID, rr.Provider, rr.BaseURL, repo, item.ID)
	// 网络等待期间可能已经换绑。必须从议题列表重新取得当前来源，直接重试旧请求无法刷新导入身份。
	if id != in.ImportID || !m.collabConnectionCurrent(r.Context(), p, rr) {
		writeErr(w, http.StatusConflict, errors.New("议题或仓库已变化，请刷新议题列表后重新确认"))
		return
	}
	desc := fmt.Sprintf("来源 Issue #%d：%s", num, item.WebURL)
	if body := strings.TrimSpace(item.Body); body != "" {
		desc += "\n\n" + truncUTF8(body, 2000)
	}
	task, created, err := m.st.insertTask(Task{ID: id, ProjectID: p.ID, Title: item.Title, Description: desc, Status: TaskTodo, AllDay: true, RemindMinutes: NoReminder}, taskCreateMode{issueProjectVersion: &p.UpdatedAt})
	// 导入时发生的冲突需要重新核对来源，刷新看板无法更新用户确认过的议题列表。
	if errors.Is(err, errTaskConflict) {
		writeErr(w, http.StatusConflict, errors.New("项目或任务归属已变化，请刷新议题列表后重新确认"))
		return
	}
	if err != nil {
		storeErr(w, err)
		return
	}
	if created {
		m.planChanged(fmt.Sprintf("从远端 Issue #%d 导入了任务 #%d", num, task.Number))
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": task, "existed": !created})
}

// taskPlatformKeys 以 ctx（请求上下文）、project（本地项目）、rr（已解析来源）、kind（评审或构建）及 objects（页面到平台对象 ID）生成身份表。
// 按列表一次读取数字仓库标识，失败只返回空表，不阻止已有列表展示。不会把前端 URL 发往平台，也不把大整数交给浏览器解析。
func (m *Module) taskPlatformKeys(ctx context.Context, project string, rr ResolvedRemote, kind string, objects map[string]int64) map[string]string {
	keys := map[string]string{}
	if len(objects) == 0 {
		return keys
	}
	_, repo, err := m.issueRepository(ctx, rr)
	if err != nil {
		return keys
	}
	for page, id := range objects {
		key := repository.DevelopmentID(kind, project, rr.Provider, rr.BaseURL, repo, id)
		if key != "" && page != "" {
			keys[page] = key
		}
	}
	return keys
}
