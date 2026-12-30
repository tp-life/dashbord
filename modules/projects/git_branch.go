// 分支切换只接受本机预览。选择、工作树摘要和储藏均属于当前设备，不随项目同步或备份。
package projects

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// branchChoice 把名称和操作放在独立对象内，旧端无法把只读预览解释成切换或删除命令。
type branchChoice struct {
	Action    string `json:"action"`
	Name      string `json:"name"`
	Base      string `json:"base,omitempty"`
	AutoStash bool   `json:"auto_stash,omitempty"`
}

// branchCommand 没有 token 时只预览。执行时仍从服务端读取实际起点和目标，不接收命令参数。
type branchCommand struct {
	Choice branchChoice `json:"choice"`
	Token  string       `json:"token,omitempty"`
}

// branchPlan 只返回用户核对所需的信息。binding 在自动储藏后继续有效，token 还覆盖储藏前的具体改动。
type branchPlan struct {
	branchCommand
	Project       string `json:"project_id"`
	From          string `json:"from_branch"`
	Head          string `json:"from_head"`
	Target        string `json:"target"`
	Changes       int    `json:"changes"`
	root, binding string
}

var errBranchChanged = errors.New("仓库、分支或待处理文件已变化，请刷新后重新预览")

// branchEdits 接收 ctx（context.Context）、state（sequenceSnapshot，工作树状态）。
// 返回改动文件和索引证据或错误。只读取有改动的文件，同一路径下内容变化也应使自动储藏授权失效。
func branchEdits(ctx context.Context, state sequenceSnapshot) (string, error) {
	index, _, err := partialIndex(filepath.Join(state.meta, "index"))
	if err != nil {
		return "", err
	}
	root, err := os.OpenRoot(state.root)
	if err != nil {
		return "", errBranchChanged
	}
	defer root.Close()
	// 不跟随文件链接，处理删除和仅暂存版本。总量受限，避免长时间占用仓库操作锁。
	budget := int64(1 << 30)
	buf := make([]byte, 64<<10)
	files := make([]string, 0, len(state.files))
	for _, file := range state.files {
		part, n, e := ciFile(ctx, root, file.Path, budget, buf)
		if e != nil {
			return "", errors.New("无法核对改动内容，请先在本机保存改动")
		}
		budget -= n
		files = append(files, part)
	}
	return partialDigest(state.version, sha256.Sum256(index), files)
}

// inspectBranch 接收 ctx（限时请求）、p（*Project，当前绑定）及 choice（branchChoice，分支和储藏选项）。
// 返回可核对的基线或冲突。只允许本地引用，禁止借同名远端隐式建分支，也不能为了不可用的目标先移走当前改动。
func (m *Module) inspectBranch(ctx context.Context, p *Project, choice branchChoice) (branchPlan, error) {
	view := branchPlan{Project: p.ID, branchCommand: branchCommand{Choice: choice}}
	if (choice.Action != "switch" && choice.Action != "create" && choice.Action != "delete") ||
		(choice.Action != "create" && choice.Base != "") || (choice.Action == "delete" && choice.AutoStash) ||
		choice.Name == "" || choice.Name != strings.TrimSpace(choice.Name) || !standardGitWorkspace() || p.Archived {
		return view, errBranchChanged
	}
	state, err := readSequence(ctx, p)
	if err != nil {
		return view, err
	}
	if state.Blocked != "" || state.Kind != "" || len(state.Conflicts) > 0 || state.Head == "" {
		return view, errors.New("请先确认初始提交，并完成或中止其他 Git 操作")
	}
	if err = checkLocalBranch(ctx, state.root, choice.Name, choice.Action != "create"); err != nil {
		return view, err
	}
	ws, err := readProjectWorkspace(ctx, p)
	if err != nil || ws.Base.Root != state.root || ws.Base.Common != state.common || ws.Base.Head != state.Head || ws.Base.Branch != state.Branch {
		return view, errBranchChanged
	}
	view.root, view.From, view.Head, view.Changes = state.root, state.Branch, state.Head, len(state.files)
	if choice.Action == "create" {
		view.Target = state.Head
		if choice.Base != "" {
			view.Target = ws.Branches[choice.Base]
		}
	} else {
		view.Target = ws.Branches[choice.Name]
		for _, trees := range [][]taskTree{ws.Trees, ws.unavailable} {
			for _, tree := range trees {
				if tree.Branch == choice.Name {
					return view, errors.New("目标分支已在工作树中检出，请先核对工作树清单")
				}
			}
		}
	}
	if (len(view.Target) != 40 && len(view.Target) != 64) || validSHA(view.Target) != nil {
		return view, errors.New("目标本地分支或起点已失效")
	}
	// Git 的安全删除也可能按上游判断。另核对当前提交已包含本地目标，避免尚未合入当前历史的分支被删除。
	if choice.Action == "delete" {
		if _, err = runGit(ctx, state.root, "--no-replace-objects", "merge-base", "--is-ancestor", view.Target, state.Head); err != nil {
			return view, errors.New("目标分支尚未合入当前提交或无法核对，请保留分支")
		}
	}
	identity, err := gitDirectoryIDs(state.root, state.common, state.meta)
	if err != nil {
		return view, err
	}
	view.binding, err = partialDigest(p.ID, ws.Base, identity, choice, view.Target)
	if err != nil {
		return view, err
	}
	edits := state.version
	if choice.Action != "delete" {
		edits, err = branchEdits(ctx, state)
		if err != nil {
			return view, err
		}
	}
	// 目录遍历期间项目可能已改绑。数据库短查询只在 Git 调用结束后执行，不跨命令持有事务。
	current, err := m.st.GetProject(p.ID)
	if err != nil || current.Archived || current.LocalDir != p.LocalDir || !current.UpdatedAt.Equal(p.UpdatedAt) || ctx.Err() != nil {
		return view, errBranchChanged
	}
	view.Token, err = partialDigest(view.binding, edits)
	return view, err
}

