// 储藏属于仓库本机状态。列表序号会随其他工作树操作漂移，预览和恢复均使用完整对象标识。
// 预览、批准、目录和恢复对象均不进入项目数据、同步、快照或整机备份。
package projects

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
)

// stashCommand 中 Ref 是用户所见的列表位置，OID 是该位置必须仍指向的对象。恢复分支只接受新名称。
type stashCommand struct {
	Action           string `json:"action"`
	Ref              string `json:"ref"`
	OID              string `json:"oid"`
	Message          string `json:"message"`
	IncludeUntracked bool   `json:"include_untracked"`
	RestoreIndex     bool   `json:"restore_index"`
	Branch           string `json:"branch"`
	Token            string `json:"token"`
}

// stashPreview 只展示变更统计，不回传未提交文件内容。目标和来源的完整提交号供用户区分同名分支。
type stashPreview struct {
	Entry   StashEntry `json:"entry"`
	Head    string     `json:"head"`
	Branch  string     `json:"branch"`
	Summary string     `json:"summary"`
	Token   string     `json:"token"`
}

var errStashMoved = errors.New("储藏列表或目标工作树已变化，请刷新后重新预览")

// matchStash 接收 ctx（限时上下文）、dir（仓库）、in（已选记录），返回匹配的储藏或冲突错误。
// 不允许省略序号默认取栈顶。只有列表内对象可以进入 Git 参数，不能直接采用请求中的版本表达式。
func matchStash(ctx context.Context, dir string, in stashCommand) (StashEntry, error) {
	if !stashRefRE.MatchString(in.Ref) || in.OID == "" {
		return StashEntry{}, errStashMoved
	}
	rows, err := gitListStashes(ctx, dir)
	if err != nil {
		return StashEntry{}, err
	}
	for _, entry := range rows {
		if entry.Ref == in.Ref && entry.OID == in.OID {
			return entry, nil
		}
	}
	return StashEntry{}, errStashMoved
}

