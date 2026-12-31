// 历史预览绑定真实工作树、索引、当前分支和本机远端跟踪引用。恢复引用只留在当前 Git 仓库。
package projects

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dashbord/modules/projects/domain/repository"
	"github.com/google/uuid"
)

// historyCommand 的 token 只核对预览版本，不接受浏览器提供自定义参数、补丁或恢复引用名称。
type historyCommand struct {
	LocalCI localCIRunID `json:"local_ci,omitempty"`
	repository.HistoryIntent
	Token string `json:"token"`
}

// historyPlan 中的索引原文仅供本机建立恢复点，前端只取得影响范围和确认摘要。
type historyPlan struct {
	repository.HistoryEffect
	Head        string `json:"head"`
	Branch      string `json:"branch"`
	Current     string `json:"current"`
	Target      string `json:"target"`
	Staged      string `json:"staged"`
	Changes     string `json:"changes"`
	Removed     int    `json:"removed"`
	Published   int    `json:"published"`
	RemoteCount int    `json:"remote_count"`
	Untracked   int    `json:"untracked"`
	Unstaged    int    `json:"unstaged"`
	Whitespace  bool   `json:"whitespace"`
	Token       string `json:"token"`
	root, meta  string
	index       []byte
}

const historyPrefix = "refs/dashbord/recovery/"

var errHistoryDrift = errors.New("项目、分支、索引或历史范围已变化，请重新预览")

// checkHistoryPaths 接收 ctx（请求上下文）、root（工作树）和 target（目标提交），返回影响工作区的阻断原因。
// Git 的普通状态不含忽略文件。逐层比较目标树与磁盘上的非跟踪路径，防止忽略目录或文件被同名目标替换。
func checkHistoryPaths(ctx context.Context, root, target string) error {
	flags, err := runGit(ctx, root, "ls-files", "-v", "-z")
	if err != nil {
		return err
	}
	for _, row := range bytes.Split(flags, []byte{0}) {
		if len(row) > 0 && !bytes.HasPrefix(row, []byte("H ")) {
			return errors.New("存在跳过检查或特殊索引项，请先在本机核对")
		}
	}
	return checkIgnoredPaths(ctx, root, target)
}

// checkIgnoredPaths 接收 ctx（限时上下文）、root（工作树）、target（完整提交号），返回有无目录冲突或 Git 错误。
// 中止时索引可能仍含未合并项，单独复用路径核对，避免因恰好存在待解决冲突而无法退出。
func checkIgnoredPaths(ctx context.Context, root, target string) error {
	unknown, err := runGit(ctx, root, "ls-files", "--others", "--directory", "-z")
	if err != nil {
		return err
	}
	// 同时记录目录前缀，防止目标普通文件覆盖含有本机配置的目录；大小写折叠兼顾不区分大小写的设备。
	paths, parents := map[string]bool{}, map[string]bool{}
	for _, name := range strings.Split(string(unknown), "\x00") {
		path := strings.ToLower(strings.TrimSuffix(name, "/"))
		if path == "" {
			continue
		}
		paths[path] = true
		for i := strings.IndexByte(path, '/'); i >= 0; {
			parents[path[:i]] = true
			next := strings.IndexByte(path[i+1:], '/')
			if next < 0 {
				break
			}
			i += next + 1
		}
	}
	for _, tree := range []string{"HEAD", target} {
		raw, err := runGit(ctx, root, "ls-tree", "-r", "-z", tree)
		if err != nil {
			return err
		}
		for _, row := range strings.Split(string(raw), "\x00") {
			if row == "" {
				continue
			}
			if strings.HasPrefix(row, "160000 ") {
				return errors.New("涉及子模块的工作区回退请在本机核对")
			}
			if tree == "HEAD" {
				continue
			}
			_, name, ok := strings.Cut(row, "\t")
			if !ok {
				return errHistoryDrift
			}
			path := strings.ToLower(name)
			hit := parents[path]
			for !hit {
				hit = paths[path]
				i := strings.LastIndexByte(path, '/')
				if i < 0 {
					break
				}
				path = path[:i]
			}
			if hit {
				return errors.New("目标路径与工作树中的忽略文件或目录重叠，请先另存并移开")
			}
		}
	}
	return nil
}