// applyBranch 接收 ctx（限时请求）、p（*Project）和 plan（branchPlan，持锁后核对的预览）。
// 返回已创建的储藏、Git 输出和错误。储藏改变了索引，因此单独重读绑定与目标，并要求工作树已干净才继续。
func (m *Module) applyBranch(ctx context.Context, p *Project, plan branchPlan) (*StashEntry, []byte, error) {
	in := plan.Choice
	var saved *StashEntry
	if in.AutoStash && plan.Changes > 0 {
		var err error
		saved, err = saveBranchStash(ctx, plan.root, in.Action, in.Name)
		if err != nil {
			return saved, nil, err
		}
		fresh, e := m.inspectBranch(ctx, p, in)
		if saved == nil || e != nil || fresh.binding != plan.binding || fresh.Changes != 0 {
			return saved, nil, errBranchChanged
		}
	}
	// 不允许覆盖忽略文件或猜测远端分支。创建时只使用已确认的完整对象号，避免重新解析同名标签。
	args := []string{"--no-replace-objects", "checkout", "--no-guess", "--no-overwrite-ignore", "--no-recurse-submodules"}
	switch in.Action {
	case "switch":
		args = append(args, in.Name, "--")
	case "create":
		args = append(args, "--no-track", "-b", in.Name, plan.Target, "--")
	case "delete":
		args = []string{"--no-replace-objects", "branch", "-d", "--", in.Name}
	default:
		return saved, nil, errBranchChanged
	}
	out, err := runGit(ctx, plan.root, args...)
	return saved, out, err
}

// handleGitBranch 接收 w（http.ResponseWriter）、r（*http.Request），无返回值。预览不写仓库。
// 确认时按项目和仓库互斥，命令失败或回执不一致时只提示检查实际结果，不重放、不自动弹出储藏。
func (m *Module) handleGitBranch(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	p, _, ok := m.project(w, r)
	var in branchCommand
	if !ok || !decode(w, r, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), readTimeout)
	defer cancel()
	if in.Token != "" {
		release, ok := m.acquireGitOperation(w, r, p, "branch")
		if !ok {
			return
		}
		defer release()
	}
	plan, err := m.inspectBranch(ctx, p, in.Choice)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	if in.Token == "" {
		writeJSON(w, 200, plan)
		return
	}
	if plan.Token != in.Token {
		writeErr(w, 409, errBranchChanged)
		return
	}
	saved, out, err := m.applyBranch(ctx, p, plan)
	defer m.changed("请核对本机分支与储藏 · " + p.Name)
	// 即使 Git 返回零，检出钩子也可能已移动分支。回读须同时验证当前分支、完整提交以及本地引用是否确实存在。
	var st *Status
	var refs []Ref
	if err == nil {
		current, e := m.st.GetProject(p.ID)
		if e != nil || current.LocalDir != p.LocalDir || current.Archived || !current.UpdatedAt.Equal(p.UpdatedAt) {
			err = errBranchChanged
		} else {
			st, err = m.refreshStatusResponse(ctx, p, plan.root)
		}
	}
	if err == nil {
		refs, err = gitRefs(ctx, plan.root)
		found := false
		for _, ref := range refs {
			if ref.Kind == "local" && ref.Name == in.Choice.Name {
				found = in.Choice.Action == "delete" || (ref.Current && ref.SHA == plan.Target)
			}
		}
		if in.Choice.Action == "delete" {
			if found || st.HeadSHA != plan.Head || st.Branch != plan.From {
				err = errBranchChanged
			}
		} else if !found || st.Detached || st.Branch != in.Choice.Name || st.HeadSHA != plan.Target {
			err = errBranchChanged
		}
	}
	if err != nil {
		hint := "操作结果未确认，请先刷新分支和工作树"
		if saved != nil {
			hint += "，改动保留在变更页 Stash " + saved.OID
		}
		writeErr(w, 409, fmt.Errorf("%s。%w", hint, err))
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "token": plan.Token, "output": strings.TrimSpace(string(out)), "stashed": saved != nil, "saved": saved, "status": st, "refs": refs, "project": p})
}
