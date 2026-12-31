// 发布用 Git 适配器。只允许新建标签，按完整对象推送，网络错误不能被解释成标签不存在。
package projects

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"dashbord/modules/projects/domain/release"
)

// releaseDestination 分离便携的目标仓库标识和只在本次确认中使用的本机路径、账号摘要。
type releaseDestination struct{ source, target, problem, branch, head string }

// 发布预览只在当前进程有效。独立随机密钥不写入配置、备份或同步，浏览器不能据返回值离线推断凭据。
var releasePreviewKey = []byte(rand.Text())

// releaseDigest 对 parts（...string，按位置区分的目标字段）计算摘要，返回十六进制字符串，无异常。
func releaseDigest(parts ...string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(parts, "\x00"))))
}

// releaseTarget 在 ctx（context.Context）下检查 dir（string）、p（*Project）、info（*RepoInfo）和 rr（ResolvedRemote）。
// 返回 releaseDestination，读取失败或目的地不唯一时 problem 非空。本机路径及认证地址不进入便携计划。
func releaseTarget(ctx context.Context, dir string, p *Project, info *RepoInfo, rr ResolvedRemote) releaseDestination {
	d := releaseDestination{target: releaseDigest("projects.release.target.v1", p.ID, info.Remote)}
	var fetch, push string
	if info.RemoteName == "" {
		d.problem = "没有可推送的远端"
	} else {
		f, err := runGit(ctx, dir, "remote", "get-url", "--", info.RemoteName)
		u, perr := runGit(ctx, dir, "remote", "get-url", "--push", "--all", "--", info.RemoteName)
		fetch, push = strings.TrimSpace(string(f)), strings.TrimSpace(string(u))
		// 读取地址与推送地址不同会让 ls-remote 的证据失效。多个推送目标也不能用一次确认代替。
		if err != nil || perr != nil || push == "" || strings.ContainsAny(push, "\n\r") || push != fetch || p.RepoRemote != info.Remote {
			d.problem = "推送地址不唯一或与查询地址不一致，请核对 Git 远端配置"
		}
	}
	// 文件型远端不能经净化后退化成同一空地址。只保留不可逆目标摘要，避免更换目录后误选另一仓库的计划。
	if info.Remote == "" && fetch != "" {
		d.target = releaseDigest("projects.release.local.v1", p.ID, fetch)
	}
	// 便携仓库标识保持不变。即使同一路径换成相同提交的另一份克隆，旧的本机执行预览也必须过期。
	root, common, err := gitWriteScope(ctx, dir)
	if err != nil {
		d.problem = "无法核对本机工作树，请重新绑定后预览"
		return d
	}
	ids, err := gitDirectoryIDs(root, common)
	if err != nil {
		d.problem = "无法核对本机目录身份，请刷新后预览"
		return d
	}
	// 两个分支可以指向同一提交。将完整引用与 HEAD 一起绑定本机预览，不能只相信页面传回的提交。
	// 游离状态的符号名是 HEAD，界面与 Git 状态接口都用空分支名表示。非分支引用或不完整响应一律拒绝。
	raw, err := runGit(ctx, root, "--no-replace-objects", "rev-parse", "HEAD", "--symbolic-full-name", "HEAD")
	head, ref, found := strings.Cut(strings.TrimSuffix(string(raw), "\n"), "\n")
	if err != nil || !found || !reviewSHA.MatchString(head) || strings.ContainsAny(ref, "\r\n") ||
		(ref != "HEAD" && (!strings.HasPrefix(ref, "refs/heads/") || ref == "refs/heads/")) {
		d.problem = "无法核对当前分支和 HEAD，请刷新后预览"
		return d
	}
	d.head = head
	if ref != "HEAD" {
		d.branch = strings.TrimPrefix(ref, "refs/heads/")
	}
	// 本机账号的凭据、代理与仓库地址均可能独立变化。只向页面发送带密钥的摘要，不回显认证信息。
	mac := hmac.New(sha256.New, releasePreviewKey)
	mac.Write([]byte(releaseDigest("projects.release.preview.v3", d.target, dir, root, common, fmt.Sprint(ids), head, ref,
		info.RemoteName, fetch, push, p.GitAccountID, rr.AccountID, rr.Provider, rr.BaseURL, rr.RepoPath,
		rr.Username, rr.TokenSource, rr.Token, fmt.Sprint(rr.ViaProxy))))
	d.source = fmt.Sprintf("%x", mac.Sum(nil))
	return d
}

// localReleaseTag 在 ctx（context.Context）内读取 dir、ref（string）对应的本地标签。
// 返回标签对象、逐层解引用的提交以及错误。仅精确引用不存在才返回两个空串，树和损坏对象均拒绝。
func localReleaseTag(ctx context.Context, dir, ref string) (string, string, error) {
	out, err := runGit(ctx, dir, "for-each-ref", "--format=%(objectname) %(refname)", ref)
	if err != nil {
		return "", "", err
	}
	for _, line := range strings.Split(string(out), "\n") {
		oid, name, _ := strings.Cut(line, " ")
		if name != ref {
			continue
		}
		commit, err := runGit(ctx, dir, "--no-replace-objects", "rev-parse", "--verify", oid+"^{commit}")
		if err != nil {
			return "", "", errors.New("本地标签不能解析为提交")
		}
		return oid, strings.TrimSpace(string(commit)), nil
	}
	return "", "", nil
}

