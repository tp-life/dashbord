// 远端作业日志只在本次请求中保留。展示与选段诊断共用仓库校验和完整脱敏版本，不写入同步、备份或本机数据库。
package projects

import (
	"context"
	"errors"
	"strconv"
)

var errCILogChanged = errors.New("作业日志或当前账号已变化，请刷新运行并重新选择")

// ciLogSnapshot 的版本只绑定非敏感来源标识和已过滤内容。账号和凭据始终留在请求内，不纳入返回的摘要。
type ciLogSnapshot struct {
	Log       string `json:"log"`
	Truncated bool   `json:"truncated"`
	Revision  string `json:"revision"`
}

// currentLogSource 接收 ctx（请求上下文）、project（当前项目）、source（列表来源）和 before（平台读取前的授权）。
// 返回项目、绑定和凭据是否仍一致。只读查询不持有跨网络事务或锁，查询失败、回收或切换身份时丢弃迟到结果。
func (m *Module) currentLogSource(ctx context.Context, project, source string, before ResolvedRemote) bool {
	if ctx.Err() != nil {
		return false
	}
	current, err := m.st.GetProject(project)
	if err != nil {
		return false
	}
	after, err := m.ciTarget(ctx, current, source)
	return err == nil && ctx.Err() == nil && after.Token == before.Token && after.TokenSource == before.TokenSource && after.ViaProxy == before.ViaProxy
}

// readJobSnapshot 接收 ctx（请求上下文）、p（授权项目）、source（运行列表来源）和 job（正整数作业号）。
// 返回脱敏日志、仅用于当前请求复核的授权及错误。网络中断只返回安全提示，不重试、切换身份或记录上游正文。
func (m *Module) readJobSnapshot(ctx context.Context, p *Project, source string, job int64) (ciLogSnapshot, ResolvedRemote, error) {
	var out ciLogSnapshot
	rr, err := m.ciTarget(ctx, p, source)
	if err != nil || job <= 0 || p.GitAccountID != "" && rr.AccountID != p.GitAccountID {
		return out, ResolvedRemote{}, errCILogChanged
	}
	var text string
	var cut bool
	if rr.Provider == GitProviderGitLab {
		text, cut, err = m.gitlabJobLog(ctx, rr, job)
	} else {
		var gh *githubClient
		gh, err = m.githubClientFor(ctx, rr)
		if err == nil {
			text, cut, err = gh.jobLog(ctx, rr.RepoPath, job)
		}
	}
	if err != nil {
		return out, ResolvedRemote{}, errors.New("无法读取日志，请核对平台权限、作业状态和保留期限")
	}
	if !m.currentLogSource(ctx, p.ID, source, rr) {
		return out, ResolvedRemote{}, errCILogChanged
	}
	// 未选中的行也参与版本。上游追加或改写内容时不能把旧行号解释到新的快照中。
	out = ciLogSnapshot{Log: text, Truncated: cut, Revision: releaseDigest("projects.ci.log.v1", source, strconv.FormatInt(job, 10), strconv.FormatBool(cut), text)}
	return out, rr, nil
}
