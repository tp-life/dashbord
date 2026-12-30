// 项目工作树清单按需读取，工作目录和占用信息只在请求内存在。任务引用沿用项目模块已有的分支关联。
package projects

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"dashbord/modules/projects/domain/repository"
)

// treeRow 是单个工作树的设备视图。移除只读服务端重算的阻断原因，不接收客户端判断。
type treeRow struct {
	taskTree
	Main      bool     `json:"main"`
	Current   bool     `json:"current"`
	Locked    bool     `json:"locked"`
	Changes   int      `json:"changes"`
	Untracked int      `json:"untracked"`
	Ignored   int      `json:"ignored"`
	Scripts   []Script `json:"scripts"`
	manifest  string
	Port      int       `json:"port"`
	Occupied  bool      `json:"occupied"`
	Tasks     []string  `json:"tasks"`
	PIDs      []int     `json:"pids"`
	Runs      []RunInfo `json:"runs"`
	Blockers  []string  `json:"blockers"`
	Problem   string    `json:"problem,omitempty"`
	meta      string
}

// treeCatalog 保存一次清单的共同基线。目录漂移和项目重绑必须使确认失效。
type treeCatalog struct {
	Base     workspaceBase     `json:"base"`
	Branches map[string]string `json:"branches"`
	Target   string            `json:"target"`
	Known    bool              `json:"processes_known"`
	Rows     []treeRow         `json:"rows"`
	ws       taskWorkspace
}

// treeBindings 无参数，返回所有项目绑定的本机目录或查询错误，包括已归档、暂时回收的项目。
// 单条只读查询不加写锁，不在数据库事务中等待文件系统。真实路径与字面路径都保留，避免误删符号链接所在目录。
func (s *Store) treeBindings() ([]string, error) {
	rows, err := s.db.Query("SELECT local_dir FROM projects_items WHERE local_dir <> ''")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var paths []string
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		path, err := filepath.Abs(expandHome(raw))
		if err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for _, path := range paths {
		if real, err := filepath.EvalSymlinks(path); err == nil && real != path {
			paths = append(paths, real)
		}
	}
	return paths, nil
}

// treeMeta 接收 ctx（限时请求）、ws（当前仓库）和 tree（清单目标），返回核实的私有目录或身份错误。
// 附属目录必须在该仓库的 worktrees 下，且反向链接必须指回此工作树，避免对错绑路径读写设备配置。
func treeMeta(ctx context.Context, ws taskWorkspace, tree taskTree) (string, error) {
	mismatch := errors.New("目录、提交或工作树注册信息已变化，请重新读取")
	root, common, err := gitWriteScope(ctx, tree.Path)
	if err != nil || root != tree.Path || common != ws.Base.Common {
		return "", mismatch
	}
	meta, err := workspacePath(ctx, root, "--absolute-git-dir")
	if err != nil {
		return "", mismatch
	}
	if tree.Path == ws.main {
		if meta != common {
			return "", mismatch
		}
	} else {
		if filepath.Dir(meta) != filepath.Join(common, "worktrees") {
			return "", mismatch
		}
		back, err := os.ReadFile(filepath.Join(meta, "gitdir"))
		if err != nil {
			return "", mismatch
		}
		path := strings.TrimSuffix(string(back), "\n")
		if !filepath.IsAbs(path) {
			path = filepath.Join(meta, path)
		}
		if filepath.Clean(path) != filepath.Join(root, ".git") {
			return "", mismatch
		}
	}
	return meta, nil
}

// treeFilesSafe 接收 ctx（限时请求）和 dir（目标工作树），返回无额外文件、特殊索引标志及子模块的证据，读取失败一律阻断。
// 普通状态会忽略空目录、被忽略文件与假定未改的条目，非强制移除也可能丢失这些本机内容。
func treeFilesSafe(ctx context.Context, dir string) bool {
	extra, err := runGit(ctx, dir, "ls-files", "--others", "--directory", "-z")
	if err != nil || len(extra) > 0 {
		return false
	}
	index, err := runGit(ctx, dir, "ls-files", "-v", "--stage", "-z")
	if err != nil {
		return false
	}
	for item := range bytes.SplitSeq(index, []byte{0}) {
		if len(item) != 0 && (!bytes.HasPrefix(item, []byte("H ")) || bytes.HasPrefix(item, []byte("H 160000 "))) {
			return false
		}
	}
	return true
}

// treeMetadataSafe 接收 meta（工作树私有目录），返回是否可丢弃，无错误。Git 会连同私有目录删除历史恢复副本，故须另查。
func treeMetadataSafe(meta string) bool {
	if checkGitSequence(meta) != nil {
		return false
	}
	entries, err := os.ReadDir(meta)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, recoveryPrefix) || strings.HasSuffix(name, ".lock") || name == "locked" {
			return false
		}
	}
	return true
}

// inspectTree 接收 ctx（限时上下文）、catalog（共同基线）及 row（待补全目标），返回 Git 读取错误。
// 本地忽略规则可能隐藏重要配置。统计时同时读取忽略记录，移除资格另以更严格的文件清单判定。
func inspectTree(ctx context.Context, catalog treeCatalog, row *treeRow) error {
	meta, err := treeMeta(ctx, catalog.ws, row.taskTree)
	if err != nil {
		return err
	}
	raw, err := runGit(ctx, row.Path, "status", "--porcelain=v2", "--branch", "--no-renames", "--untracked-files=all", "--ignored=matching", "--ignore-submodules=none", "-z")
	if err != nil {
		return errors.New("无法读取工作树状态")
	}
	status := parseStatus(raw)
	if status.HeadSHA != row.Head || status.Branch != row.Branch {
		return errors.New("工作树提交或分支已变化")
	}
	row.meta = meta
	row.Changes = len(status.Files)
	row.Untracked = status.Untracked
	for record := range bytes.SplitSeq(raw, []byte{0}) {
		if bytes.HasPrefix(record, []byte("! ")) {
			row.Ignored++
		}
	}
	row.Port, err = readTreePort(meta)
	if err != nil {
		return err
	}
	row.Occupied = !treePortFree(row.Port)
	row.Scripts, row.manifest = treeCommands(row.Path)
	return nil
}

