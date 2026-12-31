// 批量操作的单仓执行。执行全程持有项目和公共仓库执行权，结束后按本地或远端事实生成结果，未知状态不能直接重试。
package projects

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"dashbord/modules/projects/domain/repository"
)

// runRepoBatch 接收 ctx（独立于浏览器的上下文）、p（项目）、choice（批准动作）、plan（核实后的计划）与 key（票据）。
// 返回单仓结果，运行失败不泄露底层命令输出。启动成功不等于测试成功，必须等待进程退出才允许同仓下一个步骤。
func (m *Module) runRepoBatch(ctx context.Context, p *Project, choice repoBatchChoice, plan repoBatchPlan, key string) repoBatchResult {
	// 取仓库锁、读取工作树和检测程序期间都可能停用项目。未开始的操作只登记跳过，不自动恢复。
	if !m.batchAuthorized(choice.access) {
		return repoBatchResult{ID: p.ID, Outcome: "skipped", Message: errBatchRevoked.Error()}
	}
	res := repoBatchResult{ID: p.ID, Outcome: "success"}
	switch choice.Action {
	case repository.BatchTest, repository.BatchBuild:
		plan.script.batchAccess = choice.access
		run, err := m.startScript(p, plan.Root, plan.script)
		if errors.Is(err, errBatchRevoked) {
			return repoBatchResult{ID: p.ID, Outcome: "skipped", Message: err.Error()}
		}
		if err != nil {
			return repoBatchResult{ID: p.ID, Outcome: "failed", Message: "命令未启动，请检查目录、端口或已有进程"}
		}
		res.Run = run.ID
		m.repoBatches.record(key, repoBatchResult{ID: p.ID, Run: run.ID, Outcome: "running"})
		<-run.done
		status := run.snapshot()
		if status.Status == "cancelled" {
			res.Outcome, res.Message = "skipped", "命令已由用户停止"
		} else if status.Status != "success" {
			res.Outcome, res.Message = "failed", "命令退出码 "+strconv.Itoa(status.ExitCode)+"，请在项目命令页查看输出"
		}
	case repository.BatchOpen:
		if err := launchDetached(plan.opener, plan.Root); err != nil {
			res.Outcome, res.Message = "unconfirmed", "未能确认应用是否打开，请在本机核对"
		}
	case repository.BatchSwitch:
		// 固定到已有本地分支，不覆盖忽略文件。外部工具可能在最后一刻移动引用，结束后仍须检查目标提交。
		_, err := runGit(ctx, plan.Root, plan.gitArgs...)
		if !m.batchAuthorized(choice.access) {
			return repoBatchResult{ID: p.ID, Outcome: "unconfirmed", Message: "切换命令已发出，权限变化后请核对实际分支"}
		}
		checked, readErr := gitStatus(ctx, plan.Root)
		switch {
		case readErr != nil || checked.Dirty():
			res.Outcome, res.Message = "unconfirmed", "切换后状态不可核实，请检查本机改动"
		case err == nil && checked.Branch == plan.Target && checked.HeadSHA == plan.To:
			res.Message = "已切换到 " + plan.Target
		case err != nil && checked.Branch == plan.Branch && checked.HeadSHA == plan.Head:
			res.Outcome, res.Message = "failed", "未切换分支，请检查本机文件和其他工作树"
		default:
			res.Outcome, res.Message = "unconfirmed", "切换后分支或提交不符，请手动核对"
		}
	case repository.BatchPush, repository.BatchFetch:
		res = m.runBatchRemote(ctx, p, choice, plan, "")
	default:
		return repoBatchResult{ID: p.ID, Outcome: "skipped", Message: "不支持的操作"}
	}
	// 已有进程退出状态或远端回执可以保留，但失去权限后不能再启动 Git 刷新或提供失败重试。
	if !m.batchAuthorized(choice.access) {
		if res.Outcome == "failed" {
			res.Outcome, res.Message = "unconfirmed", "执行期间权限已变化，请核对实际结果"
		}
		return res
	}
	// 仓库或账号在命令期间换绑后，旧操作可能已经生效。此时只保留运行号供核对，不允许按失败重试。
	refresh, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	remote := choice.Action == repository.BatchPush || choice.Action == repository.BatchFetch
	fresh := m.batchCurrent(refresh, p.ID, plan.identity, remote)
	if fresh == nil {
		res.Outcome, res.Message = "unconfirmed", "项目、账号或工作树已变化，请核对原仓库和运行记录"
		return res
	}
	// 只更新本机 Git 投影，不改绑远端或选择默认分支。脚本和打开目录不依赖额外的状态扫描。
	if !choice.Action.Script() && choice.Action != repository.BatchOpen && m.batchStatus(refresh, fresh) == nil {
		res.Outcome, res.Message = "unconfirmed", "无法核对写后状态，请刷新并检查原工作树"
	}
	return res
}

