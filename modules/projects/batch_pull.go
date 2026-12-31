// 批量快进把每次授权绑定到本机工作树、实际跟踪引用和两个完整提交。远端有更新时停在抓取，不自动扩大合入范围。
package projects

import (
	"context"
	"crypto/rand"
	"path/filepath"
	"strings"

	"dashbord/modules/projects/domain/repository"
)

// pullPreview 只返回可核对的本机目录、目标提交、仓库分组和预览摘要。远端原始地址可能含凭据，不能出现在回执。
type pullPreview struct {
	Root     string `json:"root"`
	To       string `json:"to"`
	Group    string `json:"group"`
	Proof    string `json:"proof"`
	access   string // 仅用于当前请求内复核，客户端只能看到包含该周期的摘要。
	identity string
	address  string
	remote   string
	ref      string
}

// inspectPull 接收 ctx（取消上下文）、p（项目快照）和 t（列表基线），返回真实工作树计划或状态变化错误。
// 只读本地 Git，不连接远端。相同的落后数量仍可能对应不同提交，因此必须解析完整上游及其传输配置。
func (m *Module) inspectPull(ctx context.Context, p *Project, t batchTarget) (*pullPreview, error) {
	access := m.batchAccess()
	if access == "" {
		return nil, errBatchRevoked
	}
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	root, common, err := gitWriteScope(ctx, expandHome(p.LocalDir))
	if err != nil {
		return nil, errBatchChanged
	}
	st, err := gitStatus(ctx, root)
	if err != nil || !t.matchesPull(p, &st.GitSnapshot) {
		return nil, errBatchChanged
	}
	meta, err := workspacePath(ctx, root, "--absolute-git-dir")
	if err != nil || checkGitSequence(meta) != nil {
		return nil, errBatchChanged
	}
	raw, err := runGit(ctx, root, "rev-parse", "--verify", "@{upstream}^{commit}")
	if err != nil {
		return nil, errBatchChanged
	}
	to := strings.TrimSpace(string(raw))
	if validSHA(to) != nil || to == t.Head {
		return nil, errBatchChanged
	}
	if _, err = runGit(ctx, root, "--no-replace-objects", "merge-base", "--is-ancestor", t.Head, to); err != nil {
		return nil, errBatchChanged
	}
	// 只处理一个明确的分支上游，禁止合入多个来源、带选项的远端或根据名称猜测目标。
	prefix := "branch." + t.Branch + "."
	remoteRaw, err := runGit(ctx, root, "config", "--get-all", prefix+"remote")
	if err != nil {
		return nil, errBatchChanged
	}
	mergeRaw, err := runGit(ctx, root, "config", "--get-all", prefix+"merge")
	if err != nil {
		return nil, errBatchChanged
	}
	remote, ref := strings.TrimSuffix(string(remoteRaw), "\n"), strings.TrimSuffix(string(mergeRaw), "\n")
	if remote == "" || strings.HasPrefix(remote, "-") || strings.ContainsAny(remote, "\r\n") || !strings.HasPrefix(ref, "refs/heads/") || strings.ContainsAny(ref, "\r\n:") {
		return nil, errBatchChanged
	}
	identity, err := m.batchIdentity(p, root, common, meta, remote != ".")
	if err != nil {
		return nil, err
	}
	var address string
	if remote != "." {
		raw, err := runGit(ctx, root, "remote", "get-url", "--all", "--", remote)
		address = strings.TrimSuffix(string(raw), "\n")
		if err != nil || address == "" || strings.ContainsAny(address, "\r\n") {
			return nil, errBatchChanged
		}
		// 只有与项目绑定匹配的远端才可使用项目账号。本地分支上游不准备凭据，也不访问网络。
		binding, err := repository.ParseBinding(address)
		if err != nil && (!filepath.IsAbs(address) || p.GitAccountID != "") {
			return nil, errBatchChanged
		}
		if p.GitAccountID != "" && !binding.Matches(p.RepoRemote, "") {
			return nil, errBatchChanged
		}
	}
	group, err := partialDigest(common)
	if err != nil {
		return nil, err
	}
	// 项目和上游未变时，不同轮次的预览也必须能区分。确认和抓取后只复用本轮随机标识，重新计算整个摘要。
	round, _, supplied := strings.Cut(t.PullProof, ".")
	if !supplied {
		round = rand.Text()
	} else if len(round) < 16 || len(round) > 64 {
		return nil, errBatchChanged
	}
	// 随机轮次由客户端回传，不能单独证明签发时的授权仍有效。再绑定本机周期，
	// 即使所有分支和项目版本未变，模块停用或进程重启前的预览也必须重新确认。
	if !m.batchAuthorized(access) {
		return nil, errBatchRevoked
	}
	proof, err := partialDigest(access, round, identity, t.Branch, t.Upstream, t.Head, t.Behind, to, remote, ref, address)
	if err != nil {
		return nil, err
	}
	return &pullPreview{Root: root, To: to, Group: group, Proof: round + "." + proof, access: access, identity: identity, address: address, remote: remote, ref: ref}, nil
}

// fastForwardPull 接收 ctx（执行上下文）、p（已锁项目）、t（批准目标）、plan（预览）与 cfg（可选认证），返回抓取、状态漂移或快进错误。
// 只抓取指定上游，再复核 FETCH_HEAD 和本机状态。最终按完整对象号快进，禁止自动储藏和覆盖被忽略的本机文件。
func (m *Module) fastForwardPull(ctx context.Context, p *Project, t batchTarget, plan *pullPreview, cfg *gitExecConfig) error {
	ctx, cancel := context.WithTimeout(ctx, remoteTimeout)
	defer cancel()
	if !m.batchAuthorized(plan.access) {
		return errBatchRevoked
	}
	if plan.remote != "." {
		// 代理和凭据准备期间可能切换仓库或改绑账号，重新核对后再让 Git 连接实际远端。
		address, err := runGit(ctx, plan.Root, "remote", "get-url", "--all", "--", plan.remote)
		if err != nil || strings.TrimSuffix(string(address), "\n") != plan.address || m.batchCurrent(ctx, p.ID, plan.identity, true) == nil {
			return errBatchChanged
		}
		if !m.batchAuthorized(plan.access) {
			return errBatchRevoked
		}
		_, err = runRemoteArgs(ctx, plan.Root, "fetch", cfg, []string{"fetch", "--no-tags", "--no-prune", "--no-recurse-submodules", "--", plan.remote, plan.ref})
		// 已发出的抓取可能更新跟踪引用。撤权后禁止继续合入，交由用户检查原仓库。
		if !m.batchAuthorized(plan.access) {
			return errBatchRevoked
		}
		if err != nil {
			return err
		}
		fetched, err := runGit(ctx, plan.Root, "rev-parse", "--verify", "FETCH_HEAD^{commit}")
		if err != nil || strings.TrimSpace(string(fetched)) != plan.To {
			return errBatchChanged
		}
	}
	// 抓取可能耗时数分钟。用独立短查询检查项目是否已归档、换绑或修改账号，不持有事务等待网络。
	fresh, err := m.st.GetProject(p.ID)
	if err != nil || fresh.LocalDir != p.LocalDir {
		return errBatchChanged
	}
	current, err := m.inspectPull(ctx, fresh, t)
	if !m.batchAuthorized(plan.access) {
		return errBatchRevoked
	}
	if err != nil || current.Proof != plan.Proof {
		return errBatchChanged
	}
	_, err = runGit(ctx, plan.Root, "--no-replace-objects", "merge", "--ff-only", "--no-autostash", "--no-overwrite-ignore", plan.To)
	return err
}