// stashStatus 接收 ctx（请求上下文）与 dir（目标工作树），返回即时状态或仓库操作冲突。
// 使用完整未跟踪清单。进行中的合并、变基或未解决冲突不能与储藏恢复混用。
func stashStatus(ctx context.Context, dir string) (*Status, error) {
	if !standardGitWorkspace() {
		return nil, errors.New("请使用工作树的标准索引")
	}
	meta, err := workspacePath(ctx, dir, "--absolute-git-dir")
	if err != nil {
		return nil, err
	}
	if err = checkGitSequence(meta); err != nil {
		return nil, err
	}
	raw, err := runGit(ctx, dir, "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	st := parseStatus(raw)
	if st.Conflicted != 0 || st.HeadSHA == "" {
		return nil, errors.New("请先解决冲突并确认工作树存在初始提交")
	}
	return st, nil
}

// checkLocalBranch 接收 ctx（上下文）、dir（仓库）、name（精确分支名）、exists（要求已存在与否），返回预检错误。
// 拒绝会自动展开为其他分支的简写。使用完整本地引用，不允许从同名远端歧义推断起点。
func checkLocalBranch(ctx context.Context, dir, name string, exists bool) error {
	if err := validRef(name); err != nil {
		return err
	}
	canonical, err := runGit(ctx, dir, "check-ref-format", "--branch", name)
	if err != nil || strings.TrimSuffix(string(canonical), "\n") != name {
		return errors.New("请填写完整有效的本地分支名")
	}
	ref := "refs/heads/" + name
	list, err := runGit(ctx, dir, "for-each-ref", "--format=%(refname)", ref)
	if err != nil {
		return err
	}
	found := false
	for _, line := range strings.Split(string(list), "\n") {
		if line == ref {
			found = true
		}
	}
	if found != exists {
		return errors.New("目标分支已存在或原分支已不存在，请刷新后重新选择")
	}
	return nil
}

// inspectStash 接收 ctx（限时请求）、p（当前项目）和 in（操作及用户选择），返回可复核的文件统计或错误。
// 恢复要求干净目标，避免混入其他未提交改动。删除不修改工作树，仍核对来源和项目绑定。
func inspectStash(ctx context.Context, p *Project, in stashCommand) (stashPreview, error) {
	var view stashPreview
	root, common, err := gitWriteScope(ctx, expandHome(p.LocalDir))
	if err != nil {
		return view, err
	}
	switch in.Action {
	case "branch":
		if err = checkLocalBranch(ctx, root, in.Branch, false); err != nil {
			return view, err
		}
	case "apply", "pop", "drop":
		if in.Branch != "" {
			return view, errors.New("仅新建恢复分支时可指定分支名")
		}
	default:
		return view, errors.New("请选择应用、弹出、恢复分支或删除")
	}
	view.Entry, err = matchStash(ctx, root, in)
	if err != nil {
		return view, err
	}
	target, err := stashStatus(ctx, root)
	if err != nil {
		return view, err
	}
	if in.Action != "drop" && target.Dirty() {
		return view, errors.New("请先提交或储藏当前改动，再恢复到干净的工作树")
	}
	view.Head, view.Branch = target.HeadSHA, target.Branch
	// 统计包含第三父提交中独立保存的未跟踪文件，禁止外部差异程序和内容转换。
	stat, err := runGit(ctx, root, "stash", "show", "--include-untracked", "--no-ext-diff", "--no-textconv", "--stat", "--stat-count=80", view.Entry.OID)
	if err != nil {
		return view, err
	}
	view.Summary = strings.TrimSpace(string(stat))
	meta, err := workspacePath(ctx, root, "--absolute-git-dir")
	if err != nil {
		return view, err
	}
	ids, err := gitDirectoryIDs(root, common, meta)
	if err != nil || p.Archived {
		return view, errStashMoved
	}
	view.Token, err = partialDigest(p.ID, p.UpdatedAt, root, common, ids, view, in.Action, in.RestoreIndex, in.Branch)
	return view, err
}

// handleStashPreview 接收 w（响应流）、r（操作和储藏标识），无返回值。读取失败或序号漂移时拒绝签发本次预览。
func (m *Module) handleStashPreview(w http.ResponseWriter, r *http.Request) {
	p, _, ok := m.project(w, r)
	if !ok {
		return
	}
	var in stashCommand
	if !decode(w, r, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), readTimeout)
	defer cancel()
	view, err := inspectStash(ctx, p, in)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, view)
}

// saveBranchStash 接收 ctx（上下文）、dir（工作树）、action（创建或切换）和 name（目标分支），返回储藏回执或风险提示。
// 切换前通过唯一标记从完整列表定位真实对象，并核对其第一父提交与原分支起点一致。保存后有新增改动就停止切换。
func saveBranchStash(ctx context.Context, dir, action, name string) (*StashEntry, error) {
	if err := checkLocalBranch(ctx, dir, name, action == "switch"); err != nil {
		return nil, err
	}
	before, err := stashStatus(ctx, dir)
	if err != nil || !before.Dirty() {
		return nil, err
	}
	marker := "dashbord-" + uuid.NewString()
	msg := marker + " 切换到 " + name
	if _, err = runGit(ctx, dir, "stash", "push", "-u", "-m", msg); err != nil {
		return nil, fmt.Errorf("自动储藏未确认，已停止切换，请在变更页按 %s 核对工作树和 Stash", marker)
	}
	rows, err := gitListStashes(ctx, dir)
	if err == nil {
		for _, row := range rows {
			if !strings.Contains(row.Message, marker) || row.Base != before.HeadSHA {
				continue
			}
			after, err := stashStatus(ctx, dir)
			if err != nil || after.Dirty() || after.HeadSHA != before.HeadSHA || after.Branch != before.Branch {
				return nil, fmt.Errorf("保存后工作树发生变化，已停止切换，请核对 Stash %s", row.OID)
			}
			return &row, nil
		}
	}
	return nil, fmt.Errorf("无法核对自动储藏对象，已停止切换，请在变更页查找 %s", marker)
}

