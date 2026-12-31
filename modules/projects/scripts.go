// 项目命令发现、执行与本机运行记录。自定义命令由项目保存，运行状态只在当前进程有效。
package projects

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"dashbord/modules/projects/domain/script"
	"github.com/tp-life/workbench/events"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"go.yaml.in/yaml/v3"
)

// Script 表示从项目文件识别或由用户保存的可执行命令。运行入口只接收标识，环境变量不进入运行记录。
type Script struct {
	ci      *localCISnapshot // 仅检查入口可附加本机证据，不接受客户端命令。
	ID      string           `json:"id"`     // make:build · npm:web:dev · just:test · go:test · custom-id:<uuid>
	Source  string           `json:"source"` // make | npm | pnpm | yarn | bun | just | go | cargo | custom
	Name    string           `json:"name"`
	Dir     string           `json:"dir"`     // 相对工作目录
	Command string           `json:"command"` // 命令正文
	// 标注可能长期运行的开发服务器、文件监听器等。
	Long     bool `json:"long"`
	Pinned   bool `json:"pinned,omitempty"`
	HasEnv   bool `json:"has_env,omitempty"`
	env      []EnvVar
	treeRoot string
	treePort int
	// 运行配置用独立参数启动，不继承旧脚本的登录 Shell 及未声明的凭据。
	flowOwner      string
	flowContext    context.Context // 工作流取消后，等待启动锁的排队任务不得再创建进程。
	batchAccess    string          // 批量测试、构建的本机授权周期，不保存到命令定义、运行记录或同步数据。
	profileVersion string
	profile        *script.Profile
	permit         *profilePermit // 只随启动请求携带，不进入日志、检查点或同步数据。
	program        string
	processEnv     []string
	// 仅保留本机范围和随机版本，启动锁内重查，不能将凭据明文写入公开运行记录。
	inputScope, inputRevisions string
}

const (
	maxScriptOutput = 1 << 20 // per run, tail kept
	keptRuns        = 10      // finished runs kept per project
	maxScripts      = 60      // per source file
)

var longScript = regexp.MustCompile(`(?i)^(dev|serve|start|watch|preview)([:_-].*)?$|[:_-](dev|watch|serve)$`)

// detectScripts 接收 dir（项目根目录），返回自动识别的目标列表，无错误。缺少构建文件时跳过对应来源。
func detectScripts(dir string) []Script {
	return detectScriptsAt(dir, []string{".", "web", "frontend", "ui", "client", "app"})
}

// detectScriptsAt 以 dir（根目录）与 subs（可探测的相对子目录列表）发现项目命令，缺项跳过，无错误。
// 工作树入口限制在已做文件核对的根目录，避免跟随其他分支中未经确认的子目录链接。
func detectScriptsAt(dir string, subs []string) []Script {
	var out []Script
	for _, mk := range []string{"GNUmakefile", "Makefile", "makefile"} {
		if names := makeTargets(filepath.Join(dir, mk)); len(names) > 0 {
			for _, n := range names {
				out = append(out, Script{ID: "make:" + n, Source: "make", Name: n, Dir: ".", Command: "make " + n, Long: longScript.MatchString(n)})
			}
			break
		}
	}
	for _, jf := range []string{"justfile", "Justfile", ".justfile"} {
		if names := justRecipes(filepath.Join(dir, jf)); len(names) > 0 {
			for _, n := range names {
				out = append(out, Script{ID: "just:" + n, Source: "just", Name: n, Dir: ".", Command: "just " + n, Long: longScript.MatchString(n)})
			}
			break
		}
	}
	for _, sub := range subs {
		names := packageScripts(filepath.Join(dir, sub, "package.json"))
		if len(names) == 0 {
			continue
		}
		pm := packageManager(filepath.Join(dir, sub), dir)
		for _, n := range names {
			id := pm + ":" + n
			if sub != "." {
				id = pm + ":" + sub + ":" + n
			}
			out = append(out, Script{ID: id, Source: pm, Name: n, Dir: sub, Command: pm + " run " + n, Long: longScript.MatchString(n)})
		}
	}
	if exists(filepath.Join(dir, "go.mod")) {
		for _, c := range []string{"build", "test", "vet"} {
			out = append(out, Script{ID: "go:" + c, Source: "go", Name: c, Dir: ".", Command: "go " + c + " ./..."})
		}
	}
	if exists(filepath.Join(dir, "Cargo.toml")) {
		for _, c := range []string{"build", "test", "run"} {
			out = append(out, Script{ID: "cargo:" + c, Source: "cargo", Name: c, Dir: ".", Command: "cargo " + c, Long: c == "run"})
		}
	}
	return out
}