// ensureLocalTag 按计划 p（release.Plan）在 dir（string）核验或新建附注标签，ctx（context.Context）控制取消。
// recorded（bool）标明之前已成功，allowed（func() bool）在写入前核实窗口。返回不可变标签对象、是否复用与错误。
// 并发创建由 Git 拒绝，绝不强制改写。
func ensureLocalTag(ctx context.Context, dir string, p release.Plan, recorded bool, allowed func() bool) (string, bool, error) {
	ref := "refs/tags/" + p.Version
	oid, sha, err := localReleaseTag(ctx, dir, ref)
	if err != nil {
		return "", false, err
	}
	if exists, err := p.CheckTag(sha, "本地", recorded); err != nil || exists {
		return oid, exists, err
	}
	msg := strings.TrimSpace(p.Version + "\n\n" + p.Notes)
	if !allowed() || ctx.Err() != nil {
		return "", false, errPlatformDispatchDenied
	}
	if _, err := runGit(ctx, dir, "tag", "-a", p.Version, "-m", msg, p.SHA); err != nil {
		return "", false, errors.New("创建标签失败，请检查 Git 身份和同名标签")
	}
	oid, sha, err = localReleaseTag(ctx, dir, ref)
	if err != nil || sha != p.SHA {
		return "", false, errors.New("创建后无法核实本地标签，请人工核对")
	}
	return oid, false, nil
}

// remoteReleaseTag 在 ctx（context.Context）内按 cfg（*gitExecConfig）查询 dir、remote、ref（string）的实际提交。
// 返回完整 SHA，确实缺失时返回空串。附注标签优先取 ^{} 行，网络或协议异常返回错误，禁止据此推送。
func remoteReleaseTag(ctx context.Context, dir, remote, ref string, cfg *gitExecConfig) (string, error) {
	out, err := runGitWithExec(ctx, dir, cfg, "ls-remote", "--tags", "--", remote, ref, ref+"^{}")
	if err != nil {
		return "", errors.New("无法查询远端标签，请检查网络和权限后再核对")
	}
	if out == "" {
		return "", nil
	}
	var object, peeled string
	for _, line := range strings.Split(out, "\n") {
		oid, name, _ := strings.Cut(line, "\t")
		if !reviewSHA.MatchString(oid) {
			return "", errors.New("远端标签响应不完整，请人工核对")
		}
		switch name {
		case ref:
			if object != "" {
				return "", errors.New("远端返回了重复的标签对象，请人工核对")
			}
			object = oid
		case ref + "^{}":
			if peeled != "" {
				return "", errors.New("远端返回了重复的标签提交，请人工核对")
			}
			peeled = oid
		default:
			return "", errors.New("远端返回了意外的标签引用")
		}
	}
	if object == "" {
		return "", errors.New("远端缺少标签对象")
	}
	if peeled != "" {
		return peeled, nil
	}
	return object, nil
}

// ensureRemoteTag 以 ctx（context.Context）、cfg（*gitExecConfig）核实 p（release.Plan）对应远端标签。
// dir、remote、oid（string）为仓库、远端名和已验证对象，recorded（bool）表示已有回执。
// check（func() error）在慢查询后核对本机绑定。返回是否复用与错误，推送命令失败也先查询实际结果。
func ensureRemoteTag(ctx context.Context, dir, remote, oid string, p release.Plan, recorded bool, cfg *gitExecConfig, check func() error) (bool, error) {
	ref := "refs/tags/" + p.Version
	sha, err := remoteReleaseTag(ctx, dir, remote, ref, cfg)
	if err != nil {
		return false, err
	}
	if exists, err := p.CheckTag(sha, "远端", recorded); err != nil || exists {
		return exists, err
	}
	if err := check(); err != nil {
		return false, err
	}
	// 只发送已核验的对象，禁用隐式附带标签和子模块推送，防止查询后本地引用被移动。
	_, _ = runGitWithExec(ctx, dir, cfg, "push", "--no-follow-tags", "--recurse-submodules=no", "--", remote, oid+":"+ref)
	// 推送过程中可能撤权或切换仓库。此时既不能补发，也不能继续使用原凭据查询结果。
	if err := check(); err != nil {
		return false, errors.New("推送已发出，授权或仓库变化，请核对远端标签")
	}
	sha, err = remoteReleaseTag(ctx, dir, remote, ref, cfg)
	if err != nil {
		return false, errors.New("推送结果待核实，请恢复连接后重新核对")
	}
	if _, err := p.CheckTag(sha, "远端", false); err != nil {
		return false, err
	}
	if sha == "" {
		return false, errors.New("未找到目标标签，请检查推送权限后再续办")
	}
	return false, nil
}
