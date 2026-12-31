// 多仓库动作的只读预检。用户只提交项目和动作选择，不允许自定义命令行、任意工作目录或原始远端地址。
package projects

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"dashbord/modules/projects/domain/repository"
)

// repoBatchChoice 绑定项目列表版本和可选目标。空目标只允许使用界面中可核对的服务端默认值。
type repoBatchChoice struct {
	Action  repository.BatchAction `json:"action"`
	Version time.Time              `json:"updated_at"`
	Target  string                 `json:"target"`
	Ticket  string                 `json:"ticket,omitempty"`
	access  string                 // 仅服务端签发的本机授权周期。与入口请求一起传到最后一次执行检查，不接受客户端赋值。
}

// repoBatchOption 是单仓可用的分支、命令或本机应用选项。标识只用于下一次预览。
type repoBatchOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// repoBatchPlan 描述本次可见影响。执行对象与私有配置摘要只在本机重建，回执不包含凭据。
type repoBatchPlan struct {
	Action                         repository.BatchAction `json:"action"`
	Version                        time.Time              `json:"updated_at"`
	identity                       string
	ID                             string            `json:"id"`
	Name                           string            `json:"name"`
	Root                           string            `json:"root"`
	Group                          string            `json:"group"`
	Branch                         string            `json:"branch"`
	Head                           string            `json:"head"`
	Upstream                       string            `json:"upstream"`
	Ahead                          int               `json:"ahead"`
	Behind                         int               `json:"behind"`
	Changes                        int               `json:"changes"`
	Target                         string            `json:"target"`
	To                             string            `json:"to,omitempty"`
	Command                        string            `json:"command"`
	Options                        []repoBatchOption `json:"options,omitempty"`
	Reason                         string            `json:"reason,omitempty"`
	Ticket                         string            `json:"ticket,omitempty"`
	Destination                    string            `json:"destination,omitempty"`
	gitArgs                        []string
	script                         Script
	opener                         []string
	remote, ref, address, manifest string
}

// fingerprint 接收 p（项目快照）与 in（选择），返回绑定实际执行内容的本机摘要或编码错误。
// 可选项顺序、应用列表和无关分支不属于批准范围。批准票据每次随机生成，不参与二次摘要。
func (plan repoBatchPlan) fingerprint(p *Project, in repoBatchChoice) (string, error) {
	plan.Ticket, plan.Options = "", nil
	return partialDigest(p.ID, p.UpdatedAt, p.GitAccountID, in.Action, plan, plan.identity, plan.remote, plan.ref, plan.address, plan.manifest, plan.gitArgs, plan.opener, plan.script.ID)
}

// inspectRepoBatch 接收 ctx（限时请求）、p（已绑定项目）及 in（用户选择），返回工作树预览和阻断原因。
// 数据库读取与 Git 读取分开，不持有 SQLite 事务等待文件系统。实际执行必须在项目和公共仓库锁内再次调用。
func (m *Module) inspectRepoBatch(ctx context.Context, p *Project, in repoBatchChoice) (repoBatchPlan, error) {
	plan := repoBatchPlan{Action: in.Action, Version: p.UpdatedAt, ID: p.ID, Name: p.Name, Target: in.Target}
	if !standardGitWorkspace() || p.Archived || p.LocalDir == "" || !p.UpdatedAt.Equal(in.Version) {
		return plan, errBatchChanged
	}
	root, common, err := gitWriteScope(ctx, expandHome(p.LocalDir))
	if err != nil {
		return plan, errors.New("请确认项目已绑定可用的 Git 工作树根目录")
	}
	plan.Root = root
	plan.Group, err = partialDigest(common)
	if err != nil {
		return plan, err
	}
	status, err := gitStatus(ctx, root)
	if err != nil {
		return plan, errors.New("无法读取工作树状态")
	}
	plan.Head, plan.Branch, plan.Upstream = status.HeadSHA, status.Branch, status.Upstream
	plan.Ahead, plan.Behind, plan.Changes = status.Ahead, status.Behind, len(status.Files)
	meta, err := workspacePath(ctx, root, "--absolute-git-dir")
	if err != nil {
		return plan, errors.New("工作树私有目录不可用")
	}
	plan.identity, err = m.batchIdentity(p, root, common, meta, in.Action == repository.BatchPush || in.Action == repository.BatchFetch)
	if err != nil {
		return plan, err
	}
	state := repository.BatchState{Branch: plan.Branch, Upstream: plan.Upstream, Ahead: plan.Ahead, Behind: plan.Behind, Dirty: status.Dirty(), Conflict: status.Conflicted != 0, InProgress: checkGitSequence(meta) != nil}
	if err = in.Action.Check(state); err != nil {
		return plan, err
	}
	switch in.Action {
	case repository.BatchFetch, repository.BatchPush:
		err = plan.inspectRemote(ctx, p, in.Action)
	case repository.BatchSwitch:
		err = m.inspectBatchBranch(ctx, p, &plan)
	case repository.BatchTest, repository.BatchBuild:
		err = plan.inspectBatchScript(meta, in.Action)
	case repository.BatchOpen:
		err = m.inspectBatchOpener(&plan)
	}
	// 展示与执行共用同一组参数。命令仅供核对，执行时直接传参，禁止把展示文本交给 shell。
	if err == nil && len(plan.gitArgs) > 0 {
		plan.Command = "git " + strings.Join(plan.gitArgs, " ")
	}
	return plan, err
}