var makeTarget = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9_./-]*)\s*:([^=]|$)`)

func makeTargets(path string) []string {
	raw, err := readHead(path, 256<<10)
	if err != nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, ln := range strings.Split(string(raw), "\n") {
		m := makeTarget.FindStringSubmatch(ln)
		if m == nil || seen[m[1]] || strings.ContainsAny(m[1], "%$") {
			continue
		}
		seen[m[1]] = true
		out = append(out, m[1])
		if len(out) >= maxScripts {
			break
		}
	}
	return out
}

var justRecipe = regexp.MustCompile(`^@?([A-Za-z_][A-Za-z0-9_-]*)(\s[^:]*)?:([^=]|$)`)

func justRecipes(path string) []string {
	raw, err := readHead(path, 256<<10)
	if err != nil {
		return nil
	}
	var out []string
	for _, ln := range strings.Split(string(raw), "\n") {
		if m := justRecipe.FindStringSubmatch(ln); m != nil && !strings.HasPrefix(m[1], "_") {
			out = append(out, m[1])
			if len(out) >= maxScripts {
				break
			}
		}
	}
	return out
}

// packageScripts returns the "scripts" of package.json in file order (JSON parses as YAML).
func packageScripts(path string) []string {
	raw, err := readHead(path, 512<<10)
	if err != nil {
		return nil
	}
	var doc struct {
		Scripts yaml.Node `yaml:"scripts"`
	}
	if yaml.Unmarshal(raw, &doc) != nil || doc.Scripts.Kind != yaml.MappingNode {
		return nil
	}
	var out []string
	for i := 0; i+1 < len(doc.Scripts.Content) && len(out) < maxScripts; i += 2 {
		n := doc.Scripts.Content[i].Value
		if strings.HasPrefix(n, "pre") || strings.HasPrefix(n, "post") {
			continue // lifecycle hooks run with their script
		}
		out = append(out, n)
	}
	return out
}

// ---------------------------------------------------------------- runs

// RunInfo 是设备本机的运行回执。工作树和端口只用于定位执行现场，不写入同步或备份。
type RunInfo struct {
	LocalCI string `json:"local_ci,omitempty"`
	// 工作流步骤必须回到流程核对前驱和清理策略，禁止把单步当作普通短任务重新启动。
	Workflow       bool       `json:"workflow,omitempty"`
	WorkflowOwner  string     `json:"workflow_owner,omitempty"`
	TimedOut       bool       `json:"timed_out,omitempty"`
	Matches        *int       `json:"matches,omitempty"`
	MatchTruncated bool       `json:"match_truncated,omitempty"`
	Worktree       string     `json:"worktree,omitempty"`
	Port           int        `json:"port,omitempty"`
	ID             string     `json:"id"`
	ProjectID      string     `json:"project_id"`
	ScriptID       string     `json:"script_id"`
	Name           string     `json:"name"`
	Command        string     `json:"command"`
	Dir            string     `json:"dir"`
	Status         string     `json:"status"` // running | success | error | cancelled
	ExitCode       int        `json:"exit_code"`
	StartedAt      time.Time  `json:"started_at"`
	FinishedAt     *time.Time `json:"finished_at,omitempty"`
}

// ScriptRun 保存本机命令的运行状态与受限输出。实际启动目录仅用于本进程内的重复启动保护。
type ScriptRun struct {
	ci        *localCISnapshot // 与进程一起回收，普通脚本没有检查权限。
	console   consoleTail
	binding   string
	directory os.FileInfo
	RunInfo
	root string
	pid  int // 仅用于工作流中断后的存活核对，禁止据此恢复停止权限。

	mu      sync.Mutex
	buf     []byte
	start   int64 // output offset of buf[0]
	stopped bool
	cancel  context.CancelFunc
	done    chan struct{}
}

// Write 接收 p（进程输出字节），返回消费长度与空错误。锁内仅保留最后一段，避免持续输出耗尽内存。
func (r *ScriptRun) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.appendOutput(p)
	return len(p), nil
}

// appendOutput 接收 p（本次写入），无返回值。调用方持有运行锁，原始匹配统计与脱敏控制台同步更新。
func (r *ScriptRun) appendOutput(p []byte) {
	r.console.appendChunk(p)
	r.buf = append(r.buf, p...)
	if over := len(r.buf) - maxScriptOutput; over > 0 {
		r.buf = append([]byte(nil), r.buf[over:]...)
		r.start += int64(over)
	}
}

// output 接收 since（原始缓冲区位置），返回内容、结束位置和截断标记，无异常。仅供本机内部处理，不能直接交给浏览器。
func (r *ScriptRun) output(since int64) (string, int64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	end := r.start + int64(len(r.buf))
	trunc := false
	if since < r.start {
		since, trunc = r.start, r.start > 0
	}
	if since > end {
		since = end
	}
	return string(r.buf[since-r.start:]), end, trunc
}

// snapshot 无参数，在运行锁内返回状态副本，无错误。输出流使用单独的一致快照。
func (r *ScriptRun) snapshot() RunInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.RunInfo
}

type scriptRuns struct {
	mu   sync.Mutex
	byID map[string]*ScriptRun
	list map[string][]*ScriptRun // project id → newest first
}

// projectRuns 接收 projectID（项目标识），返回本机运行快照列表，无错误。只在索引锁内复制指针，逐项读取时使用任务自身的锁。
func (m *Module) projectRuns(projectID string) []RunInfo {
	m.runs.mu.Lock()
	list := append([]*ScriptRun(nil), m.runs.list[projectID]...)
	m.runs.mu.Unlock()
	out := make([]RunInfo, 0, len(list))
	for _, r := range list {
		out = append(out, r.snapshot())
	}
	return out
}

// pruneRuns drops the oldest finished runs beyond keptRuns; m.runs.mu is held.
func (m *Module) pruneRuns(projectID string) {
	list := m.runs.list[projectID]
	kept, finished := list[:0], 0
	for _, r := range list {
		if r.snapshot().Status != "running" {
			if finished++; finished > keptRuns {
				delete(m.runs.byID, r.ID)
				continue
			}
		}
		kept = append(kept, r)
	}
	m.runs.list[projectID] = kept
}

// startScript 接收 p（项目快照）、dir（工作目录）及 sc（脚本），返回独立进程组的运行记录或启动错误。
// 使用登录环境解析命令，停止时可同时终止子进程。与回收提交共享启动锁，任务入册后立即释放。
func (m *Module) startScript(p *Project, dir string, sc Script) (*ScriptRun, error) {
	return m.startScriptForRequest(p, dir, sc, nil)
}

// startScriptForRequest 接收 p（*Project）、dir（string，根目录）、sc（Script，已核对命令）和 request（*http.Request，仅本地检查需要）。
// 返回运行记录或授权、目录及进程错误。只在启动前使用原请求验证身份，避免后台协程或运行记录持有请求头。
func (m *Module) startScriptForRequest(p *Project, dir string, sc Script, request *http.Request) (*ScriptRun, error) {
	baseDir := dir
	if fi, err := os.Stat(dir); err == nil && !fi.IsDir() {
		baseDir = filepath.Dir(dir)
	}
	wd := filepath.Join(baseDir, filepath.FromSlash(sc.Dir))
	if absBase, err := filepath.Abs(baseDir); err == nil {
		if absWD, err := filepath.Abs(wd); err == nil {
			rel, rerr := filepath.Rel(absBase, absWD)
			if rerr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return nil, fmt.Errorf("脚本工作目录越界：%s", sc.Dir)
			}
		}
	}
	var ctx context.Context
	var cancel context.CancelFunc
	var cmd *exec.Cmd
	if sc.profile != nil {
		if sc.profile.Kind != "task" {
			return nil, errors.New("请交给本机服务托管")
		}
		ctx, cancel = context.WithTimeout(context.Background(), time.Duration(sc.profile.Timeout)*time.Second)
		cmd = exec.Command(sc.program, sc.profile.Args...)
		cmd.Dir = wd
		cmd.Env = sc.processEnv
	} else {
		// 本地检查不接受常驻服务，超过十分钟按现有进程组取消流程回收。
		if sc.ci != nil {
			ctx, cancel = context.WithTimeout(context.Background(), 10*time.Minute)
		} else {
			ctx, cancel = context.WithCancel(context.Background())
		}
		shell := "bash"
		args := []string{"-lc", sc.Command}
		if _, err := lookPath("bash"); err != nil {
			shell, args = "sh", []string{"-c", sc.Command}
		}
		cmd = exec.Command(shell, args...)
		cmd.Dir = wd
		env := append(os.Environ(), "NO_COLOR=1", "TERM=dumb")
		for _, ev := range sc.env {
			if k := strings.TrimSpace(ev.Key); k != "" {
				env = append(env, k+"="+ev.Value)
			}
		}
		cmd.Env = env
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// 在取得启动锁前规范化路径，避免网络挂载或符号链接解析阻塞其他运行记录的读取。
	root, err := filepath.EvalSymlinks(baseDir)
	if err != nil {
		cancel()
		return nil, err
	}
	root, err = filepath.Abs(root)
	if err != nil {
		cancel()
		return nil, err
	}
	directory, err := os.Stat(wd)
	if err != nil || !directory.IsDir() {
		cancel()
		return nil, errors.New("工作目录不可用")
	}
	run := &ScriptRun{ci: sc.ci, root: root, binding: p.LocalDir, directory: directory, RunInfo: RunInfo{
		Workflow: sc.flowContext != nil, WorkflowOwner: sc.flowOwner,
		Worktree: sc.treeRoot, Port: sc.treePort, ID: uuid.NewString(), ProjectID: p.ID, ScriptID: sc.ID, Name: sc.Name, Command: sc.Command, Dir: sc.Dir,
		Status: "running", StartedAt: time.Now().UTC(),
	}, cancel: cancel, done: make(chan struct{})}
	if sc.ci != nil {
		run.LocalCI = sc.ci.check.Purpose
	}
	// 变量引用可能含凭据，跨分块脱敏完成前禁止把此类子进程原始输出发送到日志、复制和诊断入口。
	if sc.HasEnv || sc.profile != nil && len(sc.profile.Env) > 0 {
		fmt.Fprintln(run, "命令引用本机变量，已隐藏子进程输出。")
	} else {
		cmd.Stdout, cmd.Stderr = run, run
	}
	fmt.Fprintf(run, "$ %s\n", sc.Command)
	m.opMu.Lock()
	if sc.ci != nil {
		// 等待启动锁期间同步可能重绑项目或替换自定义脚本。只读重查项目版本，不在启动锁内重新扫描整个工作树。
		latest, e := m.st.GetProject(p.ID)
		actual, pathErr := filepath.EvalSymlinks(wd)
		// 目录可能被同路径的新目录替换。核对刚取得的句柄身份与批准时的物理目录，等待期间过期也必须重新预览。
		current, statErr := os.Stat(wd)
		if e != nil || latest.Archived || latest.LocalDir != p.LocalDir || !latest.UpdatedAt.Equal(p.UpdatedAt) || pathErr != nil || actual != wd ||
			statErr != nil || !os.SameFile(directory, current) || workflowIdentity(current) != sc.ci.workdir ||
			request == nil || !sc.ci.window.current(m, request) || !time.Now().Before(sc.ci.expires) {
			m.opMu.Unlock()
			cancel()
			return nil, errScriptChanged
		}
	}
	if sc.profile != nil {
		// 预检后可能发生远端写入。启动锁内再读取一次当前绑定和配置版本，拒绝过期确认。
		latest, readErr := m.st.GetProject(p.ID)
		versions, versionErr := readRunProfiles(m.st.db, p.ID, strings.TrimPrefix(sc.ID, "profile:"))
		local, inputErr := m.st.loadProfileInputs(m.st.db, p.ID, strings.TrimPrefix(sc.ID, "profile:"), sc.inputScope)
		if inputErr != nil || local.Device.Revision+"/"+local.Tree.Revision != sc.inputRevisions || readErr != nil || versionErr != nil || latest.Archived || latest.LocalDir != p.LocalDir || !latest.UpdatedAt.Equal(p.UpdatedAt) || !slices.Equal(script.Heads(versions), []string{sc.profileVersion}) {
			m.opMu.Unlock()
			cancel()
			return nil, errScriptChanged
		}
	}
	if !m.st.projectVisible(p.ID) {
		m.opMu.Unlock()
		cancel()
		return nil, errBatchChanged
	}
	// 两个入口可能同时点击。检查和登记共享启动锁，防止两个请求在对方登记之前都通过检查。
	m.runs.mu.Lock()
	// 运行记录按实际工作树隔离。旧命令入口使用项目绑定目录，端口则必须在整个宿主进程内互斥。
	for _, r := range m.runs.byID {
		if r.snapshot().Status != "running" {
			continue
		}
		sameScript := r.ProjectID == p.ID && r.ScriptID == sc.ID && r.root == root
		if sameScript || sc.treePort != 0 && r.Port == sc.treePort {
			m.runs.mu.Unlock()
			m.opMu.Unlock()
			cancel()
			return nil, fmt.Errorf("%s 已经在运行", sc.Name)
		}
	}
	m.runs.mu.Unlock()

	// 取消可能发生在等待启动锁或查询项目期间。已越过此处的进程交给持有实际运行句柄的工作协程回收。
	if sc.flowContext != nil && sc.flowContext.Err() != nil {
		m.opMu.Unlock()
		cancel()
		return nil, sc.flowContext.Err()
	}
	// 等待前驱探测或启动锁时项目可能停用后恢复，初次批准、目录、程序和任务时限均须在启动前再核对。
	if sc.profile != nil && (ctx.Err() != nil || !m.profilePermits.allowsStart(sc.permit) || !sc.permit.current(wd, sc.program)) {
		m.opMu.Unlock()
		cancel()
		return nil, errScriptChanged
	}
	// 只对批量命令核对签发时的周期。此处仍持有启动锁，与停用使用相同锁序，避免等锁期间恢复的旧批准启动进程。
	if sc.batchAccess != "" && !m.batchAuthorized(sc.batchAccess) {
		m.opMu.Unlock()
		cancel()
		return nil, errBatchRevoked
	}
	// 工作流排队、重试及单项运行都可能跨过宿主撤权。批量入口已随授权周期检查同一权限。
	if sc.batchAccess == "" && !m.scriptAccessAllowed() {
		m.opMu.Unlock()
		cancel()
		return nil, errors.New("命令执行权限已撤回，请重新核对")
	}
	if err := cmd.Start(); err != nil {
		m.opMu.Unlock()
		cancel()
		return nil, err
	}

	m.runs.mu.Lock()
	run.pid = cmd.Process.Pid
	m.runs.byID[run.ID] = run
	m.runs.list[p.ID] = append([]*ScriptRun{run}, m.runs.list[p.ID]...)
	m.pruneRuns(p.ID)
	m.runs.mu.Unlock()
	m.opMu.Unlock()

	task := events.Task{
		ID: run.ID, Kind: "script", Module: "projects", Title: p.Name + " · " + sc.Name, Status: "running",
		Link: &events.Link{Module: "projects", Tab: p.ID, Ref: "script:" + run.ID}, StartedAt: run.StartedAt,
	}
	m.publish(events.TaskEvent(task, true))

	// 无参停止协程不返回结果。进程组收到终止信号后有五秒收尾，已退出时忽略信号错误。
	go func() {
		select {
		case <-ctx.Done():
			// 正常退出也会释放超时定时器。此时进程组号可能已被复用，不再向系统发送停止信号。
			select {
			case <-run.done:
				return
			default:
			}
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
			select {
			case <-run.done:
			case <-time.After(5 * time.Second):
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
		case <-run.done:
		}
	}()
	// 无参回收协程不返回结果。等待失败转为运行状态，先在锁内完成记录，再通知界面。
	go func() {
		err := cmd.Wait()
		fin := time.Now().UTC()
		run.mu.Lock()
		run.FinishedAt = &fin
		run.ExitCode = cmd.ProcessState.ExitCode()
		run.TimedOut = errors.Is(ctx.Err(), context.DeadlineExceeded)
		// 只统计受限尾部的匹配行，输出截断必须可见。自定义成功退出码不能吞掉超时或信号终止。
		if sc.profile != nil && sc.profile.Pattern != "" && len(sc.profile.Env) == 0 {
			pattern, _ := regexp.Compile(sc.profile.Pattern)
			count := 0
			// 跳过首行命令回显或截断残片。逐行切片扫描，避免大量短行产生额外的切片数组。
			_, remaining, _ := strings.Cut(string(run.buf), "\n")
			for remaining != "" {
				var line string
				line, remaining, _ = strings.Cut(remaining, "\n")
				if pattern.MatchString(strings.TrimSuffix(line, "\r")) {
					count++
				}
			}
			run.Matches = &count
			run.MatchTruncated = run.start > 0
		}
		switch {
		case run.stopped:
			run.Status = "cancelled"
		case run.TimedOut:
			run.Status = "error"
		case sc.profile != nil && slices.Contains(sc.profile.Success, run.ExitCode), sc.profile == nil && err == nil:
			run.Status = "success"
		default:
			run.Status = "error"
		}
		status, code := run.Status, run.ExitCode
		// 最后几行与终态在同一临界区发布，避免轮询看到已完成而跳过退出码或未换行的最后一段。
		if run.TimedOut {
			run.appendOutput([]byte("\n任务超时，已终止进程组。\n"))
		}
		if run.Matches != nil {
			run.appendOutput([]byte(fmt.Sprintf("\n输出匹配 %d 行（仅统计保留的完整行）\n", *run.Matches)))
		}
		run.appendOutput([]byte(fmt.Sprintf("\n[%s，退出码 %d，用时 %s]\n", map[string]string{"success": "完成", "error": "失败", "cancelled": "已停止"}[status], code, fin.Sub(run.StartedAt).Round(100*time.Millisecond))))
		run.mu.Unlock()
		close(run.done)
		cancel()
		task.Status, task.FinishedAt = status, &fin
		if status == "error" {
			_, out, _, _ := run.consoleOutput(0)
			task.Message = fmt.Sprintf("退出码 %d · %s", code, lastLines(out, 1))
		}
		m.publish(events.TaskEvent(task, false))
		m.runs.mu.Lock()
		m.pruneRuns(p.ID)
		m.runs.mu.Unlock()
		if fresh, err := m.st.GetProject(p.ID); err == nil {
			// 本地检查可能改变文件，只刷新 Git 投影。自动重绑默认分支或远端会令刚产生的检查回执过期。
			if sc.ci != nil {
				if fresh.LocalDir == run.binding {
					refresh, stop := context.WithTimeout(context.Background(), readTimeout)
					defer stop()
					if status, err := gitStatus(refresh, run.root); err == nil {
						m.store(refresh, fresh, &status.GitSnapshot, run.root)
					}
				}
			} else {
				m.Refresh(context.Background(), fresh)
			}
		}
	}()
	return run, nil
}

// stopScript 接收 id（本机运行标识），返回是否仍有对应记录，无错误。仅活动句柄可以触发进程组取消，重复停止不会取得新权限。
func (m *Module) stopScript(id string) bool {
	m.runs.mu.Lock()
	r := m.runs.byID[id]
	m.runs.mu.Unlock()
	if r == nil {
		return false
	}
	r.mu.Lock()
	running := r.Status == "running"
	if running {
		r.stopped = true
	}
	r.mu.Unlock()
	if running {
		r.cancel()
	}
	return true
}

// stopAllScripts 无参数和返回值。仅在模块关闭时收回自有活动进程，面板卸载不能走此路径。
func (m *Module) stopAllScripts() {
	m.runs.mu.Lock()
	all := make([]*ScriptRun, 0, len(m.runs.byID))
	for _, r := range m.runs.byID {
		all = append(all, r)
	}
	m.runs.mu.Unlock()
	for _, r := range all {
		m.stopScript(r.ID)
	}
	for _, r := range all {
		select {
		case <-r.done:
		case <-time.After(6 * time.Second):
		}
	}
}

// ---------------------------------------------------------------- HTTP

// mountScripts 接收 r（模块路由），挂载命令管理接口，无返回值，重复路由由路由器处理。
func (m *Module) mountScripts(r chi.Router) {
	r.Get("/projects-hub/{id}/scripts", m.handleScripts)
	r.Put("/projects-hub/{id}/scripts/custom", m.handleCustomScripts)
	r.Post("/projects-hub/{id}/scripts/run", m.handleRunScript)
	r.Post("/projects-hub/{id}/ci/check/{step}", m.handleLocalCI)
	r.Get("/projects-hub/{id}/workflows", m.handleWorkflows)
	r.Put("/projects-hub/{id}/workflows", m.handleSaveWorkflow)
	r.Post("/projects-hub/{id}/workflows/launch", m.handleLaunchWorkflow)
	r.Get("/projects-hub/{id}/workflows/{run}/evidence", m.handleWorkflowEvidence)
	r.Post("/projects-hub/{id}/workflows/{run}/cancel", m.handleCancelWorkflow)
	r.Put("/projects-hub/{id}/run-profiles", m.handleSaveProfile)
	r.Post("/projects-hub/{id}/run-profiles/inputs", m.handleProfileInputs)
	r.Post("/projects-hub/{id}/run-profiles/launch", m.handleLaunchProfile)
	r.Post("/projects-hub/{id}/environment/check", m.handleEnvironment)
	r.Post("/projects-hub/{id}/environment/venv", m.handleEnvironmentVenv)
	r.Get("/projects-hub/{id}/console", m.handleConsoleRuns)
	r.Post("/projects-hub/{id}/console/file", m.handleConsoleFile)
	r.Get("/projects-hub/script-runs/{rid}", m.handleScriptRun)
	r.Post("/projects-hub/script-runs/{rid}/stop", m.handleStopScript)
}

// scriptsOf 接收 p（项目快照）和 dir（展开后的本机路径），返回可运行列表、编辑副本、确认版本和读取错误。
// 单文件项目没有目录级构建目标，但和目录项目共用自定义命令标识，避免改名后绕过运行中检查。
func (m *Module) scriptsOf(p *Project, dir string) ([]Script, []ProjectScript, string, error) {
	custom, binding, err := m.st.readScripts(m.st.db, p.ID)
	if err != nil {
		return nil, nil, "", err
	}
	if binding != p.LocalDir {
		return nil, nil, "", errScriptChanged
	}
	version, err := scriptRevision(p.ID, binding, custom)
	if err != nil {
		return nil, nil, "", err
	}
	out := []Script{}
	// 同步带来的项目可能尚未绑定目录。空字符串传给路径拼接会读取宿主工作目录，必须跳过所有文件探测。
	if dir != "" {
		if fi, err := os.Stat(dir); err != nil || fi.IsDir() {
			out = append(out, detectScripts(dir)...)
		}
	}
	for _, c := range custom {
		// 历史问题项只保留在编辑副本中，避免传给运行建议、任务输出和概览卡。
		if script.HasInlineCredential(c.Command) {
			continue
		}
		scDir := c.Dir
		if scDir == "" {
			scDir = "."
		}
		out = append(out, Script{
			ID:      "custom-id:" + c.ID,
			Source:  "custom",
			Name:    c.Name,
			Dir:     scDir,
			Command: c.Command,
			Long:    longScript.MatchString(c.Name),
			Pinned:  c.Pinned,
			HasEnv:  len(c.Env) > 0,
			env:     c.Env,
		})
	}
	return out, custom, version, nil
}

// handleScripts 接收 w（响应）和 r（查询请求），返回同一快照的命令与确认版本，无 Go 返回值，读取失败写入错误响应。
func (m *Module) handleScripts(w http.ResponseWriter, r *http.Request) {
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	dir := expandHome(p.LocalDir)
	if dir == "" && r.URL.Query().Get("view") != "editor" {
		writeErr(w, http.StatusBadRequest, errors.New("项目没有设置本地目录"))
		return
	}
	scripts, custom, version, err := m.scriptsOf(p, dir)
	if err != nil {
		storeErr(w, err)
		return
	}
	// 置顶卡和运行建议只读已投影的命令，不下发环境变量。运行建议也不需要本机确认值及执行记录。
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Query().Get("view") == "suggestions" {
		writeJSON(w, http.StatusOK, map[string]any{"scripts": scripts, "custom": []ProjectScript{}, "runs": []RunInfo{}, "run_targets": detectRunTargets(dir)})
		return
	}
	if r.URL.Query().Get("view") == "overview" {
		writeJSON(w, http.StatusOK, map[string]any{"scripts": scripts, "custom": []ProjectScript{}, "custom_version": version, "runs": m.projectRuns(p.ID)})
		return
	}
	var targets []RunSuggestion
	if dir != "" {
		targets = detectRunTargets(dir)
	}
	warning := ""
	if err := checkScriptCommands(custom); err != nil {
		warning = err.Error()
	}
	versions, err := readRunProfiles(m.st.db, p.ID, "")
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"profiles": profileGroups(versions), "scripts": scripts, "custom": custom, "custom_version": version, "runs": m.projectRuns(p.ID), "run_targets": targets, "custom_warning": warning})
}

// handleCustomScripts 接收 w（响应）和 r（带版本的完整草稿），无 Go 返回值。
// 请求体使用对象，旧端的裸数组不能误删已有身份，新界面提交给旧宿主也会在解码时失败。
func (m *Module) handleCustomScripts(w http.ResponseWriter, r *http.Request) {
	// 编辑便携命令不依赖本机路径。事务会检查项目可见性和版本，执行入口仍严格要求目录。
	id := chi.URLParam(r, "id")
	var in struct {
		Version string          `json:"custom_version"`
		Scripts []ProjectScript `json:"scripts"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Version == "" {
		writeErr(w, http.StatusPreconditionRequired, errScriptChanged)
		return
	}
	out, err := m.st.saveProjectScripts(id, in.Scripts, in.Version)
	if errors.Is(err, errScriptChanged) {
		writeErr(w, http.StatusConflict, err)
		return
	}
	if errors.Is(err, ErrNotFound) {
		storeErr(w, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	m.changed("项目脚本已更新")
	writeJSON(w, http.StatusOK, out)
}

// handleRunScript 接收 w（响应）和 r（命令标识与预览版本），无 Go 返回值。
// 只执行刚刚核对的服务端快照，版本过期、命令不存在或启动失败时写入错误响应。
func (m *Module) handleRunScript(w http.ResponseWriter, r *http.Request) {
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	var in struct {
		ScriptID    string       `json:"script_id"`
		Version     string       `json:"custom_version"`
		Tree        *treeRequest `json:"worktree,omitempty"`
		BatchTicket string       `json:"batch_ticket,omitempty"`
		Replay      string       `json:"replay"`
		Approval    string       `json:"approval"`
	}
	if !decode(w, r, &in) {
		return
	}
	// 历史运行只用来找回稳定标识。重读当前命令并另行确认，拒绝复用历史文本、环境或其他票据。
	if in.Replay != "" || in.Approval != "" {
		if in.Replay == "" || in.BatchTicket != "" || in.Tree != nil || in.Version != "" || in.ScriptID != "" {
			writeErr(w, 400, errScriptChanged)
			return
		}
		m.replayConsole(w, r, p, dir, in.Replay, in.Approval)
		return
	}
	// 批次只能消费测试或构建票据，禁止通过混用旧字段改变已批准的命令。
	if in.BatchTicket != "" {
		if in.Tree != nil || in.ScriptID != "" || in.Version != "" {
			writeErr(w, 400, errors.New("请单独确认批量命令"))
			return
		}
		m.applyRepoBatch(w, r, p, in.BatchTicket, true)
		return
	}
	// 工作树启动仍走项目脚本入口，不能通过 Git 写接口绕开宿主对脚本能力的限制。
	if in.Tree != nil {
		if in.Tree.Action != "run" || in.ScriptID != "" {
			writeErr(w, 400, errors.New("请单独确认工作树命令"))
			return
		}
		m.executeTree(w, r, p, *in.Tree)
		return
	}
	scripts, _, version, err := m.scriptsOf(p, dir)
	if err != nil {
		storeErr(w, err)
		return
	}
	// 自定义命令改名后仍用原标识。启动前必须再次核对版本，避免旧按钮执行后来替换的命令。
	for _, sc := range scripts {
		if sc.ID == in.ScriptID {
			if sc.Source == "custom" && in.Version != version {
				writeErr(w, http.StatusConflict, errScriptChanged)
				return
			}
			run, err := m.startScript(p, dir, sc)
			if err != nil {
				writeErr(w, http.StatusConflict, err)
				return
			}
			writeJSON(w, http.StatusOK, run.snapshot())
			return
		}
	}
	writeErr(w, http.StatusNotFound, errors.New("没有这个命令（项目文件可能已变化，请刷新）"))
}

// consoleRun 接收 w（http.ResponseWriter）和 r（*http.Request），返回可见项目的内存任务和完整查询参数。
// 读取和停止共用归属检查。参数损坏时写入 400，归属缺失、歧义、错位或已回收时写入 404，失败均返回两个空值。
func (m *Module) consoleRun(w http.ResponseWriter, r *http.Request) (*ScriptRun, url.Values) {
	w.Header().Set("Cache-Control", "private, no-store")
	// URL.Query 会忽略无法解码的参数，可能把损坏的增量请求误作全量读取，或从残留参数中取得停止权限。
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("运行请求参数无效"))
		return nil, nil
	}
	// 运行标识不能代替项目归属。只在索引锁内复制指针，随后单独只读查询项目可见性，避免持锁等待数据库。
	project := query.Get("project")
	m.runs.mu.Lock()
	run := m.runs.byID[chi.URLParam(r, "rid")]
	m.runs.mu.Unlock()
	if len(query["project"]) != 1 || project == "" || run == nil || run.ProjectID != project || !m.st.projectVisible(project) {
		writeErr(w, http.StatusNotFound, errors.New("运行记录不存在（只保留在内存里，重启后清空）"))
		return nil, nil
	}
	return run, query
}

