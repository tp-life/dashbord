// 远端 CI 写入分为只读预览和一次性确认。重试与取消均固定到同一仓库、账号、完整提交和尝试，响应未知时不重发。
package projects

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"dashbord/modules/projects/domain/ci"
	"github.com/go-chi/chi/v5"
)

// ciSource 接收项目 p 和平台绑定 rr，返回公开的来源摘要，无异常。账号凭据只参与服务端票据，不进入页面或 URL。
func ciSource(p *Project, rr ResolvedRemote) string {
	return releaseDigest("projects.ci.source.v1", p.ID, p.RepoRemote, p.GithubRepo, p.GitAccountID, rr.Provider, rr.BaseURL, rr.RepoPath, rr.AccountID)
}

// ciFacts 将 run（平台运行）转换为可比较事实，返回 ci.Run，无异常。GitLab 没有工作流尝试号，以更新时间识别变化。
func ciFacts(run WorkflowRun) ci.Run {
	return ci.Run{ID: run.ID, Workflow: run.WorkflowID, Attempt: run.RunAttempt, SHA: run.HeadSHA, Branch: run.HeadBranch, Status: run.Status, Conclusion: run.Conclusion, Updated: run.UpdatedAt.UTC()}
}

// ciRevision 接收 source（仓库摘要）与 run（列表快照），返回用于重读比对的版本，无错误。只序列化基础类型及平台已解析的时间。
func ciRevision(source string, run WorkflowRun) string {
	raw, _ := json.Marshal(ciFacts(run))
	return releaseDigest("projects.ci.run.v1", source, string(raw))
}

// ciRequest 接收 ctx、固定账号 rr、method 和 endpoint（上游请求目标），返回成功载荷或可安全展示的错误。
// 固定身份禁止切换令牌和跟随重定向。原始平台错误可能含授权头、日志或签名地址，不能直接转发。
func (m *Module) ciRequest(ctx context.Context, rr ResolvedRemote, method, endpoint string) ([]byte, error) {
	data, code, err := m.platformRequest(ctx, rr, method, endpoint, nil, true)
	if errors.Is(err, errPlatformDispatchDenied) {
		return nil, errPlatformDispatchDenied
	}
	if err == nil && code >= 200 && code < 300 {
		return data, nil
	}
	switch code {
	case 401, 403:
		return nil, errors.New("当前账号没有此项 CI 权限或平台已限流，请到平台核对")
	case 404:
		return nil, errors.New("平台资源不存在或当前账号不可见")
	}
	if method == http.MethodPost {
		return nil, errors.New("平台操作结果未知，请先到平台核对，未自动重试")
	}
	return nil, errors.New("平台暂不可达或响应异常，请稍后刷新")
}

// ciTarget 接收上下文、项目、列表来源摘要，返回当前平台绑定或拒绝原因。失效账号不能自动降级到默认 GitHub。
func (m *Module) ciTarget(ctx context.Context, p *Project, source string) (ResolvedRemote, error) {
	rr, err := m.ciListTarget(ctx, p, source)
	if err != nil {
		return rr, err
	}
	// 能读取 Gitea 运行列表不代表支持作业接口或运行控制。写入与作业读取继续沿用原平台范围。
	if rr.Provider != GitProviderGitHub && rr.Provider != GitProviderGitLab {
		return rr, errors.New("账号未授权或平台未开放作业接口，请在平台查看")
	}
	return rr, nil
}

// ciListTarget 接收 ctx（请求上下文）、p（项目）和 source（运行列表来源摘要），
// 返回本次可读取列表的仓库或授权、来源错误。只读反查与作业操作共用来源校验，避免账号切换后沿用同号运行。
func (m *Module) ciListTarget(ctx context.Context, p *Project, source string) (ResolvedRemote, error) {
	rr := m.resolveProjectRemote(ctx, p)
	if !rr.Authed || rr.RepoPath == "" || rr.Provider != GitProviderGitHub && rr.Provider != GitProviderGitLab && rr.Provider != GitProviderGitea {
		return rr, errors.New("账号未授权或平台未开放作业接口，请在平台查看")
	}
	if ciSource(p, rr) != source || rr.Provider == GitProviderGitHub && p.GithubRepo != "" && !strings.EqualFold(rr.RepoPath, p.GithubRepo) {
		return rr, errors.New("CI 来源已变化或仓库绑定不一致，请刷新列表")
	}
	return rr, nil
}

