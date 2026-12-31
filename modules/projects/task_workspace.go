// 任务工作区是设备本地的即时投影。分支创建、工作树创建和编辑器启动各需独立确认，不进入任务草稿或同步队列。
package projects

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dashbord/modules/projects/domain/board"
	"dashbord/modules/projects/domain/disclosure"
	"github.com/go-chi/chi/v5"
)

// workspaceBase 绑定用户看到的项目、任务、目录与起点。只接受服务端重新解析得到的真实路径，绝不直接使用请求路径执行。
type workspaceBase struct {
	ProjectVersion time.Time `json:"project_version"`
	TaskVersion    time.Time `json:"task_version"`
	Root           string    `json:"root"`
	Common         string    `json:"common"`
	Head           string    `json:"head"`
	Branch         string    `json:"branch"`
}

// taskTree 来自 Git 工作树清单。游离状态仍可打开，不能把空名称作为稳定分支关联。
type taskTree struct {
	Path   string `json:"path"`
	Branch string `json:"branch"`
	Head   string `json:"head"`
}

// taskWorkspace 只投影本机分支及起点，避免将提交正文和仓库配置带入任务。
type taskWorkspace struct {
	Base     workspaceBase     `json:"base"`
	Branches map[string]string `json:"branches"`
	Trees    []taskTree        `json:"trees"`
	// 仅在任务工作区返回本机目录身份摘要，供后续交接复核。目录不可读或已锁定时不提供对应版本。
	TemplateScope  string            `json:"template_scope,omitempty"`
	HandoffSession *assistantSession `json:"handoff_session,omitempty"`
	TreeVersions   map[string]string `json:"tree_versions,omitempty"`
	// 主工作树和 Git 锁由服务端保管，不能使用客户端传回的标志授权移除。
	main        string
	locks       map[string]bool
	registered  []string
	unavailable []taskTree
}

// workspaceAction 表示一次明确选择。创建分支不切换当前工作树，新工作树必须使用全新目录。
type workspaceAction struct {
	Base      workspaceBase `json:"base"`
	Action    string        `json:"action"`
	Name      string        `json:"name"`
	Directory string        `json:"directory"`
	Start     string        `json:"start"`
	StartHead string        `json:"start_head"`
	Tree      taskTree      `json:"tree"`
	Editor    string        `json:"editor"`
}

// workspacePath 接收 ctx（限时上下文）、dir（已绑定目录）及 flag（固定查询参数），返回真实目录或 Git、路径错误。
// 先解析符号链接，避免通过同一仓库的多个路径别名绕过互斥和版本检查。
func workspacePath(ctx context.Context, dir, flag string) (string, error) {
	out, err := runGit(ctx, dir, "rev-parse", "--path-format=absolute", flag)
	if err != nil {
		return "", err
	}
	path := strings.TrimSuffix(string(out), "\n")
	if !filepath.IsAbs(path) {
		return "", errors.New("无法解析仓库绝对目录")
	}
	return filepath.EvalSymlinks(path)
}

// treeVersion 接收 tree（Git 列出的工作树），返回本机仓库及所选工作树的目录版本，读取失败返回空串。
// 原地替换的克隆可能具有相同分支与提交。绑定真实目录身份，不使用会随普通文件编辑变化的目录时间。
// 起点另行核对，导入代理回报时同一分支可以继续提交。摘要只用于本机比较，不授予目录访问权，不同步或备份。
func (ws taskWorkspace) treeVersion(tree taskTree) string {
	if ws.locks[tree.Path] {
		return ""
	}
	ids, err := gitDirectoryIDs(ws.Base.Root, ws.Base.Common, tree.Path)
	if err != nil {
		return ""
	}
	return timelineHash([]any{"task-tree/v1", ws.Base.Root, ws.Base.Common, tree.Path, tree.Branch, ids})
}

// readTaskWorkspace 接收 ctx（限时上下文）、p（项目）和 t（所属任务），返回当前工作区或项目、仓库读取错误。
// 仅授权项目根目录对应的仓库，误绑到上级仓库内的普通子目录时禁止隐式扩大操作范围。
func readTaskWorkspace(ctx context.Context, p *Project, t *Task) (taskWorkspace, error) {
	if t.ProjectID != p.ID {
		return taskWorkspace{}, errors.New("请核对任务归属")
	}
	ws, err := readProjectWorkspace(ctx, p)
	ws.Base.TaskVersion = t.UpdatedAt
	return ws, err
}

