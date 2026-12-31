// 发布用例串行执行同一项目的写操作。每次确认都重新读取 Git 与平台状态，不能靠同步或设备重启触发。
package projects

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"dashbord/modules/projects/domain/release"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/events"
)

// releaseRequest 携带用户选择的完整提交和本机预览。项目归属只能来自当前路由。
type releaseRequest struct {
	release.Plan
	access releaseAccess
	// 请求号只关联一次浏览器操作，不作为执行权限或便携计划标识，旧端省略时仍可发起请求。
	RequestID string `json:"request_id,omitempty"`
	Source    string `json:"source_key"`
	Head      string `json:"head_sha"`
}

// releaseAccess 只随本次调用传递。原请求用于重新解析身份，不进入发布计划、事件、平台负载或回执。
type releaseAccess struct {
	window      platformWindow
	request     *http.Request
	previewOnly bool
}

// current 接收 m（*Module，项目模块），返回当前窗口能否继续，不产生错误。
// 只读范围选择沿用原读取权限。保存计划、核对平台和实际执行都需要本机命令权限。
func (a releaseAccess) current(m *Module) bool {
	return a.request != nil && (a.previewOnly || m.scriptAccessAllowed()) && a.window.current(m, a.request)
}

// guard 接收 ctx（context.Context，发布期限）、m（*Module）、p（*Project，项目快照）和 create（bool，允许创建平台版本）。
// 返回带连接前检查的上下文，无错误。核对入口只允许读取，分页查草稿及写后回读也必须按原身份重新核实。
func (a releaseAccess) guard(ctx context.Context, m *Module, p *Project, create bool) context.Context {
	// 发布沿用已确认操作的总时限。核对入口和没有明确期限的请求都不授予创建权限。
	var expires time.Time
	if create {
		expires, _ = ctx.Deadline()
	}
	return a.window.guard(ctx, m, a.request, p, expires, m.scriptAccessAllowed)
}

// releaseResult 区分已核实步骤与总结果。执行中途停止时保留已完成部分，避免客户端把部分成功视为发布完成。
type releaseResult struct {
	RequestID string   `json:"request_id,omitempty"`
	ProjectID string   `json:"project_id"`
	PlanID    string   `json:"plan_id"`
	Target    string   `json:"target"`
	SHA       string   `json:"sha"`
	OK        bool     `json:"ok"`
	Tag       string   `json:"tag"`
	Steps     []string `json:"steps"`
	Error     string   `json:"error,omitempty"`
	URL       string   `json:"release_url,omitempty"`
}

// verifyReleaseTarget 在 ctx（context.Context）下核对 dir（string）、project（*Project）及 in（releaseRequest）。
// 返回最新的远端配置、平台身份或冲突错误。网络等待前后都要核对实际推送目标，不能信任浏览器给出的地址。
func (m *Module) verifyReleaseTarget(ctx context.Context, dir string, project *Project, in releaseRequest) (*RepoInfo, ResolvedRemote, error) {
	p, err := m.st.GetProject(project.ID)
	if err != nil {
		return nil, ResolvedRemote{}, err
	}
	info, err := gitRepoInfo(ctx, dir)
	if err != nil {
		return nil, ResolvedRemote{}, err
	}
	rr := m.resolveProjectRemote(ctx, p)
	dest := releaseTarget(ctx, dir, p, info, rr)
	if !in.access.current(m) || p.Archived || p.LocalDir != project.LocalDir || dest.source == "" ||
		in.access.window.releaseSource(p.ID, dest.source) != in.Source || dest.target != in.Target ||
		(in.Head != "" && dest.head != in.Head) {
		return nil, rr, errors.New("发布目标、账号、当前分支或 HEAD 已变化，请刷新后重新确认")
	}
	if in.Push && dest.problem != "" {
		return nil, rr, errors.New(dest.problem)
	}
	if in.Push && p.GitAccountID != "" && !matchesReviewRemote(rr, info.Remote) {
		return nil, rr, errors.New("绑定账号与推送仓库不匹配，请核对项目设置")
	}
	if in.Create && (!rr.Capabilities().Releases || !matchesReviewRemote(rr, info.Remote) || rr.Provider == GitProviderGitLab && (in.Draft || in.Prerelease)) {
		return nil, rr, errors.New("平台、账号或发布选项不可用，请重新核对")
	}
	return info, rr, nil
}

