// 脚本型本地 CI 复用项目的脚本定义和控制台。选择、授权、进程及检查证据绑定本机，不入库、不同步、不备份。
package projects

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"dashbord/modules/projects/domain/ci"
	"dashbord/modules/projects/domain/repository"
	"dashbord/modules/projects/domain/script"
	"github.com/go-chi/chi/v5"
)

// localCIRunID 只用于 Git 写入请求。省略字段表示没有启用检查，显式空值表示已选择但没有有效回执。
type localCIRunID string

// UnmarshalJSON 接收 raw（[]byte，客户端提交的运行号），返回解码错误或缺失回执错误。
// 只有字段出现时才会调用。拒绝空串、空值和重复字段，避免已启用的检查降级为普通 Git 写入。
func (id *localCIRunID) UnmarshalJSON(raw []byte) error {
	var value string
	if *id != "" || json.Unmarshal(raw, &value) != nil || strings.TrimSpace(value) == "" {
		return errLocalCIRun
	}
	*id = localCIRunID(value)
	return nil
}

// localCIRequest 只引用已登记脚本。历史操作提供已有预览的摘要，推送目标始终从实际跟踪分支解析。
type localCIRequest struct {
	Purpose string `json:"purpose"`
	Script  string `json:"script_id"`
	History string `json:"history,omitempty"`
	Token   string `json:"token,omitempty"`
	Run     string `json:"run_id,omitempty"`
}

// localCISnapshot 随运行记录保留。只允许一次 Git 写入消费，轮询和查看日志不会消耗凭据。
type localCISnapshot struct {
	check  ci.LocalCheck
	used   atomic.Bool
	window platformWindow
	// 期限只限制启动，不限制进程正常运行。目录身份用于等待启动锁后的最后检查，不写入日志。
	expires time.Time
	workdir [2]uint64
}

// localCIView 是启动前的可读依据，包含脚本及实际工作树。账号、带认证的地址和环境变量均不进入回执。
type localCIView struct {
	Project     string `json:"project_id"`
	Purpose     string `json:"purpose"`
	History     string `json:"history,omitempty"`
	Run         string `json:"run_id,omitempty"`
	Script      Script `json:"script"`
	Root        string `json:"root"`
	Head        string `json:"head"`
	Branch      string `json:"branch"`
	Target      string `json:"target,omitempty"`
	Destination string `json:"destination,omitempty"`
	Files       int    `json:"files"`
	Digest      string `json:"digest"`
	Token       string `json:"token,omitempty"`
	check       ci.LocalCheck
	push        repoBatchPlan
	workdir     [2]uint64
}

var errLocalCIRun = errors.New("找不到匹配的本机检查，请重新运行")

// localCIScripts 接收 p（项目）与 root（工作树根），返回可选短脚本、版本或配置读取错误。
// 只读取项目自己的脚本快照，不持有数据库事务执行文件扫描。自定义变量、内嵌凭据和链接到仓库外的目录均不作为检查入口。
func (m *Module) localCIScripts(p *Project, root string) ([]Script, string, error) {
	rows, _, version, err := m.scriptsOf(p, root)
	if err != nil {
		return nil, "", err
	}
	out := []Script{}
	for _, sc := range rows {
		if sc.Long || sc.HasEnv || script.HasInlineCredential(sc.Command) || !filepath.IsLocal(sc.Dir) {
			continue
		}
		dir := filepath.Join(root, filepath.FromSlash(sc.Dir))
		actual, e := filepath.EvalSymlinks(dir)
		if e != nil || actual != dir {
			continue
		}
		info, e := os.Stat(actual)
		if e == nil && info.IsDir() {
			out = append(out, sc)
		}
	}
	return out, version, nil
}