// handleScriptRun 接收 w（响应）和 r（运行标识和脱敏偏移），返回同一时刻的状态与安全输出，无 Go 返回值。已回收项目不可读。
func (m *Module) handleScriptRun(w http.ResponseWriter, r *http.Request) {
	run, query := m.consoleRun(w, r)
	if run == nil {
		return
	}
	// 首次读取可省略游标。非法数值不能静默退回零，否则客户端会把整段日志当成增量重复拼接。
	var since int64
	if positions, provided := query["since"]; provided {
		// 位置必须是一个无符号十进制数。保留 63 位，转换到运行缓冲区的有符号偏移时不会发生溢出。
		value, err := strconv.ParseUint(query.Get("since"), 10, 63)
		if len(positions) != 1 || err != nil {
			writeErr(w, 400, errors.New("日志位置无效，请重新读取"))
			return
		}
		since = int64(value)
	}
	info, out, next, trunc := run.consoleOutput(since)
	writeJSON(w, http.StatusOK, map[string]any{"run": info, "output": out, "next": next, "truncated": trunc})
}

// handleStopScript 接收 w（响应）与 r（被选中的运行标识），无返回值。只显式停止对应进程组，折叠面板从不调用。
func (m *Module) handleStopScript(w http.ResponseWriter, r *http.Request) {
	run, _ := m.consoleRun(w, r)
	if run == nil {
		return
	}
	if !m.stopScript(run.ID) {
		writeErr(w, http.StatusNotFound, errors.New("运行记录不存在"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// scriptAccessAllowed 无参数，返回宿主当前是否允许本项目模块派发命令，不产生错误。
// 独立装配没有宿主权限查询时沿用原有入口检查。模块自身的启用周期、票据和目录仍由各执行入口核对。
func (m *Module) scriptAccessAllowed() bool {
	return m.hostAllows == nil || m.hostAllows("projects.scripts")
}
