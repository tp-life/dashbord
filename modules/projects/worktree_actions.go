// 工作树预览与确认使用相同的服务端计划。所有写操作都在项目和仓库公共目录的执行权内重新读取，不自动重试。
package projects

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// treeRequest 仅携带选择和上一轮确认摘要，程序、命令及实际目录由服务端解析。
type treeRequest struct {
	workspaceAction
	Port     int    `json:"port"`
	ScriptID string `json:"script_id"`
	Token    string `json:"token"`
}

// treePlan 是用户可见的执行预览。私有目录和命令来源的证据不随回执公开。
type treePlan struct {
	Tree        taskTree `json:"tree"`
	Port        int      `json:"port"`
	Command     string   `json:"command,omitempty"`
	Target      string   `json:"target,omitempty"`
	Token       string   `json:"token"`
	meta        string
	directories [][2]uint64
	script      Script
}

// treeDirectories 接收 base（workspaceBase，当前绑定）及 plan（treePlan，服务端解析的实际目标）。
// 返回目录身份序列或错误。创建前目标尚不存在，绑定其父目录；其他动作同时绑定工作树和 Git 私有目录。
func treeDirectories(base workspaceBase, plan treePlan) ([][2]uint64, error) {
	if plan.meta == "" {
		return gitDirectoryIDs(base.Root, base.Common, filepath.Dir(plan.Tree.Path))
	}
	return gitDirectoryIDs(base.Root, base.Common, plan.Tree.Path, plan.meta)
}

var treeScriptName = regexp.MustCompile("^[A-Za-z0-9_][A-Za-z0-9_:./-]*$")

// treeCommands 接收 dir（已核实的工作树根），返回可预览的根目录命令和清单摘要。无法核实时隐藏运行入口，仍可查看文件状态。
// 只允许安全的命令名称，拒绝解释来自仓库的任意参数。清单正文可能包含秘密，只保留服务端摘要。
func treeCommands(dir string) ([]Script, string) {
	files := map[string][]byte{}
	for _, name := range []string{"GNUmakefile", "Makefile", "makefile", "Justfile", "justfile", ".justfile", "package.json", "go.mod", "Cargo.toml"} {
		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return nil, ""
		}
		data, err := readHead(path, (1<<20)+1)
		if err != nil || int64(len(data)) != info.Size() {
			return nil, ""
		}
		files[name] = data
	}
	digest, err := partialDigest(files)
	if err != nil {
		return nil, ""
	}
	var scripts []Script
	for _, sc := range detectScriptsAt(dir, []string{"."}) {
		if treeScriptName.MatchString(sc.Name) {
			scripts = append(scripts, sc)
		}
	}
	return scripts, digest
}

// checkPort 接收 path（目标目录）和 port（本机 TCP 端口），返回占用、配置不明或范围错误。未启动的兄弟工作树也保留端口选择。
func (c treeCatalog) checkPort(path string, port int) error {
	if port == 0 {
		return nil
	}
	if port < 1024 || port > 65535 {
		return errors.New("端口应为 1024 至 65535")
	}
	for _, other := range c.Rows {
		if other.Path == path {
			continue
		}
		if other.Problem != "" {
			return errors.New("存在无法核实端口的工作树，请先处理")
		}
		if other.Port == port {
			return errors.New("该端口已分配给其他工作树")
		}
	}
	if !treePortFree(port) {
		return errors.New("本机端口被占用或无法监听")
	}
	return nil
}