// inspectLocalCI 以 ctx（限时请求）、p（已锁定的项目）和 in（脚本与用途）重建预览，返回实际执行依据或阻断原因。
// 手动检查允许编辑中的文件。写入前检查只允许脚本看到与暂存区或待推送提交一致的 Git 可见内容。
func (m *Module) inspectLocalCI(ctx context.Context, p *Project, in localCIRequest) (localCIView, error) {
	view := localCIView{Project: p.ID, Purpose: in.Purpose, History: in.History}
	root, common, err := gitWriteScope(ctx, expandHome(p.LocalDir))
	if err != nil {
		return view, err
	}
	rows, version, err := m.localCIScripts(p, root)
	if err != nil {
		return view, err
	}
	for _, sc := range rows {
		if sc.ID == in.Script {
			if view.Script.ID != "" {
				return view, errScriptChanged
			}
			view.Script = sc
		}
	}
	if view.Script.ID == "" {
		return view, errScriptChanged
	}
	// 相同路径和相同提交也可能来自另一份克隆。工作树、公共目录、脚本目录必须在取证前后保持同一物理身份。
	wd := filepath.Join(root, filepath.FromSlash(view.Script.Dir))
	identity, err := gitDirectoryIDs(root, common, wd)
	if err != nil {
		return view, err
	}
	view.workdir = identity[2]
	status, err := gitStatus(ctx, root)
	if err != nil || status.Conflicted != 0 {
		return view, errors.New("请确认 Git 状态可读并解决冲突")
	}
	view.Root, view.Branch, view.Head = root, status.Branch, status.HeadSHA
	// 跳过工作区检查的索引项可能使 Git 状态误报干净，不能用它证明提交或推送的输入。
	if in.Purpose != "manual" {
		flags, e := runGit(ctx, root, "ls-files", "-v", "-z", "--")
		if e != nil {
			return view, errCITree
		}
		for _, row := range bytes.Split(flags, []byte{0}) {
			if len(row) > 0 && !bytes.HasPrefix(row, []byte("H ")) {
				return view, errors.New("存在跳过检查或特殊索引项，请先在本机核对")
			}
		}
	}
	op := in.History
	switch in.Purpose {
	case "commit", "amend":
		for _, f := range status.Files {
			if f.Kind == "untracked" || f.Worktree != "." {
				return view, errors.New("提交前检查要求工作树与暂存区一致，请先处理未暂存或未跟踪文件")
			}
		}
	case "push":
		if op != "" || status.Dirty() {
			return view, errors.New("推送前检查要求工作树干净，请先处理本地更改")
		}
		// 使用现有的单一上游解析和固定提交参数，避免默认 push 配置额外发送其他分支、标签或子模块。
		choice := repoBatchChoice{Action: repository.BatchPush, Version: p.UpdatedAt}
		view.push, err = m.inspectRepoBatch(ctx, p, choice)
		if err != nil {
			return view, err
		}
		view.Target, view.Destination = view.push.Target, view.push.Destination
		op, err = view.push.fingerprint(p, choice)
		if err != nil {
			return view, err
		}
	}
	view.Digest, view.Files, err = ciTreeDigest(ctx, root, common)
	if err != nil {
		return view, err
	}
	// 项目版本和脚本版本均参与批准。即使仓库干净，切换同内容分支或替换命令也必须重新确认。
	command, err := partialDigest(p.UpdatedAt, view.Script, version)
	if err != nil {
		return view, err
	}
	after, err := gitDirectoryIDs(root, common, wd)
	if err != nil || !slices.Equal(identity, after) {
		return view, errCITree
	}
	tree, err := partialDigest(view.Digest, view.Head, view.Branch, identity)
	if err != nil {
		return view, err
	}
	view.check = ci.LocalCheck{Project: p.ID, Purpose: in.Purpose, Operation: op, Script: in.Script, Command: command, Tree: tree}
	return view, view.check.Validate()
}

// localCIRun 接收 project、id、purpose（string，当前项目、运行号、用途），返回对应运行或空指针。
// 在运行表锁内仅取得指针，归属字段创建后只读。后续读取进程状态、工作树和撤销批准均不占用表锁。
func (m *Module) localCIRun(project, id, purpose string) *ScriptRun {
	m.runs.mu.Lock()
	run := m.runs.byID[id]
	m.runs.mu.Unlock()
	if run == nil || run.ci == nil || run.ProjectID != project || run.ci.check.Purpose != purpose {
		return nil
	}
	return run
}

