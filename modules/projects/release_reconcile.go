// 发布中断后只核对已有平台请求。此入口没有创建标签、推送、创建平台版本或补登记计划的调用路径。
package projects

import (
	"context"
	"errors"
	"net/http"
	"time"
)

// reconcileRelease 接收 ctx（限时上下文）、project（可见项目）、dir（工作树）、id（不可变计划标识）与 access（releaseAccess，本次核对身份）。
// 返回核对或回执更新错误。只有本机标签与远端标签都曾确认、平台请求仍待核对的原计划可以进入。
// 任务发出后用户可能已经切换分支，核对只认原标签与完整提交，不要求当前 HEAD 等于旧预览。
func (m *Module) reconcileRelease(ctx context.Context, project *Project, dir, id string, access releaseAccess) error {
	plan, err := getReleasePlan(m.st.db, id)
	if err != nil || plan.ProjectID != project.ID || !plan.Create {
		return errors.New("原平台发布计划不可用，请刷新记录")
	}
	key := releaseDigest("projects.release.receipt.v1", plan.Target, plan.Version)
	before, err := m.st.releaseReceipt(key)
	if err != nil || before.PlanID != id || plan.Progress(before.Local, before.Remote, before.Platform) != "pending" {
		return errors.New("本机没有该计划的待核对请求，请刷新记录")
	}
	// 浏览器只提供计划标识，不可传入外发地址、凭据、版本说明或待写入的回执状态。
	info, err := gitRepoInfo(ctx, dir)
	if err != nil {
		return errors.New("无法读取本机仓库，请核对项目目录")
	}
	rr := m.resolveProjectRemote(ctx, project)
	dest := releaseTarget(ctx, dir, project, info, rr)
	in := releaseRequest{Plan: plan, Source: access.window.releaseSource(project.ID, dest.source), access: access}
	if _, current, err := m.verifyReleaseTarget(ctx, dir, project, in); err != nil || current != rr {
		return errors.New("当前仓库或平台账号与发布目标不符，请核对后重试")
	}
	oid, sha, err := localReleaseTag(ctx, dir, "refs/tags/"+plan.Version)
	if err != nil || oid == "" || sha != plan.SHA {
		return errors.New("本地标签不存在或提交已变化，请人工核对")
	}
	endpoint, err := m.platformRepoEndpoint(rr)
	if err != nil {
		return errors.New("无法确认当前平台仓库")
	}
	// 查询失败或暂不可见都不能说明原请求未受理。即使平台明确返回不存在也不能解除占位或再次创建。
	_, found, err := m.lookupRelease(ctx, rr, endpoint+"/releases", plan)
	if err != nil {
		return err
	}
	if !found {
		return errors.New("平台暂未查到该版本，请核对草稿及访问权限，原请求仍待核实")
	}
	cfg, err := m.prepareGitExec(ctx, info.Remote, project.GitAccountID, "", rr.ViaProxy)
	if err != nil {
		return errors.New("无法准备只读标签查询，请检查账号或代理")
	}
	defer cfg.cleanup()
	proof := releaseProof{project: project, in: in, dir: dir, remote: info.RemoteName, oid: oid, rr: rr, cfg: cfg}
	return m.completePlatformReceipt(ctx, proof, before)
}

// handleReconcileRelease 接收 w（响应）和 r（原计划标识），无返回值。使用已有项目和工作树互斥，
// 与写入共用占用范围。断开或超时取消查询，不排队重试；若本机刚好已经提交，刷新本机记录即可核对。
func (m *Module) handleReconcileRelease(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	access := releaseAccess{window: m.platformWindow(r), request: r}
	project, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	var input struct {
		ID string `json:"id"`
	}
	if !decodeProjectRequest(w, r, &input) {
		return
	}
	if len(input.ID) != 64 || !reviewSHA.MatchString(input.ID) {
		writeErr(w, http.StatusBadRequest, errors.New("需要有效的原计划标识"))
		return
	}
	unlock, ok := m.acquireGitOperation(w, r, project, "核对发布结果")
	if !ok {
		return
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	ctx = access.guard(ctx, m, project, false)
	if err := m.reconcileRelease(ctx, project, dir, input.ID, access); err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	m.changed("已核对平台版本和标签，更新本机发布回执")
	writeJSON(w, http.StatusOK, map[string]string{"id": input.ID, "platform": "done"})
}