// prepareTree 接收 ctx（请求上下文）、id（项目标识）、c（刚读取的清单）与 in（动作选择），返回可确认计划或冲突。
// 每次都使用服务器真实路径。只绑定所选操作涉及的状态，避免无关目录出现新进程使打开编辑器的确认失效。
func prepareTree(ctx context.Context, id string, c treeCatalog, in treeRequest) (treePlan, error) {
	var plan treePlan
	if !c.Base.same(in.Base) {
		return plan, errors.New("项目或仓库已变化，请刷新")
	}
	var manifest string
	if in.Action == "worktree" || in.Action == "checkout" {
		path, sha, err := planBranch(ctx, c.ws, in.workspaceAction)
		if err != nil {
			return plan, err
		}
		plan.Tree = taskTree{Path: path, Head: sha, Branch: in.Name}
		plan.Port = in.Port
	} else {
		var found *treeRow
		for i := range c.Rows {
			if c.Rows[i].taskTree == in.Tree {
				found = &c.Rows[i]
				break
			}
		}
		if found == nil || found.Problem != "" {
			return plan, errors.New("目标工作树已变化或不可用，请重新读取")
		}
		plan.Tree, plan.Port, plan.meta = found.taskTree, found.Port, found.meta
		switch in.Action {
		case "open":
			if in.Editor == "" {
				return plan, errors.New("请先选择编辑器")
			}
		case "remove":
			if len(found.Blockers) > 0 {
				return plan, errors.New(strings.Join(found.Blockers, "。"))
			}
			plan.Target = c.Target
		case "port":
			if len(found.Runs) > 0 {
				return plan, errors.New("请先停止该工作树的运行命令")
			}
			plan.Port = in.Port
			// 将原端口也纳入确认，避免覆盖另一窗口刚刚写入的新值。
			manifest = strconv.Itoa(found.Port)
		case "run":
			for _, sc := range found.Scripts {
				if sc.ID == in.ScriptID {
					plan.script = sc
					break
				}
			}
			if plan.script.ID == "" || found.manifest == "" {
				return plan, errors.New("工作树命令已失效，请重新读取")
			}
			if len(found.Runs) > 0 && plan.Port != 0 {
				return plan, errors.New("此工作树端口已有运行命令使用")
			}
			plan.Command = plan.script.Command
			manifest = found.manifest
		default:
			return plan, errors.New("未知的工作树操作")
		}
	}
	if in.Action != "open" && in.Action != "remove" {
		if err := c.checkPort(plan.Tree.Path, plan.Port); err != nil {
			return plan, err
		}
	}
	// 请求摘要不包含自己，项目、目录、原始选择、实际分支和执行内容任一变化均需重新确认。
	in.Token = ""
	ids, err := treeDirectories(c.Base, plan)
	if err != nil {
		return plan, err
	}
	plan.directories = ids
	token, err := partialDigest(id, c.Base, in, plan, plan.meta, ids, manifest, c.Branches[plan.Target])
	plan.Token = token
	return plan, err
}