// currentCISource 接收 ctx（context.Context）、project 与 source（string，项目和来源摘要）、
// before（ResolvedRemote，请求开始时的绑定）及 writing（bool，是否将签发确认或提交操作），返回原授权是否有效。
// 外部请求期间不持有数据库事务或锁。完成后重新读取项目和账号，读取失败、回收、撤权或代理变化都丢弃结果。
// 归档项目仍可读，不能新签发批准或执行。只读列表还需要支持只提供摘要的平台。
func (m *Module) currentCISource(ctx context.Context, project, source string, before ResolvedRemote, writing bool) bool {
	if ctx.Err() != nil {
		return false
	}
	current, err := m.st.GetProject(project)
	if err != nil || writing && current.Archived {
		return false
	}
	after, err := m.ciListTarget(ctx, current, source)
	return err == nil && ctx.Err() == nil && after.Token == before.Token && after.TokenSource == before.TokenSource && after.ViaProxy == before.ViaProxy
}

// readCIRun 接收上下文、绑定 rr、已核对的仓库 API 根地址与运行编号，返回当前运行、操作地址或读取错误。
// 列表只用于选中目标。每次预览和确认都重新读取详情，平台传回其他编号时拒绝。
func (m *Module) readCIRun(ctx context.Context, rr ResolvedRemote, base string, id int64) (WorkflowRun, string, error) {
	path := fmt.Sprintf("%s/actions/runs/%d", base, id)
	if rr.Provider == GitProviderGitLab {
		path = fmt.Sprintf("%s/pipelines/%d", base, id)
	}
	var run WorkflowRun
	raw, err := m.ciRequest(ctx, rr, http.MethodGet, path)
	if err != nil {
		return run, "", err
	}
	if rr.Provider == GitProviderGitLab {
		var row struct {
			ID               int64 `json:"id"`
			SHA, Ref, Status string
			Updated          time.Time `json:"updated_at"`
		}
		err = json.Unmarshal(raw, &row)
		run.ID, run.HeadSHA, run.HeadBranch, run.UpdatedAt = row.ID, row.SHA, row.Ref, row.Updated
		run.Status, run.Conclusion = normalizeGitLabStatus(row.Status)
	} else {
		err = json.Unmarshal(raw, &run)
		// 跨仓库贡献的分支可能同名。单独提取来源数字标识供交付核对，不修改旧版运行列表协议。
		var source struct {
			Repo struct {
				ID int64 `json:"id"`
			} `json:"head_repository"`
		}
		if json.Unmarshal(raw, &source) == nil {
			run.headRepositoryID = source.Repo.ID
		}
	}
	if err != nil || run.ID != id {
		return run, "", errors.New("平台未返回选定的运行，请刷新列表")
	}
	return run, path, nil
}

// ciCommand 是客户端选择的运行快照，批准值仅在确认时提交。所有目标信息均由后端重新获取。
type ciCommand struct {
	Source   string `json:"source"`
	Revision string `json:"revision"`
	Action   string `json:"action"`
	Approval string `json:"approval,omitempty"`
}

// ciBinding 接收 project、purpose（string，项目与操作入口），返回本机授权范围摘要，无错误。
// 在读取仓库和命令前就能拒绝从其他工作台身份、恢复代次或启用周期带来的确认。
func (window platformWindow) ciBinding(project, purpose string) [32]byte {
	return sha256.Sum256([]byte(releaseDigest("projects.ci.binding.v1", project, purpose, window.owner, fmt.Sprint(window.cycle))))
}

// issueCI 接收 binding、digest（[32]byte，授权范围与实际操作摘要）和 now（time.Time，签发时刻）。
// 返回一次性票据，容量不足返回空串。只在锁内写入摘要，不保存输入、用户身份或平台凭据。
func (a *actionApprovals) issueCI(binding, digest [32]byte, now time.Time) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.issueLocked(actionApproval{binding: binding, fingerprint: digest}, now)
}

// claimCI 接收 token（string，预览票据）、binding（[32]byte，授权范围）与 now（time.Time，当前时间），返回本次独占的批准及是否有效。空票据表示只读预览。
// 只在确认表锁内取走一次，之后即使仓库失联、账号被撤销或运行状态变化，恢复后也必须重新预览。
func (a *actionApprovals) claimCI(token string, binding [32]byte, now time.Time) (actionApproval, bool) {
	if token == "" {
		return actionApproval{}, true
	}
	return a.claim(token, binding, now)
}