// readProjectWorkspace 接收 ctx（请求上下文）和 p（绑定项目），返回仓库工作树和本地分支快照或错误。
// 工作树清单由 Git 维护，任务面板与项目面板共用单一解析入口，主目录不能根据用户当前绑定位置猜测。
func readProjectWorkspace(ctx context.Context, p *Project) (taskWorkspace, error) {
	ws, err := readProjectTrees(ctx, p)
	if err != nil {
		return ws, err
	}
	refs, err := gitRefs(ctx, ws.Base.Root)
	if err != nil {
		return ws, err
	}
	for _, ref := range refs {
		if ref.Kind == "local" {
			ws.Branches[ref.Name] = ref.SHA
		}
	}
	return ws, nil
}

// readProjectTrees 接收 ctx（限时上下文）和 p（本机项目），返回工作树及锁状态或目录、仓库读取错误。
// 手工交接只需工作树清单。将分支详情留给工作区界面，避免逐项复核时反复扫描无关标签、远端分支和提交标题。
func readProjectTrees(ctx context.Context, p *Project) (taskWorkspace, error) {
	ws := taskWorkspace{Branches: map[string]string{}, Trees: []taskTree{}, locks: map[string]bool{}}
	if p.Archived || p.LocalDir == "" {
		return ws, errors.New("请核对归档状态和本机仓库绑定")
	}
	dir, err := filepath.Abs(expandHome(p.LocalDir))
	if err != nil {
		return ws, err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return ws, err
	}
	root, err := workspacePath(ctx, dir, "--show-toplevel")
	if err != nil || dir != root {
		return ws, errors.New("请先绑定本机 Git 工作树根目录")
	}
	common, err := workspacePath(ctx, dir, "--git-common-dir")
	if err != nil {
		return ws, err
	}
	ws.Base = workspaceBase{ProjectVersion: p.UpdatedAt, Root: root, Common: common}
	// 使用零字节边界读取目录，含空格和换行的真实路径不能被分拆成另一条工作树记录。
	raw, err := runGit(ctx, root, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return ws, err
	}
	for position, record := range strings.Split(string(raw), "\x00\x00") {
		var tree taskTree
		stale, locked := false, false
		for _, entry := range strings.Split(record, "\x00") {
			field, value, _ := strings.Cut(entry, " ")
			switch field {
			case "worktree":
				tree.Path = value
			case "branch":
				tree.Branch = strings.TrimPrefix(value, "refs/heads/")
			case "HEAD":
				tree.Head = value
			case "locked":
				locked = true
			case "prunable", "bare":
				stale = true
			}
		}
		if tree.Path != "" {
			ws.registered = append(ws.registered, tree.Path)
		}
		if position == 0 {
			ws.main = tree.Path
		}
		if locked {
			ws.locks[tree.Path] = true
		}
		// 失效记录不得作为任务的打开候选，但项目清单需明确提示，避免在同一目录重复登记。
		if stale && tree.Path != "" && tree.Head != "" {
			ws.unavailable = append(ws.unavailable, tree)
		}
		if stale || !filepath.IsAbs(tree.Path) || tree.Head == "" {
			continue
		}
		if tree.Path == root {
			ws.Base.Head, ws.Base.Branch = tree.Head, tree.Branch
		}
		ws.Trees = append(ws.Trees, tree)
	}
	if ws.Base.Head == "" || strings.Trim(ws.Base.Head, "0") == "" {
		return ws, errors.New("请先在绑定的工作树创建首个提交")
	}
	return ws, nil
}

// same 接收 old（用户预览时的基线），返回是否仍为同一工作上下文，无异常。绝对时刻按值比较，不依赖序列化前时区。
func (b workspaceBase) same(old workspaceBase) bool {
	return b.ProjectVersion.Equal(old.ProjectVersion) && b.TaskVersion.Equal(old.TaskVersion) && b.Root == old.Root && b.Common == old.Common && b.Head == old.Head && b.Branch == old.Branch
}

