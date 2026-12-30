// 合并请求的本地检出只写独立临时引用和用户确认的新分支。工作区、引用和暂存区均为设备状态，不同步或备份。
package projects

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"dashbord/modules/projects/domain/repository"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// rejectLegacyCollab 对 r（*http.Request）中的旧请求向 w（http.ResponseWriter）返回 410，无返回值。
// 旧请求没有来源快照，不能安全推测目标。新客户端另用独立路径，避免旧服务端执行强制抓取。
func rejectLegacyCollab(w http.ResponseWriter, r *http.Request) {
	writeErr(w, http.StatusGone, errors.New("协作操作需要核对来源，请更新客户端并刷新列表"))
}

var reviewSHA = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// checkoutInput 将界面看到的来源与目标提交固定在同一次请求中，分支只能新建。
type checkoutInput struct {
	Source string `json:"source_key"`
	SHA    string `json:"head_sha"`
	// 旧服务端只认 branch，必须让它拒绝新版预览，避免一次只读操作被解释成确认。
	Branch string `json:"new_branch"`
	Token  string `json:"token,omitempty"`
}

// matchesReviewRemote 取 rr（ResolvedRemote）与 actual（string，Git 实际展开的远端），返回是否属于同一仓库。
// 无异常。HTTP 必须匹配实例端口，SSH 可使用独立端口；未知别名不能据此向外提供账号凭据。
func matchesReviewRemote(rr ResolvedRemote, actual string) bool {
	base, err := url.Parse(rr.BaseURL)
	if err != nil || base.Hostname() == "" || base.User != nil || rr.RepoPath == "" || actual == "" {
		return false
	}
	host, path, ssh := splitRemoteURL(actual)
	if cleanRepoPath(path) != rr.RepoPath {
		return false
	}
	if ssh {
		return strings.EqualFold(host, base.Hostname()) || (rr.Provider == GitProviderGitHub && isGitHubHost(base.Hostname()) && isGitHubHost(host))
	}
	remote, err := url.Parse(actual)
	return err == nil && remote.Scheme == base.Scheme && strings.EqualFold(remote.Host, base.Host)
}

// checkReviewBranch 在 ctx（context.Context）内检查 dir、branch、sha（均为 string）的新分支意图。
// 返回无效名称、同名提交提示或读取错误。检查仅用于提前反馈，最终仍由 Git 拒绝并发创建的同名分支。
func checkReviewBranch(ctx context.Context, dir, branch, sha string) error {
	if branch == "" || strings.HasPrefix(branch, "-") || len(branch) > 255 || branch == "HEAD" {
		return errors.New("请输入有效的新分支名")
	}
	ref := "refs/heads/" + branch
	if _, err := runGit(ctx, dir, "check-ref-format", ref); err != nil {
		return errors.New("新分支名不符合 Git 规则")
	}
	out, err := runGit(ctx, dir, "for-each-ref", "--format=%(refname) %(objectname)", ref)
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(out), "\n") {
		name, oid, _ := strings.Cut(line, " ")
		if name == ref {
			return fmt.Errorf("分支 %s 已存在（本地 %.12s，目标 %.12s），请使用新名称", branch, oid, sha)
		}
	}
	return nil
}

// checkoutPreview 只展示本次切换前后的分支和提交。本机路径、实际连接与凭据仅在服务端参与比对。
type checkoutPreview struct {
	Project string `json:"project_id"`
	Number  int    `json:"number"`
	From    string `json:"from_branch"`
	Head    string `json:"from_head"`
	checkoutInput
	root, common, remoteName string
	directories              [][2]uint64
}