// historyReach 接收 ctx（限时请求）、root（仓库）、head（旧提交）、in（操作），返回脱离当前分支的提交数、
// 其中已被本地远端跟踪引用包含的数量或 Git 错误。无网络访问，结果不代表服务器当前状态。
func historyReach(ctx context.Context, root, head string, in repository.HistoryIntent) (int, int, error) {
	if in.Action == "amend" {
		refs, err := runGit(ctx, root, "for-each-ref", "--contains="+head, "--count=1", "--format=%(refname)", "refs/remotes")
		if err != nil {
			return 0, 0, err
		}
		if len(refs) > 0 {
			return 1, 1, nil
		}
		return 1, 0, nil
	}
	// count 接收 local（是否排除所有远端跟踪引用），返回范围内提交数量或解析错误。
	count := func(local bool) (int, error) {
		args := []string{"rev-list", "--count", head, "^" + in.Target}
		if local {
			args = append(args, "--not", "--remotes")
		}
		out, err := runGit(ctx, root, append(args, "--")...)
		if err != nil {
			return 0, err
		}
		return strconv.Atoi(strings.TrimSpace(string(out)))
	}
	total, err := count(false)
	if err != nil {
		return 0, 0, err
	}
	local, err := count(true)
	if err != nil || local > total {
		return 0, 0, errHistoryDrift
	}
	return total, total - local, nil
}

// inspectHistory 接收 ctx（请求）、p（本机项目）和 in（动作），返回可见影响及服务端批准依据。
// 所有版本从仓库重读。检查用的统计可能缩略，批准仍绑定整个索引、完整提交号与仓库状态。
func inspectHistory(ctx context.Context, p *Project, in repository.HistoryIntent) (historyPlan, error) {
	var view historyPlan
	root, common, err := gitWriteScope(ctx, expandHome(p.LocalDir))
	if err != nil {
		return view, err
	}
	meta, err := workspacePath(ctx, root, "--absolute-git-dir")
	if err != nil {
		return view, err
	}
	view.root, view.meta = root, meta
	if p.Archived || !standardGitWorkspace() {
		return view, errors.New("请确认项目未归档且使用当前工作树的标准仓库与索引")
	}
	ids, err := gitDirectoryIDs(root, common, meta)
	if err != nil {
		return view, err
	}
	if in.Action != "recover" {
		if err = checkGitSequence(meta); err != nil {
			return view, err
		}
	}
	status, err := runGit(ctx, root, "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all")
	if err != nil {
		return view, err
	}
	st := parseStatus(status)
	view.Head, view.Branch, view.Untracked = st.HeadSHA, st.Branch, st.Untracked
	facts := repository.HistoryState{Head: st.HeadSHA, Detached: st.Detached, Dirty: st.Dirty(), Conflicted: st.Conflicted > 0}
	for _, f := range st.Files {
		facts.Staged = facts.Staged || f.Staged
		if f.Worktree != "." && f.Kind != "untracked" {
			view.Unstaged++
		}
	}
	view.HistoryEffect, err = in.Plan(facts)
	if err != nil {
		return view, err
	}
	if in.Action == "recover" {
		if err = checkLocalBranch(ctx, root, in.Branch, false); err != nil {
			return view, err
		}
	} else {
		view.index, _, err = partialIndex(filepath.Join(meta, "index"))
		if err != nil {
			return view, err
		}
	}
	// 替代对象会改变历史遍历和差异的含义，不能把原提交的标题和被替换后的文件统计拼成同一份批准。
	replacements, err := runGit(ctx, root, "for-each-ref", "--count=1", "--format=%(refname)", "refs/replace")
	if err != nil {
		return view, err
	}
	if len(replacements) > 0 {
		return view, errors.New("仓库存在替代对象，请在本机核对实际提交历史")
	}
	// 只允许完整提交对象。拒绝用标签对象号代替目标提交号。
	for i, oid := range []string{view.Head, in.Target} {
		if oid == "" {
			continue
		}
		out, e := runGit(ctx, root, "--no-replace-objects", "show", "-s", "--format=%H%x00%s", oid, "--")
		if e != nil {
			return view, errors.New("所选提交已失效或无法读取")
		}
		actual, title, ok := strings.Cut(strings.TrimSuffix(string(out), "\n"), "\x00")
		if !ok || actual != oid {
			return view, errors.New("目标不是有效的完整提交号")
		}
		if i == 0 {
			view.Current = title
		} else {
			view.Target = title
		}
	}
	if in.Action == "hard" {
		if err = checkHistoryPaths(ctx, root, in.Target); err != nil {
			return view, err
		}
	}
	refs, err := runGit(ctx, root, "for-each-ref", "--format=%(refname)%00%(objectname)", "refs/remotes")
	if err != nil {
		return view, err
	}
	view.RemoteCount = bytes.Count(refs, []byte{'\n'})
	if view.SaveHead {
		view.Removed, view.Published, err = historyReach(ctx, root, st.HeadSHA, in)
		if err != nil {
			return view, err
		}
	}
	if facts.Staged && in.Action != "recover" {
		stat, e := runGit(ctx, root, "diff", "--cached", "--no-ext-diff", "--no-textconv", "--stat", "--stat-count=100", "--")
		if e != nil {
			return view, e
		}
		view.Staged = strings.TrimSpace(string(stat))
		// 空白问题只提示，不把包含源码的诊断带回浏览器。其他执行错误不能伪装为检查成功。
		if _, e = runGit(ctx, root, "diff", "--cached", "--no-ext-diff", "--no-textconv", "--check", "--"); e != nil {
			var exit *exec.ExitError
			var ge *gitError
			if !errors.As(e, &ge) || !errors.As(ge.err, &exit) || exit.ExitCode() != 2 {
				return view, e
			}
			view.Whitespace = true
		}
	}
	if in.Target != "" {
		args := []string{"show", "--format=", "--stat", "--stat-count=100", "--no-ext-diff", "--no-textconv", in.Target, "--"}
		if in.Action != "recover" {
			args = []string{"diff", "--stat", "--stat-count=100", "--no-ext-diff", "--no-textconv", view.Head, in.Target, "--"}
		}
		diff, e := runGit(ctx, root, args...)
		if e != nil {
			return view, e
		}
		view.Changes = strings.TrimSpace(string(diff))
	}
	view.Token, err = partialDigest(p.ID, p.UpdatedAt, root, common, meta, ids, in, status, refs, sha256.Sum256(view.index), view)
	return view, err
}

