// 版本回执属于项目模块的本机执行证据。远端版本与标签分别核对，查询阶段不占用数据库事务。
package projects

import (
	"context"
	"errors"
)

// releaseProof 只在一次请求内携带最初核对过的仓库、账号、本地标签对象和临时 Git 配置。
// 其中包含本机路径与凭据，禁止序列化、写入日志、备份或同步。临时配置由请求发起者负责释放。
type releaseProof struct {
	project          *Project
	in               releaseRequest
	dir, remote, oid string
	rr               ResolvedRemote
	cfg              *gitExecConfig
}

// checkReleaseBinding 接收 ctx（请求期限）和 proof（调用开始时的快照），返回目标、账号或标签漂移错误。
// 附注标签即使解引用到相同提交，标签对象本身被替换也需要重新确认，防止误认用户原先选择的签名或说明。
func (m *Module) checkReleaseBinding(ctx context.Context, proof releaseProof) error {
	info, rr, err := m.verifyReleaseTarget(ctx, proof.dir, proof.project, proof.in)
	if err != nil || rr != proof.rr || info.RemoteName != proof.remote {
		return errors.New("核对期间发布目标或账号发生变化，请刷新后重试")
	}
	actual, sha, err := localReleaseTag(ctx, proof.dir, "refs/tags/"+proof.in.Version)
	if err != nil || actual == "" || actual != proof.oid || sha != proof.in.SHA {
		return errors.New("查询期间本地标签已变化，请重新核对")
	}
	return ctx.Err()
}

// checkReleaseTags 接收 ctx（请求期限）和 proof（首次核对结果），返回标签、仓库或网络错误。
// 慢查询前先确认凭据仍指向原目标，查询结束后再次检查同一组本机事实，不根据本地远端跟踪引用推断成功。
func (m *Module) checkReleaseTags(ctx context.Context, proof releaseProof) error {
	if err := m.checkReleaseBinding(ctx, proof); err != nil {
		return err
	}
	sha, err := remoteReleaseTag(ctx, proof.dir, proof.remote, "refs/tags/"+proof.in.Version, proof.cfg)
	if err != nil {
		return err
	}
	if _, err := proof.in.CheckTag(sha, "远端", true); err != nil {
		return err
	}
	return m.checkReleaseBinding(ctx, proof)
}

// completePlatformReceipt 接收 ctx（请求期限）、proof（平台内容已一致的请求）及 before（原本机回执）。
// 返回终检或条件写入错误。失败时保留此前证据，尤其是未决请求，决不能先写成功再报告标签冲突。
func (m *Module) completePlatformReceipt(ctx context.Context, proof releaseProof, before releaseReceipt) error {
	if err := m.checkReleaseTags(ctx, proof); err != nil {
		return err
	}
	return m.st.updatePlatformReceipt(ctx, proof.project, proof.in.Plan, before, "done")
}