// inspectCheckout 接收 ctx（限时请求）、p（*Project，原绑定）、rr（ResolvedRemote，平台）、num（int，评审号）和 in（checkoutInput，用户选择）。
// 返回本机预览或阻断原因。读取期间不占数据库事务，确认前和抓取后都要重读同一份证据，不能只看工作区是否干净。
func (m *Module) inspectCheckout(ctx context.Context, p *Project, rr ResolvedRemote, num int, in checkoutInput) (checkoutPreview, error) {
	in.Token = ""
	view := checkoutPreview{Project: p.ID, Number: num, checkoutInput: in}
	if p.Archived || !standardGitWorkspace() {
		return view, errors.New("请确认项目未归档且使用标准 Git 工作树")
	}
	state, err := readSequence(ctx, p)
	if err != nil {
		return view, err
	}
	if err = checkReviewBranch(ctx, state.root, in.Branch, in.SHA); err != nil {
		return view, err
	}
	if state.Blocked != "" || state.Kind != "" || state.Head == "" {
		return view, errors.New("请先完成或中止进行中的 Git 操作，核对当前提交后再检出")
	}
	if len(state.files) != 0 {
		return view, errors.New("有未提交改动，请先在变更页提交或手动暂存到 Stash")
	}
	info, err := gitRepoInfo(ctx, state.root)
	if err != nil {
		return view, err
	}
	if info.RemoteName == "" || info.Remote != p.RepoRemote || !matchesReviewRemote(rr, info.Remote) ||
		in.Source != repository.ReviewSource(p.ID, rr.Provider, rr.BaseURL, rr.RepoPath, info.Remote) {
		return view, errors.New("远端与预览来源不一致，请检查项目绑定并刷新列表")
	}
	// 禁止用本地替换对象重新解释平台提交。索引本身也参与批准，防止同一提交下换掉暂存状态。
	replaced, err := runGit(ctx, state.root, "for-each-ref", "--count=1", "--format=%(refname)", "refs/replace")
	if err != nil || len(replaced) > 0 {
		return view, errors.New("无法核对替代对象，请在本机确认提交历史")
	}
	index, _, err := partialIndex(filepath.Join(state.meta, "index"))
	if err != nil {
		return view, err
	}
	// SSH 凭据引用不会体现在平台令牌里。只核对所选账号版本和本机托管密钥的摘要，不读取磁盘密钥。
	var accountVersion time.Time
	var keyVersion [32]byte
	if p.GitAccountID != "" && p.GitAccountID != BuiltinGitHubAccountID {
		account, e := m.st.GetGitAccount(p.GitAccountID)
		if e != nil {
			return view, errors.New("仓库账号不可用，请重新核对")
		}
		accountVersion = account.UpdatedAt
		if account.SSHKeyID != "" && isSSHGitURL(info.Remote) {
			key, e := m.st.GetSSHKey(account.SSHKeyID)
			if e != nil || key == nil || key.PrivateKey == "" {
				return view, errors.New("所选账号的托管密钥不可用")
			}
			keyVersion = sha256.Sum256([]byte(key.PrivateKey))
		}
	}
	if !m.collabConnectionCurrent(ctx, p, rr) {
		return view, errors.New("项目或平台账号已变化，请重新核对检出来源")
	}
	view.From, view.Head, view.root, view.common, view.remoteName = state.Branch, state.Head, state.root, state.common, info.RemoteName
	view.directories, err = gitDirectoryIDs(state.root, state.common)
	if err != nil {
		return view, err
	}
	view.Token, err = partialDigest("projects.checkout.v2", view, state.version, sha256.Sum256(index), info.RemoteName, info.Remote, p.GitAccountID, rr, accountVersion, keyVersion)
	return view, err
}