// batchRemoteHead 输入 ctx（限时上下文）、plan（已确认的远端和完整分支名）及 cfg（临时认证环境），返回精确远端提交或错误。
// 无法核实远端时不能把丢失的推送回执误当成失败，也不能用本地跟踪引用代替实时结果。
func batchRemoteHead(ctx context.Context, plan repoBatchPlan, cfg *gitExecConfig) (string, error) {
	out, err := runRemoteArgs(ctx, plan.Root, "ls-remote", cfg, []string{"ls-remote", "--refs", "--exit-code", "--", plan.remote, plan.ref})
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		sha, ref, ok := strings.Cut(line, "\t")
		if ok && ref == plan.ref && validSHA(sha) == nil {
			return sha, nil
		}
	}
	return "", errors.New("未能确认远端分支")
}

// runBatchRemote 输入 ctx（任务上下文）、p（已锁项目）、choice（抓取或推送）、plan（现场证据）和 check（可选的本机检查运行号），返回单仓结果。
// 只在执行时解析本机凭据。抓取限制在跟踪引用，推送禁止强推、镜像、自动标签及递归子模块，失败不自动重发。
func (m *Module) runBatchRemote(ctx context.Context, p *Project, choice repoBatchChoice, plan repoBatchPlan, check string) repoBatchResult {
	ctx, cancel := context.WithTimeout(ctx, remoteTimeout)
	defer cancel()
	res := repoBatchResult{ID: p.ID, Outcome: "failed"}
	revoked := repoBatchResult{ID: p.ID, Outcome: "skipped", Message: errBatchRevoked.Error()}
	// 无参复核函数返回当前操作能否继续，无错误。普通批量操作沿用原授权，单仓推送还要核对
	// 选用检查的原用户与脚本权限。这里仅检查归属，已消费的回执不能再次用于发起推送。
	authorized := func() bool {
		return m.batchAuthorized(choice.access) && (check == "" || m.localCICurrent(ctx, m.localCIRun(p.ID, check, "push")))
	}
	if !authorized() {
		return revoked
	}
	viaProxy := false
	if p.GitAccountID != "" && p.GitAccountID != BuiltinGitHubAccountID {
		account, err := m.st.GetGitAccount(p.GitAccountID)
		if err != nil {
			res.Message = "本机 Git 账号不可用"
			return res
		}
		viaProxy = account.ViaProxy
	}
	cfg, err := m.prepareGitExec(ctx, plan.address, p.GitAccountID, "", viaProxy)
	if err != nil {
		res.Message = "无法取得本机认证配置"
		return res
	}
	defer cfg.cleanup()
	if !authorized() {
		return revoked
	}
	// 代理或凭据准备可能等待。真正连接远端前重新读取账号版本与实际地址，防止按旧授权访问新目标。
	address, addressErr := runGit(ctx, plan.Root, "remote", "get-url", "--all", "--", plan.remote)
	if addressErr != nil || strings.TrimSuffix(string(address), "\n") != plan.address || m.batchCurrent(ctx, p.ID, plan.identity, true) == nil {
		if ctx.Err() == nil {
			m.invalidateLocalCI(ctx, p.ID, check, "push", "")
		}
		res.Outcome, res.Message = "skipped", "仓库或账号已变化，请重新预览"
		return res
	}
	if !authorized() {
		return revoked
	}
	if choice.Action == repository.BatchFetch {
		_, err = runRemoteArgs(ctx, plan.Root, "fetch", cfg, plan.gitArgs)
		if err == nil {
			res.Outcome, res.Message = "success", "已更新远端跟踪引用"
		} else if ctx.Err() != nil {
			res.Outcome, res.Message = "unconfirmed", "抓取超时，请检查跟踪引用"
		} else {
			res.Message = "抓取未完成，请检查连接和账号"
		}
		return res
	}
	head, err := batchRemoteHead(ctx, plan, cfg)
	if !authorized() {
		return revoked
	}
	if err != nil {
		res.Message = "无法读取远端分支，尚未推送"
		return res
	}
	if head != plan.To {
		// 已观测到上游偏离检查时的目标，后续即使远端被移回原提交也必须重新检查。
		m.invalidateLocalCI(ctx, p.ID, check, "push", "")
		res.Outcome, res.Message = "skipped", "远端已变化，请先抓取并核对"
		return res
	}
	// 远端查询期间本机分支、绑定或账号都可能变化，写入前重新取证。即使外部继续移动 HEAD，也只能发送预览中的提交。
	fresh, err := m.st.GetProject(p.ID)
	if err != nil || !fresh.UpdatedAt.Equal(p.UpdatedAt) || fresh.LocalDir != p.LocalDir {
		if err == nil {
			m.invalidateLocalCI(ctx, p.ID, check, "push", "")
		}
		res.Outcome, res.Message = "skipped", "项目已变化，尚未推送"
		return res
	}
	current, err := m.inspectRepoBatch(ctx, fresh, choice)
	before, e1 := plan.fingerprint(p, choice)
	after, e2 := current.fingerprint(fresh, choice)
	if err != nil || e1 != nil || e2 != nil || before != after {
		if ctx.Err() == nil {
			m.invalidateLocalCI(ctx, p.ID, check, "push", "")
		}
		res.Outcome, res.Message = "skipped", "推送前现场已变化，请重新核对"
		return res
	}
	// 远端探测可能耗时。单仓启用检查时，在发送已批准的固定提交前最后复核并消费一次回执。
	if check != "" {
		verified, e := m.verifyLocalCI(ctx, fresh, check, "push", "", true)
		if e != nil || verified.check.Operation != before {
			res.Outcome, res.Message = "skipped", "推送前检查不再有效，请重新检查"
			return res
		}
	}
	// 查询远端、重新取证和验证本机检查均可能跨过停用。最后一次核对覆盖这段等待，
	// 已送出的推送无法撤回，失去权限后不得再连接远端查询，也不能把它标记为未执行。
	if !authorized() {
		return revoked
	}
	_, pushErr := runRemoteArgs(ctx, plan.Root, "push", cfg, plan.gitArgs)
	if !authorized() {
		return repoBatchResult{ID: p.ID, Outcome: "unconfirmed", Message: "推送已发出，权限变化后请核对远端实际提交"}
	}
	actual, readErr := batchRemoteHead(ctx, plan, cfg)
	switch {
	case readErr == nil && actual == plan.Head:
		res.Outcome, res.Message = "success", "远端已指向确认的提交"
	case pushErr != nil && readErr == nil && actual == plan.To:
		res.Message = "远端仍在原提交，请检查分支保护或账号权限"
	default:
		res.Outcome, res.Message = "unconfirmed", "请核对远端实际提交，禁止直接重试"
	}
	return res
}