// inspectBatchBranch 输入 ctx（请求上下文）、p（项目）和 plan（待补全计划），返回分支存在性及占用错误。
// 只切到已有的本地分支，禁止 Git 猜测同名远端。未填统一分支时各项目分别采用自己的默认分支。
func (m *Module) inspectBatchBranch(ctx context.Context, p *Project, plan *repoBatchPlan) error {
	ws, err := readProjectWorkspace(ctx, p)
	if err != nil || ws.Base.Root != plan.Root || ws.Base.Head != plan.Head || ws.Base.Branch != plan.Branch {
		return errBatchChanged
	}
	if plan.Target == "" {
		plan.Target = p.DefaultBranch
	}
	used := map[string]bool{}
	for _, tree := range ws.Trees {
		used[tree.Branch] = true
	}
	for _, tree := range ws.unavailable {
		used[tree.Branch] = true
	}
	var choices []string
	for name := range ws.Branches {
		if !used[name] && validRef(name) == nil {
			choices = append(choices, name)
		}
	}
	slices.Sort(choices)
	for _, name := range choices {
		plan.Options = append(plan.Options, repoBatchOption{name, name})
	}
	if plan.Target == plan.Branch && plan.Target != "" {
		return errors.New("当前已在目标分支")
	}
	if !slices.Contains(choices, plan.Target) {
		return errors.New("请选择尚未检出的本地分支")
	}
	// 同一目录可能绑定到多个项目，按规范化工作树核对所有本机命令。读取锁不跨越 Git 调用。
	m.runs.mu.Lock()
	defer m.runs.mu.Unlock()
	for _, run := range m.runs.byID {
		if run.root == plan.Root && run.snapshot().Status == "running" {
			return errors.New("工作树有正在运行的项目命令")
		}
	}
	plan.To = ws.Branches[plan.Target]
	plan.gitArgs = []string{"-c", "submodule.recurse=false", "checkout", "--no-guess", "--no-overwrite-ignore", plan.Target, "--"}
	return nil
}

// inspectBatchScript 接收 meta（本机私有目录）和 action（测试或构建），补全已识别命令或返回阻断原因。
// 不从请求解析 shell 文本。验证清单与工作树端口，脚本执行入口将再次核对端口占用并登记进程。
func (plan *repoBatchPlan) inspectBatchScript(meta string, action repository.BatchAction) error {
	scripts, digest := treeCommands(plan.Root)
	plan.manifest = digest
	for _, sc := range scripts {
		if sc.Name != string(action) && !strings.HasPrefix(sc.Name, string(action)+":") {
			continue
		}
		plan.Options = append(plan.Options, repoBatchOption{sc.ID, sc.Command})
		if plan.Target == "" && sc.Name == string(action) {
			plan.Target = sc.ID
		}
		if sc.ID == plan.Target {
			plan.script = sc
		}
	}
	if plan.script.ID == "" || digest == "" {
		return errors.New("请选择工作树根目录中已识别的对应命令")
	}
	port, err := readTreePort(meta)
	if err != nil || !treePortFree(port) {
		return errors.New("本机工作树端口已占用或配置不可用")
	}
	plan.script.treeRoot, plan.script.treePort = plan.Root, port
	plan.Command = plan.script.Command
	if port != 0 {
		value := strconv.Itoa(port)
		plan.script.env = []EnvVar{{Key: "PORT", Value: value}}
		plan.Command = "PORT=" + value + " " + plan.Command
	}
	return nil
}

// inspectBatchOpener 接收 plan（目标目录与应用标识），返回白名单及应用可用性错误。没有图形会话时不尝试后台启动。
func (m *Module) inspectBatchOpener(plan *repoBatchPlan) error {
	for _, app := range m.openers() {
		if app.Kind != "editor" && app.Kind != "files" {
			continue
		}
		plan.Options = append(plan.Options, repoBatchOption{app.ID, app.Name})
		if plan.Target == "" {
			plan.Target = app.ID
		}
		if plan.Target == app.ID {
			plan.Command = "使用 " + app.Name + " 打开目录"
		}
	}
	if plan.Command == "" {
		return errors.New("当前宿主没有可用的编辑器或文件管理器")
	}
	args, err := m.openCommand(plan.Target, plan.Root, plan.Root)
	if err != nil {
		return errors.New("本机应用已不可用")
	}
	plan.opener = args
	return nil
}