// checkoutReview 依照 ctx（context.Context）、p（*Project）、rr（ResolvedRemote）与 plan（checkoutPreview，已核对的预览）检出。
// 返回冲突或 Git 错误。持有项目和仓库操作锁期间只抓取指定引用，不自动暂存、不重试、不切换已有分支。
func (m *Module) checkoutReview(ctx context.Context, p *Project, rr ResolvedRemote, plan checkoutPreview) (result error) {
	dir, num, in := plan.root, plan.Number, plan.checkoutInput
	cfg, err := m.prepareGitExec(ctx, p.RepoRemote, p.GitAccountID, "", rr.ViaProxy)
	if err != nil {
		return err
	}
	defer cfg.cleanup()
	// 凭据准备可能等待本机代理。抓取前再次核对实际远端，避免在等待期间切换账号或修改本地配置。
	actual, err := runGit(ctx, dir, "remote", "get-url", "--", plan.remoteName)
	if err != nil || repository.PortableRemote(string(actual)) != p.RepoRemote || !m.collabConnectionCurrent(ctx, p, rr) {
		return errors.New("抓取前仓库绑定已变化，请重新预览")
	}
	source := fmt.Sprintf("refs/pull/%d/head", num)
	if rr.Provider == GitProviderGitLab {
		source = fmt.Sprintf("refs/merge-requests/%d/head", num)
	}
	temp := "refs/dashbord/reviews/" + uuid.NewString()
	expected := in.SHA
	// 禁止隐式更新跟踪分支、标签、子模块及 FETCH_HEAD。取消或超时也只清理本请求分配的临时引用。
	// 无参数。退出时清理独立引用，失败时在原错误后保留人工核对所需的引用名。
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		// 抓取中断后只清理已知对象。目录或临时引用被外部进程替换时，留下引用名供人工核对。
		root, common, err := gitWriteScope(cleanup, dir)
		ids, identityErr := gitDirectoryIDs(root, common)
		if err != nil || identityErr != nil || root != dir || common != plan.common || !slices.Equal(ids, plan.directories) {
			result = errors.Join(result, fmt.Errorf("仓库位置已变化，请在原仓库核对临时引用 %s", temp))
			return
		}
		if _, err := runGit(cleanup, dir, "update-ref", "--no-deref", "-d", temp, expected); err != nil {
			result = errors.Join(result, fmt.Errorf("请核对当前分支，临时引用 %s 清理失败", temp))
		}
	}()
	if _, err := runGitWithExec(ctx, dir, cfg, "fetch", "--no-write-fetch-head", "--refmap=", "--no-tags", "--no-prune", "--no-recurse-submodules", "--", plan.remoteName, source+":"+temp); err != nil {
		return err
	}
	oid, err := runGit(ctx, dir, "rev-parse", "--verify", temp+"^{commit}")
	if err != nil {
		return err
	}
	expected = strings.TrimSpace(string(oid))
	if expected != in.SHA {
		return errors.New("远端提交已变化，未切换分支，请刷新后重新确认")
	}
	// 抓取完成后才一定拥有目标对象。先检查隐藏文件和特殊索引，再核实工作区与原批准仍一致。
	if err = checkHistoryPaths(ctx, dir, in.SHA); err != nil {
		return err
	}
	latest, err := m.inspectCheckout(ctx, p, rr, num, in)
	if err != nil || latest.Token != plan.Token || ctx.Err() != nil {
		return errors.New("抓取期间项目、账号或工作区已变化，未切换分支，请重新预览")
	}
	_, err = runGit(ctx, dir, "--no-replace-objects", "checkout", "--no-track", "--no-overwrite-ignore", "--no-recurse-submodules", "-b", in.Branch, in.SHA, "--")
	if err != nil {
		// 检出钩子失败时新分支可能已生效。绝不尝试切回或删除分支，以免覆盖此时出现的用户修改。
		return fmt.Errorf("检出结果未确认，请核对原提交 %.12s 和新分支 %s，勿重复执行：%w", plan.Head, in.Branch, err)
	}
	return nil
}

// handleCollabCheckoutPR 读取 r（*http.Request）的来源、完整提交和新分支，向 w（http.ResponseWriter）写回结果。
// 无返回值。缺少输入返回 400，冲突返回 409，完成后无法验证当前状态时提示核对本地仓库。
func (m *Module) handleCollabCheckoutPR(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	p, _, ok := m.project(w, r)
	if !ok {
		return
	}
	var in checkoutInput
	if !decode(w, r, &in) {
		return
	}
	num, err := strconv.Atoi(chi.URLParam(r, "number"))
	if err != nil || num < 1 || !reviewSHA.MatchString(in.SHA) || in.Source == "" || in.Branch == "" {
		writeErr(w, http.StatusBadRequest, errors.New("需指定有效的合并请求、来源、完整提交和新分支"))
		return
	}
	// 预览只读本机仓库，不准备认证环境或抓取远端。旧客户端没有 new_branch，不能进入任何写入路径。
	if in.Token == "" {
		ctx, cancel := context.WithTimeout(r.Context(), readTimeout)
		defer cancel()
		view, err := m.inspectCheckout(ctx, p, m.resolveProjectRemote(ctx, p), num, in)
		if err != nil {
			writeErr(w, 409, err)
			return
		}
		writeJSON(w, 200, view)
		return
	}
	release, ok := m.acquireGitOperation(w, r, p, "checkout-pr")
	if !ok {
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), remoteTimeout)
	defer cancel()
	rr := m.resolveProjectRemote(ctx, p)
	plan, err := m.inspectCheckout(ctx, p, rr, num, in)
	if err != nil || plan.Token != in.Token {
		writeErr(w, 409, errors.New("检出预览已失效，请核对账号、当前分支和工作树"))
		return
	}
	if err := m.checkoutReview(ctx, p, rr, plan); err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	if !m.collabConnectionCurrent(ctx, p, rr) {
		writeErr(w, 409, errors.New("已执行检出，但绑定已变化，请核对原工作树，勿重复执行"))
		return
	}
	st, err := m.refreshStatusResponse(ctx, p, plan.root)
	if err != nil || st.Branch != in.Branch || st.HeadSHA != in.SHA {
		writeErr(w, http.StatusConflict, errors.New("已执行检出，无法确认最新状态，请核对本地分支后再操作"))
		return
	}
	m.changed(fmt.Sprintf("已检出 #%d 到分支 %s", num, in.Branch))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "token": plan.Token, "branch": in.Branch, "status": st, "project": p})
}