// prepareReleaseIntent 接收 ctx（操作上下文）、dir（本机路径）、project（当前项目）和 in（用户确认的预览）。
// 返回已核对的仓库、平台、本机回执或错误。调用方在项目及工作树锁内复用同一组前置条件，保存后仍不执行标签写入。
func (m *Module) prepareReleaseIntent(ctx context.Context, dir string, project *Project, in releaseRequest) (*RepoInfo, ResolvedRemote, releaseReceipt, error) {
	p := in.Plan
	info, rr, err := m.verifyReleaseTarget(ctx, dir, project, in)
	if err != nil {
		return nil, ResolvedRemote{}, releaseReceipt{}, err
	}
	commit, err := runGit(ctx, dir, "--no-replace-objects", "rev-parse", "--verify", p.SHA+"^{commit}")
	if err != nil || strings.TrimSpace(string(commit)) != p.SHA {
		return nil, ResolvedRemote{}, releaseReceipt{}, errors.New("指定的完整提交在本机仓库中不可用")
	}
	key := releaseDigest("projects.release.receipt.v1", p.Target, p.Version)
	before, err := m.st.releaseReceipt(key)
	if err != nil {
		return nil, ResolvedRemote{}, releaseReceipt{}, err
	}
	if before.PlanID != "" {
		// 即使标签指向相同提交，也要检查原计划的归属、版本和目标。允许扩展本机步骤，禁止把远端证据转给仅本机计划。
		prior, err := getReleasePlan(m.st.db, before.PlanID)
		if err != nil || !p.CanContinue(prior, before.Local, before.Remote, before.Platform) {
			return nil, ResolvedRemote{}, releaseReceipt{}, errors.New("同一版本已有其他提交或发布记录，请选择原计划核对")
		}
	}
	// 先拒绝已知冲突，避免将无法执行的同名异提交请求当作合法的待办计划。
	_, actual, err := localReleaseTag(ctx, dir, "refs/tags/"+p.Version)
	if err != nil {
		return nil, ResolvedRemote{}, releaseReceipt{}, err
	}
	if _, err := p.CheckTag(actual, "本地", before.Local); err != nil {
		return nil, ResolvedRemote{}, releaseReceipt{}, err
	}
	// 另一设备可离线登记同名计划。尚无标签时也不能擅自替两个提交选定一个版本，必须改用无冲突版本。
	plans, err := m.st.releasePlans(p.ProjectID)
	if err != nil {
		return nil, ResolvedRemote{}, releaseReceipt{}, err
	}
	for _, other := range plans {
		if other.Target == p.Target && other.Version == p.Version && other.SHA != p.SHA {
			return nil, ResolvedRemote{}, releaseReceipt{}, errors.New("同一目标的版本计划指向不同提交，请改用其他版本号")
		}
	}
	// 检查其他计划期间可能发生切换用户或恢复快照。不要把旧窗口的说明登记到新数据集。
	if ctx.Err() != nil || !in.access.current(m) {
		return nil, ResolvedRemote{}, releaseReceipt{}, errPlatformDispatchDenied
	}
	created, err := m.st.saveReleasePlan(p)
	if err != nil {
		return nil, ResolvedRemote{}, releaseReceipt{}, err
	}
	if created {
		m.changed("已保存版本计划 " + p.Version)
	}
	return info, rr, before, nil
}

// executeRelease 按 ctx（context.Context）、dir（string）、project（*Project）及 in（releaseRequest）执行一次确认。
// 已核实步骤写入 res（*releaseResult），返回首个失败。各步骤独立提交回执，不把项目锁扩大为数据库长事务。
func (m *Module) executeRelease(ctx context.Context, dir string, project *Project, in releaseRequest, res *releaseResult) error {
	p := in.Plan
	info, rr, before, err := m.prepareReleaseIntent(ctx, dir, project, in)
	if err != nil {
		return err
	}
	key := releaseDigest("projects.release.receipt.v1", p.Target, p.Version)
	// 保存计划涉及同步登记，外部 Git 不受项目锁约束。创建标签前重新核对，避免在已切换的工作树落标签。
	if _, _, err := m.verifyReleaseTarget(ctx, dir, project, in); err != nil {
		return err
	}
	// 无参回调在查询标签之后、实际创建前检查授权，无异常，失效时不向 Git 发写命令。
	oid, reused, err := ensureLocalTag(ctx, dir, p, before.Local, func() bool { return in.access.current(m) })
	if err != nil {
		return err
	}
	// 标签创建或复用后再核对对象身份。本机步骤也必须有证据才能留下成功回执。
	proof := releaseProof{project: project, in: in, dir: dir, remote: info.RemoteName, oid: oid, rr: rr}
	if err := m.checkReleaseBinding(ctx, proof); err != nil {
		return err
	}
	if reused {
		res.Steps = append(res.Steps, "已核实并复用本地标签 "+p.Version)
	} else {
		res.Steps = append(res.Steps, "已创建本地标签 "+p.Version)
	}
	current := before
	current.PlanID, current.Local = p.ID(), true
	// 最后一步即使复用了已有标签，也要记录此次成功核实的时间。后续步骤未知时保留原回执时刻。
	if current != before || !p.Push {
		if err := m.st.recordReleaseReceipt(key, before, current); err != nil {
			return errors.New("本地标签已核实，保存回执失败，请重新核对")
		}
	}
	if !p.Push {
		return nil
	}
	cfg, err := m.prepareGitExec(ctx, info.Remote, project.GitAccountID, "", rr.ViaProxy)
	if err != nil {
		return errors.New("无法准备推送凭据，请检查账号和代理配置")
	}
	defer cfg.cleanup()
	// 首次读取和平台回读后复用同一组绑定。不能在中途静默切换凭据去完成原账号发起的请求。
	proof.cfg = cfg
	// 无参数。凭据准备及远端查询后复查本地绑定和标签对象，冲突时返回错误并禁止推送。
	check := func() error { return m.checkReleaseBinding(ctx, proof) }
	if err := check(); err != nil {
		return err
	}
	reused, err = ensureRemoteTag(ctx, dir, info.RemoteName, oid, p, current.Remote, cfg, check)
	if err != nil {
		return err
	}
	if err := check(); err != nil {
		return err
	}
	if reused {
		res.Steps = append(res.Steps, "已核实并复用远端标签")
	} else {
		res.Steps = append(res.Steps, "已推送并核实远端标签")
	}
	if !current.Remote || !p.Create {
		next := current
		next.Remote = true
		if err := m.st.recordReleaseReceipt(key, current, next); err != nil {
			return errors.New("远端标签已核实，保存回执失败，请重新核对")
		}
		current = next
	}
	if !p.Create {
		return nil
	}
	link, reused, err := m.publishVersion(ctx, proof, key, current)
	if err != nil {
		return err
	}
	res.URL = link
	if reused {
		res.Steps = append(res.Steps, "已核实并复用平台版本")
	} else {
		res.Steps = append(res.Steps, "已创建并核实平台版本")
	}
	return nil
}