// historyIndexTree 接收 ctx（context.Context）和 plan（historyPlan，已批准的原索引快照），返回 Git 树号或取证错误。
// 使用独立临时索引，避免写入真实索引的缓存扩展令批准失效。Git 钩子仍按正常规则运行，不替换或禁用用户配置。
func historyIndexTree(ctx context.Context, plan historyPlan) (string, error) {
	tmp, err := os.CreateTemp(plan.meta, "dashbord-save-index-*")
	if err != nil {
		return "", errors.New("不能创建暂存区快照")
	}
	name := tmp.Name()
	defer os.Remove(name)
	defer os.Remove(name + ".lock")
	_, err = tmp.Write(plan.index)
	closeErr := tmp.Close()
	if err != nil || closeErr != nil {
		return "", errors.New("无法保存原始索引")
	}
	cmd := exec.CommandContext(ctx, "git", "-C", plan.root, "write-tree")
	cmd.Env = append(gitEnv(), "GIT_INDEX_FILE="+name)
	tree, err := cmd.Output()
	oid := strings.TrimSpace(string(tree))
	if err != nil || !reviewSHA.MatchString(oid) {
		return "", errors.New("无法核对完整暂存内容，已停止操作")
	}
	return oid, nil
}

// saveIndexCommit 接收 ctx（context.Context）和 plan（historyPlan，原索引快照），返回保存暂存内容的本机提交号或错误。
// 恢复提交不改变用户分支，建树失败时不能继续重置。
func saveIndexCommit(ctx context.Context, plan historyPlan) (string, error) {
	tree, err := historyIndexTree(ctx, plan)
	if err != nil {
		return "", err
	}
	out, err := runGit(ctx, plan.root, "-c", "user.name=Dashbord", "-c", "user.email=recovery@localhost", "-c", "commit.gpgSign=false", "commit-tree", tree, "-p", plan.Head, "-m", "重置前的暂存区")
	if err != nil {
		return "", errors.New("不能建立暂存内容的恢复提交，已停止重置")
	}
	return strings.TrimSpace(string(out)), nil
}

