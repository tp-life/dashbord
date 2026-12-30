// 合并请求的本地检出只写独立临时引用和用户确认的新分支。工作区、引用和暂存区均为设备状态，不同步或备份。
package projects

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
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
	Branch string `json:"branch"`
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

// checkoutReview 依照 ctx（context.Context）、dir（string）、p（项目）、rr（远端）、num（编号）和 in（预览）
// 完成检出。返回冲突或 Git 错误。持有项目操作锁期间不自动暂存、不重试、不切换已有分支。
func (m *Module) checkoutReview(ctx context.Context, dir string, p *Project, rr ResolvedRemote, num int, in checkoutInput) (result error) {
	if err := checkReviewBranch(ctx, dir, in.Branch, in.SHA); err != nil {
		return err
	}
	before, err := gitStatus(ctx, dir)
	if err != nil {
		return err
	}
	if before.Dirty() {
		return errors.New("有未提交改动，请先在变更页提交或手动暂存到 Stash")
	}
	info, err := gitRepoInfo(ctx, dir)
	if err != nil {
		return err
	}
	if info.RemoteName == "" || info.Remote != p.RepoRemote || !matchesReviewRemote(rr, info.Remote) ||
		in.Source != repository.ReviewSource(p.ID, rr.Provider, rr.BaseURL, rr.RepoPath, info.Remote) {
		return errors.New("远端与预览来源不一致，请检查项目绑定并刷新列表")
	}
	cfg, err := m.prepareGitExec(ctx, info.Remote, p.GitAccountID, "", rr.ViaProxy)
	if err != nil {
		return err
	}
	defer cfg.cleanup()
	source := fmt.Sprintf("refs/pull/%d/head", num)
	if rr.Provider == GitProviderGitLab {
		source = fmt.Sprintf("refs/merge-requests/%d/head", num)
	}
	temp := "refs/dashbord/reviews/" + uuid.NewString()
	// 禁止隐式更新跟踪分支、标签、子模块及 FETCH_HEAD。取消或超时也只清理本请求分配的临时引用。
	// 无参数。退出时清理独立引用，失败时在原错误后保留人工核对所需的引用名。
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, err := runGit(cleanup, dir, "update-ref", "--no-deref", "-d", temp); err != nil {
			result = errors.Join(result, fmt.Errorf("请核对当前分支，临时引用 %s 清理失败", temp))
		}
	}()
	if _, err := runGitWithExec(ctx, dir, cfg, "fetch", "--no-write-fetch-head", "--refmap=", "--no-tags", "--no-prune", "--no-recurse-submodules", "--", info.RemoteName, source+":"+temp); err != nil {
		return err
	}
	oid, err := runGit(ctx, dir, "rev-parse", "--verify", temp+"^{commit}")
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(oid)) != in.SHA {
		return errors.New("远端提交已变化，未切换分支，请刷新后重新确认")
	}
	// 抓取可能耗时，重新核对本机状态。交给 Git 完成新建与切换，不允许覆盖被忽略的本机文件。
	now, err := gitStatus(ctx, dir)
	if err != nil {
		return err
	}
	latest, err := m.st.GetProject(p.ID)
	if err != nil {
		return err
	}
	actual, err := runGit(ctx, dir, "remote", "get-url", "--", info.RemoteName)
	if err != nil {
		return err
	}
	if latest.LocalDir != p.LocalDir || latest.GitAccountID != p.GitAccountID || latest.RepoRemote != info.Remote || repository.PortableRemote(string(actual)) != info.Remote {
		return errors.New("抓取期间仓库绑定已变化，未切换分支")
	}
	if now.Dirty() || now.HeadSHA != before.HeadSHA || now.Branch != before.Branch || now.Detached != before.Detached {
		return errors.New("抓取期间本地分支或工作区已变化，已停止检出")
	}
	_, err = runGit(ctx, dir, "checkout", "--no-track", "--no-overwrite-ignore", "--no-recurse-submodules", "-b", in.Branch, in.SHA, "--")
	return err
}

// handleCollabCheckoutPR 读取 r（*http.Request）的来源、完整提交和新分支，向 w（http.ResponseWriter）写回结果。
// 无返回值。缺少输入返回 400，冲突返回 409，完成后无法验证当前状态时提示核对本地仓库。
func (m *Module) handleCollabCheckoutPR(w http.ResponseWriter, r *http.Request) {
	p, dir, ok := m.project(w, r)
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
	release, ok := m.acquireGitOperation(w, r, p, "checkout-pr")
	if !ok {
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), remoteTimeout)
	defer cancel()
	rr := m.resolveProjectRemote(ctx, p)
	if err := m.checkoutReview(ctx, dir, p, rr, num, in); err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	st, err := m.refreshStatusResponse(ctx, p, dir)
	if err != nil || st.Branch != in.Branch || st.HeadSHA != in.SHA {
		writeErr(w, http.StatusConflict, errors.New("已执行检出，无法确认最新状态，请核对本地分支后再操作"))
		return
	}
	m.changed(fmt.Sprintf("已检出 #%d 到分支 %s", num, in.Branch))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "branch": in.Branch, "status": st, "project": p})
}
