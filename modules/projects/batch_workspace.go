// 批量操作的确认只绑定本机本次看到的仓库。设备目录、账号版本与批准证据不写入项目或同步、备份。
package projects

import (
	"context"
	"time"
)

// batchIdentity 接收 p（*Project，项目快照）、root、common、meta（string，已解析的三个目录）及 remote（bool，是否使用远端）。
// 返回本机目录和账号绑定摘要或状态冲突。账号独立更新，不依赖项目更新时间反映凭据轮换。只读账号版本，不在 Git 执行期间持有数据库事务。
func (m *Module) batchIdentity(p *Project, root, common, meta string, remote bool) (string, error) {
	if p.Archived || !standardGitWorkspace() {
		return "", errBatchChanged
	}
	ids, err := gitDirectoryIDs(root, common, meta)
	if err != nil {
		return "", err
	}
	var version time.Time
	if remote && p.GitAccountID != "" && p.GitAccountID != BuiltinGitHubAccountID {
		account, err := m.st.GetGitAccount(p.GitAccountID)
		if err != nil || account == nil {
			return "", errBatchChanged
		}
		version = account.UpdatedAt
	}
	return partialDigest(p.ID, p.UpdatedAt, p.LocalDir, p.RepoRemote, p.GitAccountID, version, root, common, meta, ids)
}

// batchCurrent 接收 ctx（限时上下文）、id（string，项目）、expected（string，预览摘要）和 remote（bool，是否使用远端）。
// 返回仍绑定原目录的项目，否则返回空。长命令前后重新定位当前工作树，不能把同路径的新仓库当成成功回执或可重试的失败项。
func (m *Module) batchCurrent(ctx context.Context, id, expected string, remote bool) *Project {
	p, err := m.st.GetProject(id)
	if err != nil || p.Archived || ctx.Err() != nil {
		return nil
	}
	root, common, err := gitWriteScope(ctx, expandHome(p.LocalDir))
	if err != nil {
		return nil
	}
	meta, err := workspacePath(ctx, root, "--absolute-git-dir")
	if err != nil {
		return nil
	}
	actual, err := m.batchIdentity(p, root, common, meta, remote)
	if err != nil || actual != expected || ctx.Err() != nil {
		return nil
	}
	return p
}

// batchStatus 接收 ctx（context.Context，写后核对期限）和 p（*Project，已复核的原项目），返回原工作树的新快照。
// 项目改绑、并发刷新抢先提交或扫描失败均返回空。复用只读检查的条件更新，不在执行 Git 时持有数据库事务，
// 不更新项目远端或默认分支。只有缓存提交成功后，才沿用既有流程登记新提交与任务的关联。
func (m *Module) batchStatus(ctx context.Context, p *Project) *GitSnapshot {
	targets, err := m.st.checkTargets(ctx, p.ID, 0)
	if err != nil || len(targets) != 1 {
		return nil
	}
	target := targets[0]
	if target.archived || target.dir != p.LocalDir || !target.activity.Edited.Equal(p.UpdatedAt) {
		return nil
	}
	target.statusOnly = true
	result := m.checkRepository(ctx, target)
	if result.State != "ok" || result.status == nil || !result.status.IsRepo {
		return nil
	}
	return &result.status.GitSnapshot
}