// handleWorktrees 接收 w（响应）与 r（清单请求），无返回值。设备信息禁止缓存，超时或仓库不可用时返回错误。
func (m *Module) handleWorktrees(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	p, _, ok := m.project(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	catalog, err := m.treeCatalogFor(ctx, p)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	writeJSON(w, 200, catalog)
}

// handleTreePreview 接收 w（响应）与 r（用户选择），返回预览或阻断原因，无 Go 返回值。预览不创建目录、不启动程序。
func (m *Module) handleTreePreview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	p, _, ok := m.project(w, r)
	var in treeRequest
	if !ok || !decode(w, r, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	catalog, err := m.treeCatalogFor(ctx, p)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	plan, err := prepareTree(ctx, p.ID, catalog, in)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	writeJSON(w, 200, plan)
}

// handleTreeWrite 接收 w（响应）和 r（工作树确认），无返回值。脚本必须走原运行接口，避免扩大 Git 动作授权。
func (m *Module) handleTreeWrite(w http.ResponseWriter, r *http.Request) {
	p, _, ok := m.project(w, r)
	var in treeRequest
	if !ok || !decode(w, r, &in) {
		return
	}
	if in.Action == "run" {
		writeErr(w, 400, errors.New("请通过项目命令入口启动"))
		return
	}
	m.executeTree(w, r, p, in)
}

// executeTree 接收 w、r（HTTP 上下文）、p（当前项目）和 in（用户确认），无返回值，失败写冲突响应。
// 持锁重新核实目录、命令、关联、端口与提交。Git 操作期间不持有数据库事务，不能假定外部进程遵守本机锁。
func (m *Module) executeTree(w http.ResponseWriter, r *http.Request, p *Project, in treeRequest) {
	w.Header().Set("Cache-Control", "private, no-store")
	if in.Token == "" {
		writeErr(w, 409, errors.New("请先预览工作树操作"))
		return
	}
	release, ok := m.acquireGitOperation(w, r, p, "工作树")
	if !ok {
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	only := ""
	if in.Action == "remove" || in.Action == "open" {
		only = in.Tree.Path
	}
	c, err := m.readTreeCatalog(ctx, p, only)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	plan, err := prepareTree(ctx, p.ID, c, in)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	// 进程探测和命令清单读取期间项目可能被同步改绑。用独立短查询复核，不持有数据库事务等待 Git。
	latest, err := m.st.GetProject(p.ID)
	if err != nil || latest.Archived || latest.LocalDir != p.LocalDir || !latest.UpdatedAt.Equal(p.UpdatedAt) ||
		plan.Token != in.Token || ctx.Err() != nil {
		writeErr(w, 409, errors.New("工作树预览已失效，请重新核对"))
		return
	}
	switch in.Action {
	case "open":
		err = m.openTaskTree(ctx, c.ws, in.workspaceAction)
	case "worktree", "checkout":
		err = createTaskBranch(ctx, c.ws, in.workspaceAction)
		if err == nil {
			// 检出钩子可能移动分支或改变目录。创建后再次验证身份，不把端口写入替换后的目录。
			row := treeRow{taskTree: plan.Tree}
			if inspectTree(ctx, c, &row) != nil {
				err = errors.New("已执行工作树创建，但无法确认目录、分支和起点，请刷新核对，勿重复创建")
			} else if plan.Port != 0 && (row.Port != 0 || !treePortFree(plan.Port) || saveTreePort(row.meta, plan.Port) != nil) {
				err = errors.New("工作树已创建，端口未能保存，请刷新后单独设置")
			}
		}
	case "port":
		err = saveTreePort(plan.meta, plan.Port)
	case "remove":
		// 只调用 Git 的非强制移除，不删除分支，也不自行递归清理失败的目录。
		// 忽略文件不受 Git 自己的脏目录保护，移除前最后一次核对额外文件及本机恢复区。
		row := treeRow{taskTree: plan.Tree}
		if !treeMetadataSafe(plan.meta) || !treeFilesSafe(ctx, plan.Tree.Path) ||
			inspectTree(ctx, c, &row) != nil || row.Changes != 0 || row.Ignored != 0 || row.Port != plan.Port || row.Occupied || row.meta != plan.meta {
			err = errors.New("工作树文件或恢复区已变化，请重新预览")
		} else if ids, e := treeDirectories(c.Base, plan); e != nil || !slices.Equal(ids, plan.directories) {
			err = errors.New("工作树目录已被替换，请重新预览")
		} else {
			_, err = runGit(ctx, c.Base.Root, "worktree", "remove", "--", plan.Tree.Path)
		}
	case "run":
		sc := plan.script
		sc.treeRoot, sc.treePort = plan.Tree.Path, plan.Port
		if plan.Port != 0 {
			sc.env = []EnvVar{{Key: "PORT", Value: strconv.Itoa(plan.Port)}}
		}
		var run *ScriptRun
		run, err = m.startScript(p, plan.Tree.Path, sc)
		if err == nil {
			writeJSON(w, 200, run.snapshot())
			return
		}
	}
	if in.Action != "open" && in.Action != "run" {
		m.changed("本机工作树状态已变化")
	}
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