// treeCatalogFor 接收 ctx（请求上下文）和 p（项目快照），返回设备工作树投影或查询错误。
// 先释放项目查询的连接再探测工作树。单个目录失效时保留其他目录的打开入口，决不将缺失证据视作可安全移除。
func (m *Module) treeCatalogFor(ctx context.Context, p *Project) (treeCatalog, error) {
	return m.readTreeCatalog(ctx, p, "")
}

// readTreeCatalog 输入 ctx（请求上下文）、p（项目）及 only（可选目标目录），返回完整或单树清单与错误。
// 移除只重读目标目录，减少进程、任务快照和实际移除之间的间隔。其他树的嵌套关系仍由完整注册表判断。
func (m *Module) readTreeCatalog(ctx context.Context, p *Project, only string) (treeCatalog, error) {
	var c treeCatalog
	for _, key := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR"} {
		if os.Getenv(key) != "" {
			return c, errors.New("请清除宿主的 Git 目录或索引覆盖后管理工作树")
		}
	}
	ws, err := readProjectWorkspace(ctx, p)
	if err != nil {
		return c, err
	}
	c.ws, c.Base, c.Branches, c.Target = ws, ws.Base, ws.Branches, p.DefaultBranch
	if c.Target == "" {
		c.Target = ws.Base.Branch
	}
	bindings, err := m.st.treeBindings()
	if err != nil {
		return c, err
	}
	tasks, err := m.st.ListTasks(TaskFilter{ProjectID: p.ID})
	if err != nil {
		return c, err
	}
	linked := map[string][]string{}
	for _, task := range tasks {
		if task.Work == nil {
			continue
		}
		for _, ref := range task.Work.Development {
			if branch, ok := strings.CutPrefix(ref.Value, "branch:"); ok && ref.Version%2 == 1 {
				linked[branch] = append(linked[branch], fmt.Sprintf("#%d %s", task.Number, task.Title))
			}
		}
	}
	runs := m.projectRuns(p.ID)
	processes, known := treeProcesses(ctx)
	c.Known = known
	for _, tree := range ws.Trees {
		if only != "" && tree.Path != only {
			continue
		}
		if err := ctx.Err(); err != nil {
			return c, err
		}
		row := treeRow{taskTree: tree, Main: tree.Path == ws.main, Current: tree.Path == ws.Base.Root, Locked: ws.locks[tree.Path], Tasks: linked[tree.Branch]}
		for _, proc := range processes {
			if treeContains(tree.Path, proc.cwd) {
				row.PIDs = append(row.PIDs, proc.pid)
			}
		}
		slices.Sort(row.PIDs)
		for _, run := range runs {
			if run.Status == "running" && (run.Worktree == tree.Path || run.Worktree == "" && row.Current) {
				row.Runs = append(row.Runs, run)
			}
		}
		if err = inspectTree(ctx, c, &row); err != nil {
			row.Problem = err.Error()
			row.Blockers = []string{row.Problem}
		} else {
			facts := repository.TreeRemoval{Main: row.Main, Bound: row.Current, Locked: row.Locked, Identified: true, Linked: len(row.Tasks) > 0, Idle: known && len(row.PIDs) == 0 && len(row.Runs) == 0 && !row.Occupied, Nested: treeContains(tree.Path, ws.Base.Common) && !row.Main}
			for _, path := range bindings {
				if treeContains(tree.Path, path) {
					facts.Bound = true
				}
			}
			for _, path := range ws.registered {
				if path != tree.Path && treeContains(tree.Path, path) {
					facts.Nested = true
				}
			}
			// 主目录和当前目录必然不可移除，无须遍历其完整索引或进行可达性查询。
			if row.Main || row.Current {
				row.Blockers = []string{"主工作树或当前绑定目录不可移除"}
			} else {
				facts.Clean = row.Changes == 0 && row.Ignored == 0 && treeFilesSafe(ctx, row.Path)
				facts.MetadataSafe = treeMetadataSafe(row.meta)
				if head := ws.Branches[c.Target]; head != "" && tree.Branch != c.Target && validSHA(head) == nil && validSHA(tree.Head) == nil {
					_, err = runGit(ctx, ws.Base.Root, "--no-replace-objects", "merge-base", "--is-ancestor", tree.Head, head)
					facts.Integrated = err == nil
				}
				row.Blockers = facts.Blockers()
			}
		}
		c.Rows = append(c.Rows, row)
	}
	// 已失效的 Git 登记只能报告，不尝试恢复、清除或在失效路径上执行命令。
	for _, tree := range ws.unavailable {
		if only != "" && tree.Path != only {
			continue
		}
		const problem = "Git 仍有此工作树登记，但目录不可用，请在本机核对"
		c.Rows = append(c.Rows, treeRow{taskTree: tree, Tasks: linked[tree.Branch], Problem: problem, Blockers: []string{problem}})
	}
	return c, ctx.Err()
}