// openTaskTree 接收 ctx（请求上下文）、ws（刚重读的清单）和 in（目标与编辑器），返回工作树漂移、程序不可用或启动错误。
// 清单可能含已失效的工作树。启动前再次验证目标本身的根目录、公共目录和实际提交，禁止打开被替换的路径。
func (m *Module) openTaskTree(ctx context.Context, ws taskWorkspace, in workspaceAction) error {
	if !hasDisplay() {
		return errors.New("本机没有图形会话")
	}
	available := false
	for _, app := range m.openers() {
		if app.Kind == "editor" && app.ID == in.Editor {
			available = true
			break
		}
	}
	if !available {
		return errors.New("编辑器不可用，请重新选择")
	}
	for _, tree := range ws.Trees {
		if tree != in.Tree {
			continue
		}
		root, err := workspacePath(ctx, tree.Path, "--show-toplevel")
		if err != nil || root != tree.Path {
			break
		}
		common, err := workspacePath(ctx, root, "--git-common-dir")
		if err != nil || common != ws.Base.Common {
			break
		}
		st, err := gitStatus(ctx, root)
		if err != nil || st.HeadSHA != tree.Head || st.Branch != tree.Branch {
			break
		}
		args, err := m.openCommand(in.Editor, root, root)
		if err != nil {
			return err
		}
		return launchDetached(args, root)
	}
	return errors.New("工作树已变化，请刷新后重新选择")
}

// createTaskBranch 接收 ctx（限时上下文）、ws（持锁后的仓库快照）及 in（分支、可选目录和起点），返回新建结果或冲突。
// 只从已核对的完整提交创建新引用，不强制复用旧目录、移动分支、切换当前工作树或自动暂存本机修改。
func createTaskBranch(ctx context.Context, ws taskWorkspace, in workspaceAction) error {
	target, sha, err := planBranch(ctx, ws, in)
	if err != nil {
		return err
	}
	if in.Action == "branch" {
		_, err = runGit(ctx, ws.Base.Root, "branch", "--no-track", in.Name, sha)
		return err
	}
	// 同级新目录仅由当前请求原子创建。Git 失败可能已创建分支或部分文件，保留现场，禁止自动清理。
	if err = os.Mkdir(target, 0700); err != nil {
		return errors.New("目标目录已存在或没有创建权限")
	}
	args := []string{"worktree", "add", "-b", in.Name, target, sha}
	if in.Action == "checkout" {
		args = []string{"worktree", "add", "--no-guess-remote", target, in.Name}
	}
	if _, err = runGit(ctx, ws.Base.Root, args...); err != nil {
		return fmt.Errorf("请核对分支和保留的目录 %s 后再操作：%w", target, err)
	}
	return nil
}

// planBranch 接收 ctx（限时请求）、ws（仓库快照）和 in（所选起点、分支和目录），返回新目录、提交和预检错误。
// 预览不预留目录。复用分支只允许明确指定未占用的本地引用，禁止根据远端同名引用推测。
func planBranch(ctx context.Context, ws taskWorkspace, in workspaceAction) (string, string, error) {
	if in.Action != "branch" && in.Action != "worktree" && in.Action != "checkout" {
		return "", "", errors.New("未知的工作区操作")
	}
	if err := board.ValidateDevelopmentRef("branch:" + in.Name); err != nil {
		return "", "", err
	}
	if err := validRef(in.Name); err != nil {
		return "", "", err
	}
	if _, err := runGit(ctx, ws.Base.Root, "check-ref-format", "--branch", in.Name); err != nil {
		return "", "", errors.New("分支名称不可用")
	}
	existing, exists := ws.Branches[in.Name]
	sha := ws.Base.Head
	if in.Start != "" {
		sha = ws.Branches[in.Start]
	}
	if in.Action == "checkout" {
		if !exists || in.Start != in.Name {
			return "", "", errors.New("请选择已有本地分支")
		}
		for _, tree := range ws.unavailable {
			if tree.Branch == in.Name {
				return "", "", errors.New("该分支尚有失效的工作树登记，请先在本机核对")
			}
		}
		for _, tree := range ws.Trees {
			if tree.Branch == in.Name {
				return "", "", errors.New("分支已在其他工作树检出")
			}
		}
		sha = existing
	} else if exists {
		return "", "", errors.New("分支已存在，可直接选择关联")
	}
	if sha == "" || sha != in.StartHead || validSHA(sha) != nil {
		return "", "", errors.New("起点已变化，请重新预览")
	}
	if in.Action == "branch" {
		return "", sha, nil
	}
	name, err := sanitizeRepoDirName(in.Directory)
	if err != nil || name != in.Directory || strings.HasPrefix(name, ".") {
		return "", "", errors.New("请填写新的同级目录名称")
	}
	target := filepath.Join(filepath.Dir(ws.Base.Root), name)
	if _, err = os.Lstat(target); !os.IsNotExist(err) {
		return "", "", errors.New("目标目录已存在或不可访问")
	}
	for _, path := range ws.registered {
		if path == target {
			return "", "", errors.New("该目录仍有工作树注册记录")
		}
	}
	return target, sha, nil
}