// restoreStash 接收 ctx（上下文）、dir（目标工作树）、in（批准的动作）、view（重读的预览），返回执行结果或恢复指引。
// 应用只按完整对象号进行。弹出拆为应用、验证、再核对序号与删除，冲突或序号变化时不继续删除。
func restoreStash(ctx context.Context, dir string, in stashCommand, view stashPreview) ([]byte, error) {
	entry := view.Entry
	var result []byte
	if in.Action != "drop" {
		if in.Action == "branch" {
			if _, err := runGit(ctx, dir, "switch", "-c", in.Branch, entry.Base); err != nil {
				return nil, errors.New("新建恢复分支未完成，请刷新分支和工作区，原储藏保留")
			}
			st, err := stashStatus(ctx, dir)
			if err != nil || st.Branch != in.Branch || st.HeadSHA != entry.Base || st.Dirty() {
				return nil, errors.New("新分支状态已变化，已停止应用，请检查当前分支和原储藏")
			}
		}
		args := []string{"stash", "apply"}
		if in.RestoreIndex {
			args = append(args, "--index")
		}
		out, err := runGit(ctx, dir, append(args, entry.OID)...)
		if err != nil {
			return nil, fmt.Errorf("应用未完成，原储藏 %s 保留，请检查当前分支、冲突及已写入的文件，不要重复应用", entry.OID)
		}
		result = out
		st, err := stashStatus(ctx, dir)
		if err != nil || in.Action == "branch" && (st.HeadSHA != entry.Base || st.Branch != in.Branch) || in.Action != "branch" && (st.HeadSHA != view.Head || st.Branch != view.Branch) {
			return nil, errors.New("应用后无法核对工作树，请检查改动与分支，原储藏保留")
		}
		if in.Action != "pop" {
			return result, nil
		}
	}
	// drop 仅接受 reflog 序号。紧挨写命令重新解析，外部插入导致原位置改变时绝不自动改用另一序号。
	if _, err := matchStash(ctx, dir, in); err != nil {
		if in.Action == "pop" {
			return nil, errors.New("应用已完成，储藏列表已变化，未执行删除，请刷新后核对")
		}
		return nil, err
	}
	out, err := runGit(ctx, dir, "stash", "drop", entry.Ref)
	if err != nil {
		if in.Action == "pop" {
			return nil, errors.New("应用已完成，删除回执不确定，请重新读取储藏列表，不要重复应用")
		}
		return nil, errors.New("无法确认删除结果，请重新读取储藏列表")
	}
	return append(result, out...), nil
}

// handleGitStash 接收 w（响应流）、r（写入请求），无返回值。锁内重新核对批准，操作失败也通知界面读取实际状态。
func (m *Module) handleGitStash(w http.ResponseWriter, r *http.Request) {
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	var in stashCommand
	if !decode(w, r, &in) {
		return
	}
	release, ok := m.acquireGitOperation(w, r, p, "stash")
	if !ok {
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), readTimeout)
	defer cancel()
	var out []byte
	var err error
	if in.Action == "push" {
		st, e := stashStatus(ctx, dir)
		if e != nil {
			writeErr(w, 409, e)
			return
		}
		if st.Changed == 0 && (!in.IncludeUntracked || st.Untracked == 0) {
			writeErr(w, 409, errors.New("没有可按当前范围储藏的改动"))
			return
		}
		args := []string{"stash", "push"}
		if in.IncludeUntracked {
			args = append(args, "-u")
		}
		if msg := strings.TrimSpace(in.Message); msg != "" {
			args = append(args, "-m", msg)
		}
		out, err = runGit(ctx, dir, args...)
	} else {
		view, e := inspectStash(ctx, p, in)
		if e != nil {
			writeErr(w, 409, e)
			return
		}
		if in.Token == "" || in.Token != view.Token {
			writeErr(w, 409, errStashMoved)
			return
		}
		out, err = restoreStash(ctx, dir, in, view)
	}
	m.changed("请刷新本机储藏与工作树 · " + p.Name)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	st, _ := m.refreshStatusResponse(ctx, p, dir)
	rows, _ := gitListStashes(ctx, dir)
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, map[string]any{"ok": true, "output": strings.TrimSpace(string(out)), "status": st, "stashes": rows, "project": p})
}
