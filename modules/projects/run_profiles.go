// 运行配置用例区分便携定义、本机预检与一次执行。仅用户主动的二次请求可以启动进程或取得服务编辑器输入。
package projects

import (
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"

	"context"
	"strconv"
	"strings"
	"sync"
	"time"

	"dashbord/modules/projects/domain/script"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// profileVersion 是页面上的一个配置版本。历史版本仅供恢复或对照，不能直接交给执行器。
type profileVersion struct {
	ID         string          `json:"id"`
	Definition *script.Profile `json:"definition"`
}

// profileGroup 以稳定标识聚合同一配置的离线分支及历史，多个当前版本必须人工决议。
type profileGroup struct {
	ID       string           `json:"id"`
	Heads    []string         `json:"heads"`
	Versions []profileVersion `json:"versions"`
}

// profileGroups 接收 rows（同项目的有序版本），返回配置分组，无错误。相同内容按版本标识排序，跨设备展示一致。
func profileGroups(rows []script.Revision) []profileGroup {
	groups := []profileGroup{}
	for len(rows) > 0 {
		n := 1
		for n < len(rows) && rows[n].ProfileID == rows[0].ProfileID {
			n++
		}
		group := profileGroup{ID: rows[0].ProfileID, Heads: script.Heads(rows[:n])}
		for _, v := range rows[:n] {
			group.Versions = append(group.Versions, profileVersion{v.ID(), v.Definition})
		}
		groups = append(groups, group)
		rows = rows[n:]
	}
	return groups
}

// handleSaveProfile 接收 w（响应）和 r（定义、父版本与项目路径），无返回值。删除必须显式指定，省略正文不能误删。
func (m *Module) handleSaveProfile(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID         string          `json:"id"`
		Parents    []string        `json:"parents"`
		Definition *script.Profile `json:"definition"`
		Remove     bool            `json:"remove"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Remove != (in.Definition == nil) {
		writeErr(w, 400, errors.New("请明确保存或移除配置"))
		return
	}
	v := script.Revision{ProjectID: chi.URLParam(r, "id"), ProfileID: in.ID, Parents: in.Parents, Definition: in.Definition}
	if err := v.Validate(); err != nil {
		writeErr(w, 400, err)
		return
	}
	if err := m.st.saveRunProfile(v); err != nil {
		writeErr(w, 409, err)
		return
	}
	m.changed("项目运行配置已更新")
	writeJSON(w, 200, map[string]string{"version": v.ID()})
}

// profilePreview 只公开用户应核对的范围和变量来源，绝不携带变量值及其摘要。
type profilePreview struct {
	Token       string                  `json:"token"`
	Version     string                  `json:"version"`
	Root        string                  `json:"root"`
	Dir         string                  `json:"dir"`
	Executable  string                  `json:"executable"`
	Definition  script.Profile          `json:"definition"`
	Branch      string                  `json:"branch,omitempty"`
	Head        string                  `json:"head,omitempty"`
	Port        int                     `json:"port,omitempty"`
	Variables   []script.VariableSource `json:"variables,omitempty"`
	Differences []string                `json:"differences,omitempty"`
	Sources     map[string]string       `json:"sources"`
}

// profilePermit 只在当前宿主进程内有效，文件身份额外防止同路径替换。
type profilePermit struct {
	generation            uint64
	digest                string
	key                   string
	review                profileReview
	root, dir, executable os.FileInfo
	binding               profileBinding
	expires               time.Time
}

// current 按 dir（规范工作目录）、program（已解析的程序路径）复核等待启动锁期间的文件变化。
// 返回是否仍能执行，路径变成链接、程序被覆盖或目录身份不可读时一律拒绝，不向浏览器返回系统路径错误。
func (p profilePermit) current(dir, program string) bool {
	if !p.binding.current() {
		return false
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || real != dir {
		return false
	}
	wd, err := os.Stat(dir)
	if err != nil || !os.SameFile(p.dir, wd) {
		return false
	}
	file, err := os.Stat(program)
	return err == nil && os.SameFile(p.executable, file) && file.Size() == p.executable.Size() && file.ModTime().Equal(p.executable.ModTime())
}

// profilePermits 控制设备内的短期授权。并发检查可共存，重复确认至多成功一次。
type profilePermits struct {
	generation uint64
	paused     bool
	mu         sync.Mutex
	entries    map[string]profilePermit
	last       map[string]profileReview
}

// allowsStart 接收 permit（*profilePermit，已经消费批准的设备快照），返回能否继续启动，无错误。
// 调用方已取得项目操作锁，停用与进程登记顺序确定。文件核对不持有批准锁。
func (a *profilePermits) allowsStart(permit *profilePermit) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return permit != nil && !a.paused && permit.generation == a.generation
}

// authorize 接收 token（空值申请、非空消费）与 next（重算的本机范围），返回票据或过期错误。
// 锁内只比较摘要和文件身份，不进行数据库、网络或磁盘访问。启动失败也要重新核对，禁止重用批准。
func (a *profilePermits) authorize(token string, next profilePermit) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.paused || next.generation != a.generation {
		return "", errScriptChanged
	}
	now := time.Now()
	if a.entries == nil {
		a.entries = map[string]profilePermit{}
	}
	for key, item := range a.entries {
		if !now.Before(item.expires) {
			delete(a.entries, key)
		}
	}
	if token == "" {
		if len(a.entries) >= 256 {
			return "", errors.New("待确认运行过多，请稍后重试")
		}
		token = uuid.NewString()
		next.expires = now.Add(3 * time.Minute)
		a.entries[token] = next
		return token, nil
	}
	prior, ok := a.entries[token]
	delete(a.entries, token)
	if !ok || prior.digest != next.digest || !os.SameFile(prior.root, next.root) || !os.SameFile(prior.dir, next.dir) || !os.SameFile(prior.executable, next.executable) {
		return "", errScriptChanged
	}
	// 仅在成功消费票据后记录比较基线。限制本机历史数量，驱逐只会触发首次确认提示。
	if a.last == nil || len(a.last) >= 512 {
		a.last = map[string]profileReview{}
	}
	a.last[next.key] = next.review
	return token, nil
}

// resolveProfile 按 ctx（请求时限）、p（项目）、id、version（当前配置）、options（本次输入）及 managed（是否由服务所有者核对端口）
// 返回可展示范围、单次授权依据、执行描述或预检错误。预览、确认与工作流排队完成均重走相同校验。
func (m *Module) resolveProfile(ctx context.Context, p *Project, id, version string, options profileRuntime, managed bool) (profilePreview, profilePermit, Script, error) {
	var view profilePreview
	var permit profilePermit
	var command Script
	// 快照只在内存中持有。目录解析、摘要计算可能跨越停用和恢复，签发与消费时必须再次核对。
	m.profilePermits.mu.Lock()
	permit.generation = m.profilePermits.generation
	paused := m.profilePermits.paused
	m.profilePermits.mu.Unlock()
	if paused || !m.scriptAccessAllowed() {
		return view, permit, command, errScriptChanged
	}
	def, err := profileAtVersion(m.st.db, p.ID, id, version)
	if err != nil {
		return view, permit, command, err
	}
	if def.Kind == "service" && (options.Root != "" || options.Base != "" || len(options.Temporary) > 0) {
		return view, permit, command, errors.New("常驻服务由本机服务管理工作目录和变量")
	}
	where, err := resolveProfileLocation(ctx, p, options.Root)
	if err != nil {
		return view, permit, command, err
	}
	root := where.Tree.Path
	permit.binding = where.binding
	wd := filepath.Join(root, filepath.FromSlash(def.Dir))
	real, err := filepath.EvalSymlinks(wd)
	if err != nil || real != wd || !treeContains(root, real) {
		return view, permit, command, errors.New("工作目录不可用或含链接")
	}
	permit.root, err = os.Stat(root)
	if err != nil {
		return view, permit, command, errScriptChanged
	}
	permit.dir, err = os.Stat(wd)
	if err != nil || !permit.dir.IsDir() {
		return view, permit, command, errors.New("工作目录不存在")
	}
	executable, err := exec.LookPath(def.Program)
	if err != nil || !filepath.IsAbs(executable) {
		return view, permit, command, errors.New("未在本机 PATH 中找到程序或路径不安全")
	}
	resolved, err := filepath.EvalSymlinks(executable)
	if err != nil || treeContains(root, resolved) || treeContains(root, executable) {
		return view, permit, command, errors.New("请使用项目目录以外安装的程序")
	}
	permit.executable, err = os.Stat(resolved)
	if err != nil || !permit.executable.Mode().IsRegular() {
		return view, permit, command, errScriptChanged
	}
	// 只核对用户声明的文件，限制单文件大小和链接。摘要不离开设备，不能作为读取环境文件的入口。
	files, err := workflowArtifacts(ctx, wd, def.Files)
	if err != nil {
		return view, permit, command, err
	}
	port := def.Port
	var local profileLocalValues
	if def.Kind == "task" {
		if port > 0 && where.Port > 0 {
			port = where.Port
		}
		local, err = m.st.loadProfileInputs(m.st.db, p.ID, id, where.scope)
		if err != nil {
			return view, permit, command, err
		}
		stamp, err := local.stamp(version, where)
		if err != nil || options.Base != "" && options.Base != stamp {
			return view, permit, command, errors.New("工作树或设备输入已变化，请重新选择")
		}
	}
	if !(managed && def.Kind == "service") && !treePortFree(port) {
		return view, permit, command, errors.New("配置端口不可用，请检查占用情况或权限")
	}
	env, rows, err := resolveProfileVariables(p, *def, local, options.Temporary, where.Port, true)
	if err != nil {
		return view, permit, command, err
	}
	view = profilePreview{Version: version, Root: root, Dir: wd, Executable: executable, Definition: *def, Branch: where.Tree.Branch, Head: where.Tree.Head, Port: port, Variables: rows, Sources: map[string]string{}}
	for _, row := range rows {
		view.Sources[row.Key] = row.Source
	}
	revisions := local.Device.Revision + "/" + local.Tree.Revision
	if err := reviewProfile(p, id, view, &permit, env, revisions, files); err != nil {
		return view, permit, command, err
	}
	// 本机服务编辑器使用命令文本，必须逐参数做 POSIX 引用。短任务单独传递参数，完全不使用此展示字符串执行。
	parts := []string{shellSingleQuote(executable)}
	for _, arg := range def.Args {
		parts = append(parts, shellSingleQuote(arg))
	}
	if port > 0 {
		parts = append([]string{"PORT=" + strconv.Itoa(port)}, parts...)
	}
	command = Script{ID: "profile:" + id, Source: "profile", Name: def.Name, Dir: def.Dir, Command: strings.Join(parts, " "), treeRoot: root, treePort: port, inputScope: where.scope, inputRevisions: revisions, profile: def, profileVersion: version, program: executable, processEnv: env, permit: &permit}
	return view, permit, command, nil
}

// handleLaunchProfile 接收 w（响应）与 r（配置身份、版本及可选批准），无返回值。缺票据只返回预览。
// 托管服务只交给宿主公开编辑器，不能回退为项目进程。短任务取得启动回执后走现有运行列表和停止入口。
func (m *Module) handleLaunchProfile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var in struct {
		ID      string `json:"id"`
		Version string `json:"version"`
		Token   string `json:"token"`
		profileRuntime
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Token != "" {
		// 确认时目录失联、变量缺失等会提前返回。无参收尾在这些路径也注销票据，重试必须重新预览。
		defer func() {
			m.profilePermits.mu.Lock()
			delete(m.profilePermits.entries, in.Token)
			m.profilePermits.mu.Unlock()
		}()
	}
	// 兼容未选择工作树的默认运行。显式输入必须成对提交设备基线与路径，不能把旧窗口的临时值交给新绑定。
	if (in.Root != "" || in.Base != "" || len(in.Temporary) > 0) && (in.Root == "" || in.Base == "") {
		writeErr(w, 409, errScriptChanged)
		return
	}
	p, _, ok := m.project(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	view, permit, command, err := m.resolveProfile(ctx, p, in.ID, in.Version, in.profileRuntime, false)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	if ctx.Err() != nil || !permit.current(view.Dir, view.Executable) || !m.scriptAccessAllowed() {
		writeErr(w, 409, errScriptChanged)
		return
	}
	token, err := m.profilePermits.authorize(in.Token, permit)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	if in.Token == "" {
		view.Token = token
		view.Differences = m.profilePermits.differences(permit)
		writeJSON(w, 200, map[string]any{"preview": view})
		return
	}
	if command.profile.Kind == "service" {
		writeJSON(w, 200, map[string]any{"service": map[string]string{"name": command.Name, "dir": command.Dir, "command": command.Command}})
		return
	}
	run, err := m.startScript(p, view.Root, command)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	writeJSON(w, 200, map[string]any{"run": run.snapshot()})
}