// localCIReaderKey 仅在本次检查、提交或推送调用链上传递已鉴权请求，不写入运行记录或后台任务。
type localCIReaderKey struct{}

// localCICurrent 接收 ctx（context.Context，当前操作）和 run（*ScriptRun，本机检查记录）。
// 返回检查是否属于当前身份、数据集和启用周期，无错误。取证或等待远端返回后要重新判断，不能将运行号当成授权。
func (m *Module) localCICurrent(ctx context.Context, run *ScriptRun) bool {
	r, ok := ctx.Value(localCIReaderKey{}).(*http.Request)
	return ok && run != nil && run.ci != nil && m.scriptAccessAllowed() &&
		run.ci.window.current(m, r) && ctx.Err() == nil
}

// invalidateLocalCI 接收 ctx（context.Context，原请求）、project、id、purpose、history（string，写入范围及历史预览号），无返回值或异常。
// Git 在复核脚本之前已发现目标漂移时永久撤销同一回执。无关请求及未选择检查的普通操作不影响其他运行。
func (m *Module) invalidateLocalCI(ctx context.Context, project, id, purpose, history string) {
	if id == "" {
		return
	}
	run := m.localCIRun(project, id, purpose)
	if m.localCICurrent(ctx, run) && (purpose == "push" || run.ci.check.Operation == history) {
		run.ci.used.Store(true)
	}
}

// verifyLocalCI 接收 ctx（已持仓库操作权的请求）、p（项目）、id（运行号）、purpose（用途）、history（历史摘要）和 consume（是否即将写入）。
// 返回经复核的预览或过期错误。目录重绑是明确的输入变化，切回旧目录也不能重新放行。
func (m *Module) verifyLocalCI(ctx context.Context, p *Project, id, purpose, history string, consume bool) (localCIView, error) {
	run := m.localCIRun(p.ID, id, purpose)
	if !m.localCICurrent(ctx, run) {
		return localCIView{}, errLocalCIRun
	}
	if run.binding != p.LocalDir {
		run.ci.used.Store(true)
		return localCIView{}, errLocalCIRun
	}
	info := run.snapshot()
	evidence := run.ci
	if err := evidence.check.Accept(evidence.check, info.Status, info.ExitCode, info.TimedOut || evidence.used.Load()); err != nil {
		return localCIView{}, err
	}
	view, err := m.inspectLocalCI(ctx, p, localCIRequest{Purpose: purpose, History: history, Script: info.ScriptID})
	// 目录扫描与远端核对可能跨越切换用户。其他窗口既不能取得原回执，也不能通过构造错误输入消费它。
	if !m.localCICurrent(ctx, run) {
		return view, errLocalCIRun
	}
	if err != nil {
		// 上游消失、工作树不再干净等情况会在生成摘要前被拦截。不能在还原输入后恢复这份旧回执。
		// 请求被浏览器取消或核对超时没有给出漂移证据，允许稍后再次核对，但本次绝不放行。
		if ctx.Err() == nil {
			evidence.used.Store(true)
		}
		return view, err
	}
	if err = evidence.check.Accept(view.check, info.Status, info.ExitCode, evidence.used.Load()); err != nil {
		// 已观测到输入漂移后即使磁盘内容再次还原，也不得重新启用同一份放行依据。
		evidence.used.Store(true)
		return view, err
	}
	if consume && !evidence.used.CompareAndSwap(false, true) {
		return view, errLocalCIRun
	}
	return view, nil
}