// saveHistory 接收 ctx（限时上下文）与 plan（重写前版本），返回本次恢复引用列表或错误。
// 引用名由服务端独立生成，零旧值要求引用此前不存在。失败时保留已创建的恢复点，不继续移动分支。
func saveHistory(ctx context.Context, plan historyPlan) ([]string, error) {
	prefix := historyPrefix + time.Now().UTC().Format("20060102T150405Z") + "-" + uuid.NewString()
	refs := []string{}
	for _, kind := range []string{"head", "index"} {
		oid := plan.Head
		if kind == "index" {
			if !plan.SaveIndex {
				break
			}
			saved, err := saveIndexCommit(ctx, plan)
			if err != nil {
				return refs, err
			}
			oid = saved
		}
		ref := prefix + "-" + kind
		if validSHA(oid) != nil || len(oid) != len(plan.Head) {
			return refs, errHistoryDrift
		}
		if _, err := runGit(ctx, plan.root, "update-ref", "--no-deref", ref, oid, strings.Repeat("0", len(oid))); err != nil {
			return refs, errors.New("建立本机恢复引用失败，已停止重写")
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

// handleHistoryPreview 接收 w（响应）和 r（动作选择），无返回值。仅读取本机状态，风险或目标无效时不允许进入确认。
func (m *Module) handleHistoryPreview(w http.ResponseWriter, r *http.Request) {
	p, _, ok := m.project(w, r)
	if !ok {
		return
	}
	var in repository.HistoryIntent
	if !decode(w, r, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), readTimeout)
	defer cancel()
	view, err := inspectHistory(ctx, p, in)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, view)
}

// handleGitCommit 接收 w（响应流）、r（旧提交入口的明确批准），无返回值。拒绝旧客户端直接写入和模式混用。
func (m *Module) handleGitCommit(w http.ResponseWriter, r *http.Request) {
	var cmd struct {
		Message string       `json:"message"`
		Amend   bool         `json:"amend"`
		LocalCI localCIRunID `json:"local_ci,omitempty"`
		Token   string       `json:"token"`
	}
	if !decode(w, r, &cmd) {
		return
	}
	action := "commit"
	if cmd.Amend {
		action = "amend"
	}
	m.executeHistory(w, r, historyCommand{HistoryIntent: repository.HistoryIntent{Action: action, Message: cmd.Message}, Token: cmd.Token, LocalCI: cmd.LocalCI})
}

// handleHistoryWrite 接收 w（响应流）、r（历史写入批准），无返回值。请求格式错误直接返回，不产生恢复引用。
func (m *Module) handleHistoryWrite(w http.ResponseWriter, r *http.Request) {
	var in historyCommand
	if !decode(w, r, &in) {
		return
	}
	m.executeHistory(w, r, in)
}

// historyResult 接收 ctx（请求）、plan（预览）、in（选择）、status（执行后状态），返回是否已核对预期结果。
// 钩子或外部工具可能在 Git 返回成功后移动分支，结果不明确时禁止让调用端把旧批准当成重试指令。
func historyResult(ctx context.Context, plan historyPlan, in repository.HistoryIntent, status *Status) bool {
	if status == nil || status.Branch != plan.Branch {
		return false
	}
	switch in.Action {
	case "recover":
		out, err := runGit(ctx, plan.root, "rev-parse", "--verify", "refs/heads/"+in.Branch)
		return err == nil && strings.TrimSpace(string(out)) == in.Target && status.HeadSHA == plan.Head
	case "commit":
		return status.HeadSHA != "" && status.HeadSHA != plan.Head
	case "amend":
		// 同一秒重新提交相同内容可能产生原对象号，不以对象号变化作为唯一成功条件。
		return status.HeadSHA != ""
	case "hard":
		return status.HeadSHA == in.Target && !status.Dirty()
	case "soft", "mixed":
		return status.HeadSHA == in.Target
	}
	return false
}

// executeHistory 接收 w（响应）、r（项目请求）和 in（含版本的选择），无返回值。锁内复核批准，再建立恢复点。
// 不在 Git 操作期间持有数据库事务。失败或取消时不强制回滚，保留原引用和实际工作树供用户重新核对。
func (m *Module) executeHistory(w http.ResponseWriter, r *http.Request, in historyCommand) {
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	if in.Token == "" {
		writeErr(w, 409, errors.New("请先预览本次提交或历史操作"))
		return
	}
	release, ok := m.acquireGitOperation(w, r, p, "history")
	if !ok {
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), readTimeout)
	defer cancel()
	if in.LocalCI != "" {
		// 同一运行号在其他工作台身份或恢复后的同名项目中都不能充当提交证据。
		ctx = context.WithValue(ctx, localCIReaderKey{}, r)
	}
	plan, err := inspectHistory(ctx, p, in.HistoryIntent)
	if err != nil || plan.Token != in.Token {
		if ctx.Err() == nil {
			m.invalidateLocalCI(ctx, p.ID, string(in.LocalCI), in.Action, in.Token)
		}
		writeErr(w, 409, errHistoryDrift)
		return
	}
	// 先阻止不匹配的检查产生恢复引用。修改上次提交还要等恢复点落地后再消费回执。
	var checkedTree string
	if in.LocalCI != "" {
		if in.Action != "commit" && in.Action != "amend" {
			writeErr(w, 409, errLocalCIRun)
			return
		}
		if _, err = m.verifyLocalCI(ctx, p, string(in.LocalCI), in.Action, plan.Token, !plan.SaveHead); err != nil {
			writeErr(w, 409, err)
			return
		}
		// 提交钩子有权改变索引。记录批准时的文件树，不能用钩子执行后的暂存区反向证明本次检查覆盖了实际提交。
		checkedTree, err = historyIndexTree(ctx, plan)
		if err != nil {
			writeErr(w, 409, err)
			return
		}
	}
	refs := []string{}
	if plan.SaveHead {
		refs, err = saveHistory(ctx, plan)
		if len(refs) > 0 {
			defer m.changed("本机历史恢复点已更新 · " + p.Name)
		}
		if err != nil {
			writeErr(w, 409, err)
			return
		}
		// 建立恢复点可能耗时，且外部 Git 客户端并不受进程内锁约束。重读项目绑定与全部批准依据。
		current, e := m.st.GetProject(p.ID)
		if e != nil || current.Archived {
			writeErr(w, 409, errHistoryDrift)
			return
		}
		latest, e := inspectHistory(ctx, current, in.HistoryIntent)
		if e != nil || latest.Token != plan.Token {
			if ctx.Err() == nil {
				m.invalidateLocalCI(ctx, p.ID, string(in.LocalCI), in.Action, in.Token)
			}
			writeErr(w, 409, errHistoryDrift)
			return
		}
		if in.LocalCI != "" {
			if _, err = m.verifyLocalCI(ctx, current, string(in.LocalCI), in.Action, plan.Token, true); err != nil {
				writeErr(w, 409, err)
				return
			}
		}
	}
	var args []string
	switch in.Action {
	case "commit", "amend":
		args = []string{"commit"}
		if in.Action == "amend" {
			args = append(args, "--amend")
		}
		args = append(args, "-m", in.Message)
	case "recover":
		args = []string{"branch", "--no-track", in.Branch, in.Target}
	case "soft", "mixed":
		args = []string{"reset", "--" + in.Action, "--no-recurse-submodules", in.Target, "--"}
	case "hard":
		// 仅允许干净工作树，以保留本地修改的模式实现同一目标。最后核对后若有程序写入，不使用强制覆盖。
		args = []string{"reset", "--keep", "--no-recurse-submodules", in.Target, "--"}
	default:
		writeErr(w, 400, errors.New("未知历史动作"))
		return
	}
	// 记录暂存树或建立恢复点可能耗时。即便回执已消费，权限丢失后也不能再启动 Git 写入。
	if in.LocalCI != "" && !m.localCICurrent(ctx, m.localCIRun(p.ID, string(in.LocalCI), in.Action)) {
		writeErr(w, 409, errLocalCIRun)
		return
	}
	_, err = runGit(ctx, plan.root, args...)
	if !plan.SaveHead {
		m.changed("本机历史状态已更新 · " + p.Name)
	}
	if err != nil {
		message := "操作未确认，请刷新仓库核对实际结果，不要直接重复执行"
		if len(refs) > 0 {
			message += "。可从「历史与恢复」查找 " + refs[0]
		}
		writeErr(w, 409, fmt.Errorf("%s。%s", message, err))
		return
	}
	status, _ := m.refreshStatusResponse(ctx, p, dir)
	if !historyResult(ctx, plan, in.HistoryIntent, status) {
		writeErr(w, 409, errors.New("Git 已返回成功，但最终状态未能核对。请刷新工作树和历史记录，不要重复执行"))
		return
	}
	if checkedTree != "" {
		// 提交已落地，发现差异只能报告并让用户核对，自动重置会丢失钩子或其他工具产生的合法修改。
		actual, readErr := runGit(ctx, plan.root, "--no-replace-objects", "rev-parse", "--verify", status.HeadSHA+"^{tree}")
		if readErr != nil || strings.TrimSpace(string(actual)) != checkedTree {
			writeErr(w, 409, errors.New("Git 已提交，但无法确认实际文件树与本地检查一致。请核对提交和 Git 钩子，不要重复提交"))
			return
		}
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, map[string]any{"status": status, "project": p, "recovery": refs, "applied": true})
}