// handleTaskWorkspace 接收 w（响应流）及 r（项目与任务标识，写入另含预览快照），无返回值，失败返回可重读错误。
// 按项目、公共仓库的顺序取得执行权，遇忙直接退出。只读项目和任务时不持有长事务，Git 期间不占数据库连接。
func (m *Module) handleTaskWorkspace(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	// 只有交接窗口需要绑定本机身份和停止代次。普通工作区不加载 AI 状态，不逐项读取目录身份。
	handoff := r.Method == http.MethodGet && r.URL.Query().Get("handoff") == "1"
	var access assistantAccess
	var templateWindow confirmationWindow
	if handoff {
		epoch := m.st.restoreEpoch.Load()
		access.project, access.task = chi.URLParam(r, "id"), chi.URLParam(r, "tid")
		// 只给交接读取登记可撤销上下文。停用或用户停止助手时中断 Git 子进程，普通工作区不受影响。
		var enabled bool
		access.generation, enabled = m.st.aiRuns.begin(access.project)
		if !enabled {
			writeErr(w, http.StatusConflict, errAIContext)
			return
		}
		var release func()
		ctx, release = m.st.aiRuns.register(ctx, access.project)
		defer release()
		access.owner = m.aiOwner(r)
		if ctx.Err() != nil || access.generation != m.st.aiRuns.generation(access.project) {
			writeErr(w, http.StatusConflict, errAIContext)
			return
		}
		templateWindow = confirmationForOwner(access.owner, epoch)
	}
	p, _, ok := m.project(w, r)
	if !ok {
		return
	}
	if handoff && (access.owner == "" || !disclosure.Reviewable(p.AIPolicy)) {
		writeErr(w, http.StatusForbidden, errors.New("当前项目不可交接，请核对身份与项目 AI 使用限制"))
		return
	}
	var in workspaceAction
	write := r.Method == http.MethodPost
	if write {
		if !decode(w, r, &in) {
			return
		}
		release, ok := m.acquireGitOperation(w, r, p, "任务工作区")
		if !ok {
			return
		}
		defer release()
		// 预览与确认之间可发生重绑，先重新读取项目，再按真实公共目录尝试加锁。
		current, err := m.st.GetProject(p.ID)
		if err != nil {
			storeErr(w, err)
			return
		}
		p = current
		if strings.TrimSpace(p.LocalDir) == "" || p.Archived {
			writeErr(w, http.StatusConflict, errors.New("仓库绑定已变化"))
			return
		}
		common, err := workspacePath(ctx, expandHome(p.LocalDir), "--git-common-dir")
		if err != nil || common != in.Base.Common {
			writeErr(w, http.StatusConflict, errors.New("仓库绑定已变化"))
			return
		}

	}
	t, err := m.st.taskRow(chi.URLParam(r, "tid"))
	if err != nil {
		storeErr(w, err)
		return
	}
	ws, err := readTaskWorkspace(ctx, p, t)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if !write {
		if handoff {
			ws.TreeVersions = make(map[string]string, len(ws.Trees))
			for _, tree := range ws.Trees {
				if version := ws.treeVersion(tree); version != "" {
					ws.TreeVersions[tree.Path] = version
				}
			}
			// Git 查询可能耗时较长，复核身份、停止代次与任务归属后才能将签名交给窗口。签名不是导出许可。
			if !m.st.aiSessionCurrent(ctx, p.ID, t.ID, p.UpdatedAt, t.UpdatedAt) || access.owner != m.aiOwner(r) ||
				ctx.Err() != nil || access.generation != m.st.aiRuns.generation(p.ID) || !templateWindow.current(m.st) {
				writeErr(w, http.StatusConflict, errAIContext)
				return
			}
			session := access.session(aiPolicySnapshot{Policy: p.AIPolicy, Updated: p.UpdatedAt}, t.UpdatedAt)
			ws.HandoffSession = &session
			ws.TemplateScope = templateScope(p.ID, templateWindow)
		}
		writeJSON(w, http.StatusOK, ws)
		return
	}
	if !ws.Base.same(in.Base) {
		writeErr(w, http.StatusConflict, errors.New("任务或工作区已变化，请重新读取"))
		return
	}
	if in.Action == "checkout" {
		writeErr(w, 400, errors.New("请在项目工作树中预览已有分支"))
		return
	}
	if in.Action == "open" {
		err = m.openTaskTree(ctx, ws, in)
	} else {
		err = createTaskBranch(ctx, ws, in)
		if err == nil {
			m.changed("已创建任务分支")
		}
	}
	if err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