// inspectRemote 接收 ctx（请求上下文）、p（项目快照）与 action（抓取或推送），返回远端配置或提交可达性错误。
// 推送同时检查读取和写入地址。只允许单个目标，使用完整提交号和上游分支的明确引用，避免隐式推送其他分支或标签。
func (plan *repoBatchPlan) inspectRemote(ctx context.Context, p *Project, action repository.BatchAction) error {
	raw, err := runGit(ctx, plan.Root, "remote")
	if err != nil {
		return errors.New("无法读取远端列表")
	}
	names := strings.Fields(string(raw))
	if action == repository.BatchFetch {
		for _, name := range names {
			if validRef(name) == nil {
				plan.Options = append(plan.Options, repoBatchOption{name, name})
			}
		}
		if plan.Target == "" {
			if slices.Contains(names, "origin") {
				plan.Target = "origin"
			} else if len(names) == 1 {
				plan.Target = names[0]
			}
		}
		plan.remote = plan.Target
	} else {
		prefix := "branch." + plan.Branch + "."
		remote, e := runGit(ctx, plan.Root, "config", "--get-all", prefix+"remote")
		branch, b := runGit(ctx, plan.Root, "config", "--get-all", prefix+"merge")
		if e != nil || b != nil {
			return errors.New("请核对分支跟踪配置")
		}
		plan.remote, plan.ref = strings.TrimSuffix(string(remote), "\n"), strings.TrimSuffix(string(branch), "\n")
		if !strings.HasPrefix(plan.ref, "refs/heads/") || validRef(plan.ref) != nil || strings.Contains(plan.ref, "\r") {
			return errors.New("上游必须是唯一的远端分支")
		}
		target := plan.remote + "/" + strings.TrimPrefix(plan.ref, "refs/heads/")
		if plan.Target != "" && plan.Target != target {
			return errors.New("上次推送目标已变化，请重新选择项目预览")
		}
		plan.Target = target
		if plan.Upstream != plan.Target {
			return errors.New("跟踪引用与推送目标不一致")
		}
	}
	if !slices.Contains(names, plan.remote) || validRef(plan.remote) != nil || strings.ContainsAny(plan.remote, "\r\n") {
		return errors.New("请选择单个已配置的远端")
	}
	addr, err := runGit(ctx, plan.Root, "remote", "get-url", "--all", "--", plan.remote)
	plan.address = strings.TrimSuffix(string(addr), "\n")
	if err != nil || plan.address == "" || strings.ContainsAny(plan.address, "\r\n") {
		return errors.New("远端地址不可用或不唯一")
	}
	// 绝对本机路径可用于本机仓库协作，但不得向它传递账号。网络地址须能按项目的公开绑定规则解析。
	binding, err := repository.ParseBinding(plan.address)
	if err != nil && (!filepath.IsAbs(plan.address) || p.GitAccountID != "") {
		return errors.New("请核对远端地址，移除内嵌凭据和查询参数")
	}
	if p.GitAccountID != "" && !binding.Matches(p.RepoRemote, "") {
		return repository.ErrDifferentRepository
	}
	plan.Destination = repository.PortableRemote(plan.address)
	if filepath.IsAbs(plan.address) {
		plan.Destination = plan.address
	}
	if action == repository.BatchFetch {
		plan.gitArgs = []string{"fetch", "--atomic", "--no-tags", "--no-prune", "--no-recurse-submodules", "--refmap=", "--", plan.remote, "refs/heads/*:refs/remotes/" + plan.remote + "/*"}
		return nil
	}
	push, err := runGit(ctx, plan.Root, "remote", "get-url", "--push", "--all", "--", plan.remote)
	if err != nil || string(push) != string(addr) {
		return errors.New("推送地址与读取地址不一致或不唯一")
	}
	up, err := runGit(ctx, plan.Root, "rev-parse", "--verify", "@{upstream}^{commit}")
	if err != nil {
		return errors.New("请先抓取上游分支")
	}
	plan.To = strings.TrimSpace(string(up))
	if validSHA(plan.Head) != nil || validSHA(plan.To) != nil {
		return errBatchChanged
	}
	if _, err = runGit(ctx, plan.Root, "--no-replace-objects", "merge-base", "--is-ancestor", plan.To, plan.Head); err != nil {
		return errors.New("当前提交不能快进上游")
	}
	plan.gitArgs = []string{"-c", "remote." + plan.remote + ".mirror=false", "push", "--porcelain", "--no-follow-tags", "--recurse-submodules=no", "--", plan.remote, plan.Head + ":" + plan.ref}
	return nil
}