// handleLocalCI 接收 w（响应流）、r（项目检查请求），无 Go 返回值。输入失效返回冲突，启动只接受刚核对过的单次授权。
// 预览与启动分别占用项目和公共仓库锁，脚本运行期间释放锁。结束后和真正写入时重新取证，绝不自动提交或推送。
func (m *Module) handleLocalCI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	window := m.platformWindow(r)
	var in localCIRequest
	if !decodeProjectRequest(w, r, &in) {
		return
	}
	// 先消费启动票据再查目录。即使本次取证失败、未取得仓库锁或目录已改绑，也不能复用此次确认。
	step := chi.URLParam(r, "step")
	binding := window.ciBinding(chi.URLParam(r, "id"), "local")
	approval, ok := m.localCIApprovals.claimCI(in.Token, binding, time.Now())
	if !ok || (step == "launch") != (in.Token != "") || !window.current(m, r) || !m.scriptAccessAllowed() {
		writeErr(w, 409, errScriptChanged)
		return
	}
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	release, ok := m.acquireGitOperation(w, r, p, "本地 CI")
	if !ok {
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(context.WithValue(r.Context(), localCIReaderKey{}, r), readTimeout)
	defer cancel()
	switch step {
	case "list":
		root, _, err := gitWriteScope(ctx, dir)
		if err != nil {
			writeErr(w, 409, err)
			return
		}
		rows, _, err := m.localCIScripts(p, root)
		if err != nil {
			writeErr(w, 409, err)
			return
		}
		if !window.current(m, r) || !m.scriptAccessAllowed() {
			writeErr(w, 409, errScriptChanged)
			return
		}
		writeJSON(w, 200, rows)
		return
	case "result":
		// 旧页面只发送运行号。新页面同时提交所选脚本，错位时不向它交付另一脚本的成功证据。
		if in.Script != "" {
			run := m.localCIRun(p.ID, in.Run, in.Purpose)
			if run == nil || run.ScriptID != in.Script {
				writeErr(w, 409, errLocalCIRun)
				return
			}
		}
		view, err := m.verifyLocalCI(ctx, p, in.Run, in.Purpose, in.History, false)
		if err != nil {
			writeErr(w, 409, err)
			return
		}
		// 返回已核对的运行身份，避免页面把另一任务的成功结果用于当前提交。
		view.Run = in.Run
		writeJSON(w, 200, view)
		return
	case "preview", "launch":
		// 两个阶段共用下方的取证流程，启动时不得直接信任浏览器所见的命令。
	default:
		writeErr(w, 400, errors.New("未知的检查操作"))
		return
	}
	view, err := m.inspectLocalCI(ctx, p, in)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	raw, err := json.Marshal(view.check)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	digest := sha256.Sum256(raw)
	if ctx.Err() != nil || !window.current(m, r) || !m.scriptAccessAllowed() {
		writeErr(w, 409, errScriptChanged)
		return
	}
	if step == "preview" {
		view.Token = m.localCIApprovals.issueCI(binding, digest, time.Now())
		if view.Token == "" {
			writeErr(w, 429, errors.New("未完成的检查确认较多，请稍后再试"))
			return
		}
		writeJSON(w, 200, view)
		return
	}
	if ctx.Err() != nil || !approval.accepts(digest, time.Now()) {
		writeErr(w, 409, errors.New("批准已过期或检查内容变化，请重新预览"))
		return
	}
	sc := view.Script
	sc.ci = &localCISnapshot{check: view.check, window: window, expires: approval.expires, workdir: view.workdir}
	run, err := m.startScriptForRequest(p, view.Root, sc, r)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	writeJSON(w, 200, run.snapshot())
}

// pushWithLocalCI 接收 ctx（任务上下文）、p（已锁定项目）、id（成功运行号），返回单仓回执或错误。
// 在读取凭据、访问网络前拒绝失效检查。独立的远端执行路径只允许快进固定分支，未知结果不会自动重发。
func (m *Module) pushWithLocalCI(ctx context.Context, p *Project, id string) (string, error) {
	// 单仓推送共用受限远端执行器。检查自身也会等待 Git，必须从检查开始前就固定授权周期。
	access := m.batchAccess()
	if access == "" {
		return "", errBatchRevoked
	}
	inspect, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	view, err := m.verifyLocalCI(inspect, p, id, "push", "", false)
	if err != nil {
		return "", err
	}
	choice := repoBatchChoice{Action: repository.BatchPush, Version: p.UpdatedAt, access: access}
	result := m.runBatchRemote(ctx, p, choice, view.push, id)
	if result.Outcome != "success" {
		return "", errors.New(result.Message)
	}
	return result.Message, nil
}