// readReleaseRequest 接收 w（响应）、r（请求）和 projectID（路由核定的项目），返回规范化请求与是否通过。
// 客户端不能指定其他项目，缺少完整预览时写入参数错误，保存与执行入口均立即停止。
func readReleaseRequest(w http.ResponseWriter, r *http.Request, projectID string) (releaseRequest, bool) {
	var in releaseRequest
	if !decodeProjectRequest(w, r, &in) {
		return in, false
	}
	if in.RequestID != "" {
		if id, err := uuid.Parse(in.RequestID); err != nil || id.String() != in.RequestID || id == uuid.Nil {
			writeErr(w, 400, errors.New("版本请求标识无效，请重新确认"))
			return in, false
		}
	}
	in.ProjectID = projectID
	in.Version, in.Notes = strings.TrimSpace(in.Version), strings.TrimSpace(in.Notes)
	if err := in.Validate(); err != nil {
		writeErr(w, 400, err)
		return in, false
	}
	if in.Source == "" || !reviewSHA.MatchString(in.Head) {
		writeErr(w, 400, errors.New("需要重新确认发布预览"))
		return in, false
	}
	return in, true
}

// handleRelease 接收 r（*http.Request）中用户确认的发布计划，向 w（http.ResponseWriter）写入步骤结果。
// 无返回值。输入错误、并发冲突使用 HTTP 错误，执行中失败返回带步骤和错误的明确失败结果。
func (m *Module) handleRelease(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	window := m.platformWindow(r)
	project, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	in, ok := readReleaseRequest(w, r, project.ID)
	if !ok {
		return
	}
	unlock, ok := m.acquireGitOperation(w, r, project, "release")
	if !ok {
		return
	}
	defer unlock()
	task := events.Task{ID: uuid.NewString(), Kind: "git", Module: "projects", Title: project.Name + " · 发布 " + in.Version, Status: "running", Link: &events.Link{Module: "projects", Tab: project.ID, Ref: "release"}, StartedAt: time.Now().UTC()}
	m.publish(events.TaskEvent(task, true))
	// 浏览器断开时允许已确认的操作写回回执，整体仍受远端超时约束。没有后台重试或重启重放。
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), remoteTimeout)
	defer cancel()
	// 断开浏览器后沿用已授权操作的期限，不能因此绕过切换身份、恢复和停用检查。
	in.access = releaseAccess{window: window, request: r.WithContext(ctx)}
	ctx = in.access.guard(ctx, m, project, in.Create)
	res := releaseResult{RequestID: in.RequestID, ProjectID: project.ID, PlanID: in.Plan.ID(), Target: in.Target, SHA: in.SHA, Tag: in.Version, Steps: []string{}}
	err := m.executeRelease(ctx, dir, project, in, &res)
	fin := time.Now().UTC()
	task.FinishedAt = &fin
	if err != nil {
		task.Status = "error"
		res.Error = err.Error()
		task.Message = strings.Join(append(res.Steps, res.Error), "，")
	} else {
		res.OK = true
		task.Status = "success"
		task.Message = strings.Join(res.Steps, "，")
	}
	m.publish(events.TaskEvent(task, false))
	// 失败时也可能已经写入本地标签、远端标签或待核对的平台回执。重新读取事实，不能只监听计划创建。
	m.changed("版本操作已结束，请核对本机发布记录")
	if in.Push && len(res.Steps) >= 2 {
		m.forceCIPoll(project.ID)
	}
	writeJSON(w, http.StatusOK, res)
}