// handleCICommand 接收响应 w 和请求 r，无返回值。任一前置条件变化即停止；互斥只覆盖当前项目，不在网络等待期间持有数据库事务。
func (m *Module) handleCICommand(w http.ResponseWriter, r *http.Request) {
	window := m.platformWindow(r)
	w.Header().Set("Cache-Control", "no-store")
	var in ciCommand
	if !decodeProjectRequest(w, r, &in) {
		return
	}
	step := chi.URLParam(r, "step")
	// 只要请求携带已签发的票据，就先原子领取。即使运行号损坏或步骤错位，修正参数也不能复用旧确认。
	binding := window.ciBinding(chi.URLParam(r, "id"), "command")
	approval, ok := m.ciApprovals.claimCI(in.Approval, binding, time.Now())
	id, err := idParam(r, "rid")
	if err != nil || step != "preview" && step != "confirm" || (step == "confirm") != (in.Approval != "") {
		writeErr(w, 400, errors.New("需要明确的运行及确认步骤"))
		return
	}
	if !ok || !window.current(m, r) || !m.scriptAccessAllowed() {
		writeErr(w, 409, errors.New("操作确认已失效，请重新预览"))
		return
	}
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	if p.Archived {
		writeErr(w, 409, errors.New("归档项目不能操作远端 CI"))
		return
	}
	if step == "confirm" {
		unlock, ok := m.acquireProjectOp(w, p, "远端 CI 操作")
		if !ok {
			return
		}
		defer unlock()
	}
	// 预览和确认各自限定总时长。写请求只发送一次，超时后必须查询平台事实再决定下一步。
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	// 不跨网络持锁。仓库、运行详情和最终写入逐次复核原窗口，预览没有写入期限，不能派发写操作。
	ctx = window.guard(ctx, m, r, p, approval.expires, m.scriptAccessAllowed)
	rr, err := m.ciTarget(ctx, p, in.Source)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	base, repoID, err := m.issueRepoIdentity(ctx, rr, true)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	run, path, err := m.readCIRun(ctx, rr, base, id)
	if errors.Is(err, errPlatformDispatchDenied) {
		writeErr(w, http.StatusConflict, err)
		return
	}
	if err != nil {
		writeErr(w, 502, err)
		return
	}
	if ciRevision(in.Source, run) != in.Revision {
		writeErr(w, 409, errors.New("运行或尝试已变化，请刷新后重新确认"))
		return
	}
	if err = ciFacts(run).Check(rr.Provider, in.Action); err != nil {
		writeErr(w, 409, err)
		return
	}
	// 票据绑定数字仓库、当前密钥、项目和操作。凭据只参与内存摘要计算，不写回响应或持久化。
	digest := sha256.Sum256([]byte(releaseDigest("projects.ci.command.v3", fmt.Sprint(repoID), rr.Token, rr.TokenSource, fmt.Sprint(rr.ViaProxy), in.Source, in.Action, in.Revision)))
	// 预览也会等待平台，不能在账号已切换后再向浏览器签发原账号的确认。
	if !m.currentCISource(ctx, p.ID, in.Source, rr, true) || !window.current(m, r) || !m.scriptAccessAllowed() {
		writeErr(w, 409, errors.New("仓库或账号已变化，请刷新运行记录"))
		return
	}
	if step == "preview" {
		token := m.ciApprovals.issueCI(binding, digest, time.Now())
		if token == "" {
			writeErr(w, 429, errors.New("未完成的 CI 确认较多，请稍后再试"))
			return
		}
		writeJSON(w, 200, map[string]any{
			// 预览与运行列表沿用同一仓库地址格式，避免清理后链接和原始地址被当成不同目标。
			"approval": token, "repository": collabWebURL(rr.WebURL), "account": rr.AccountName,
			"sha": run.HeadSHA, "branch": run.HeadBranch, "attempt": run.RunAttempt, "run_id": id,
			"source": in.Source, "revision": in.Revision, "action": in.Action,
		})
		return
	}
	// 远端读取可能耗尽批准的剩余时间，必须在身份复核完成之后再检查期限。
	if !approval.accepts(digest, time.Now()) {
		writeErr(w, 409, errors.New("仓库、账号或确认已失效，请重新预览"))
		return
	}
	action := in.Action
	if action == "rerun-failed" {
		action = "rerun-failed-jobs"
		if rr.Provider == GitProviderGitLab {
			action = "retry"
		}
	}
	if _, err = m.ciRequest(ctx, rr, http.MethodPost, path+"/"+action); err != nil {
		if errors.Is(err, errPlatformDispatchDenied) {
			writeErr(w, http.StatusConflict, err)
			return
		}
		writeErr(w, 502, err)
		return
	}
	if rr.Provider == GitProviderGitHub {
		m.forceCIPoll(p.ID)
	}
	writeJSON(w, 200, map[string]bool{"accepted": true})
}

// rejectLegacyCIAction 接收响应和旧请求，无返回值。旧版仅提供运行编号，无法验证仓库和尝试，必须阻止执行。
func rejectLegacyCIAction(w http.ResponseWriter, _ *http.Request) {
	writeErr(w, http.StatusGone, errors.New("请升级客户端，重新预览并确认远端 CI 目标"))
}
