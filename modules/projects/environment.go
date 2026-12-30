// 项目开发环境检查仅响应本机授权用户的主动请求。设备工具路径、服务、端口与探测结果不持久化或同步。
package projects

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"dashbord/modules/projects/domain/script"
)

// environmentReport 是当前设备的瞬时视图，服务能力缺席时不伪造零条服务。
type environmentReport struct {
	HostOS      string             `json:"host_os"`
	Venv        *venvPreview       `json:"venv,omitempty"`
	Tools       []script.ToolCheck `json:"tools"`
	Files       []environmentFile  `json:"files"`
	Services    *serviceCounts     `json:"services"`
	Ports       []environmentPort  `json:"ports"`
	PortWarning bool               `json:"port_warning"`
	Running     int                `json:"running"`
	At          time.Time          `json:"at"`
}

// environmentPort 只说明本机 TCP 端口是否可绑定，不建立远端连接，不查询其他进程的命令行。
type environmentPort struct {
	Number int    `json:"number"`
	State  string `json:"state"`
	Source string `json:"source"`
}

var pythonBinaryName = regexp.MustCompile(`^python3\.[0-9]{1,2}$`)

// 限制首行前缀，避免从警告、版权日期和错误输出中误取无关数字。
var toolVersionNumber = regexp.MustCompile(`^(?:git version |go version go|v|Python |rustc |(?:openjdk|java) version "|Docker version )([0-9]{1,5}(?:\.[0-9]{1,5}){0,2})(?:[.,_" +]|$)`)

// environmentRoot 接收 dir（项目的本机绑定），返回解析后的目录或脱敏错误。单文件项目不递归检查其父目录。
func environmentRoot(dir string) (string, error) {
	root, err := filepath.EvalSymlinks(dir)
	if err == nil && filepath.IsAbs(root) {
		if info, err := os.Stat(root); err == nil && info.IsDir() && root != string(filepath.Separator) {
			return root, nil
		}
	}
	return "", errors.New("环境检查需要已绑定的本机项目目录")
}

// environmentBinary 接收 root（项目目录）和 name（服务端工具名），返回受信位置与发现状态。
// 不执行仓库内二进制、相对路径、脚本、版本管理器代理或系统安装提示器，未核实的工具交用户手动检查。
func environmentBinary(root, name string) (string, string) {
	path, err := exec.LookPath(name)
	if errors.Is(err, exec.ErrNotFound) {
		return "", "missing"
	}
	if err != nil || !filepath.IsAbs(path) || treeContains(root, path) {
		return "", "unknown"
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || treeContains(root, real) {
		return "", "unknown"
	}
	trusted := false
	for _, base := range []string{"/usr/bin", "/usr/lib", "/usr/local", "/opt/homebrew", "/opt/local", "/opt/go", "/Library/Java/JavaVirtualMachines", "/Library/Frameworks/Python.framework"} {
		if treeContains(base, real) {
			trusted = true
			break
		}
	}
	if !trusted || strings.Contains(real, "/node_modules/") || strings.Contains(real, "/.venv/") || strings.Contains(real, "/shims/") {
		return "", "unknown"
	}
	// macOS 的系统占位程序可能主动弹出开发工具或 JDK 安装提示，不能用它们判断已安装。
	if runtime.GOOS == "darwin" && strings.HasPrefix(real, "/usr/bin/") && (name == "java" || name == "git" || name == "python3") {
		if name == "java" {
			return "", "launcher"
		}
		real = "/Library/Developer/CommandLineTools/usr/bin/" + name
		if _, err = os.Stat(real); err != nil {
			real = "/Applications/Xcode.app/Contents/Developer/usr/bin/" + name
		}
		real, err = filepath.EvalSymlinks(real)
		if err != nil || treeContains(root, real) || !(treeContains("/Library/Developer/CommandLineTools", real) || treeContains("/Applications/Xcode.app/Contents/Developer", real)) {
			return "", "launcher"
		}
	}
	// 仅接受安装目录中与工具同名的原生程序，避免将指向其他程序的别名当作工具。
	base := filepath.Base(real)
	if base != name && !(name == "python3" && pythonBinaryName.MatchString(base)) {
		return "", "unknown"
	}
	checked, err := os.Stat(real)
	if err != nil || !checked.Mode().IsRegular() {
		return "", "unknown"
	}
	f, err := os.Open(real)
	if err != nil {
		return "", "unknown"
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(info, checked) || !info.Mode().IsRegular() || info.Mode().Perm()&0002 != 0 || info.Mode().Perm()&0111 == 0 {
		return "", "unknown"
	}
	var header [4]byte
	if _, err = io.ReadFull(f, header[:]); err != nil {
		return "", "unknown"
	}
	switch string(header[:]) {
	case "\x7fELF", "\xcf\xfa\xed\xfe", "\xca\xfe\xba\xbe", "\xca\xfe\xba\xbf":
		return real, "ready"
	}
	return "", "unknown"
}

// environmentVersion 接收 ctx（请求时限）、path（核对过的绝对路径）、name（工具名），返回纯数字版本，失败返回空。
// 固定工作目录和最小环境，不注入项目变量、用户启动参数或插件路径。各工具限时两秒，输出截断且不回显。
func environmentVersion(ctx context.Context, path, name string) string {
	args := []string{"--version"}
	switch name {
	case "go":
		args = []string{"version"}
	case "python3":
		args = []string{"-I", "-S", "-B", "--version"}
	case "java":
		args = []string{"-XX:-UsePerfData", "-version"}
	case "git", "node", "docker", "rustc":
	default:
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = "/"
	cmd.Env = []string{"HOME=/nonexistent", "PATH=/usr/bin:/bin", "LC_ALL=C", "GOTOOLCHAIN=local", "GOENV=off", "GOWORK=off", "GOTELEMETRY=off", "GOPROXY=off", "GIT_CONFIG_NOSYSTEM=1", "RUSTUP_AUTO_INSTALL=0"}
	isolateCheckProcess(cmd)
	cmd.WaitDelay = 200 * time.Millisecond
	var buf strings.Builder
	out := &limitedWriter{w: &buf, n: 2048}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Run(); err != nil {
		return ""
	}
	raw := strings.TrimSpace(buf.String())
	if parts := toolVersionNumber.FindStringSubmatch(raw); parts != nil {
		return parts[1]
	}
	return ""
}

// inspectEnvironmentTool 接收 ctx（时限）、root（仓库目录）和 tool（待核对工具），更新版本和兼容性，返回实际查询的程序路径。
// 识别失败保留未知，不把运行失败当成未安装，避免错误提供重复安装建议。
func inspectEnvironmentTool(ctx context.Context, root string, tool *script.ToolCheck) string {
	path, state := environmentBinary(root, tool.Name)
	version, reason := "", ""
	switch state {
	case "missing":
		reason = "path"
	case "launcher":
		state, reason = "unknown", "launcher"
	case "ready":
		version = environmentVersion(ctx, path, tool.Name)
		if version == "" {
			state, reason = "unknown", "probe"
		}
	default:
		state, reason = "unknown", "unverified"
	}
	tool.Evaluate(state, version)
	// 工具本身识别成功，清单的版本表达式仍可能不在可验证范围内。只传原因码，不返回进程输出或本机路径。
	if tool.State == "unknown" && reason == "" {
		reason = "range"
	}
	tool.Reason = reason
	return path
}

// environmentPortState 接收 port（设备端口），返回空闲、占用、无权限或未知，不抛出错误。
// 仅做瞬时试绑并释放，不发送探测包。后续启动必须重新核对，不能将结果当作端口预留。
func environmentPortState(port int) string {
	if port < 1 || port > 65535 {
		return "unknown"
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err == nil {
		if listener.Close() == nil {
			return "free"
		}
		return "unknown"
	}
	if errors.Is(err, syscall.EADDRINUSE) {
		return "busy"
	}
	if errors.Is(err, os.ErrPermission) {
		return "denied"
	}
	return "unknown"
}

// inspectEnvironment 接收 ctx（总时限）、p（项目快照）、dir（绑定目录）、ports（手动指定的本机端口）。
// 返回设备快照或绑定变化错误。查询不占用 SQLite 事务或运行锁，读取结束再次确认项目归属，不能套用到新绑定。
func (m *Module) inspectEnvironment(ctx context.Context, p *Project, dir string, ports []int) (environmentReport, error) {
	check := m.environments.beginCheck(p.ID)
	defer m.environments.finishCheck(p.ID, check, venvApproval{})
	root, err := environmentRoot(dir)
	if err != nil {
		return environmentReport{}, err
	}
	handle, err := os.OpenRoot(root)
	if err != nil {
		return environmentReport{}, errors.New("无法读取项目目录")
	}
	defer handle.Close()
	bound, err := handle.Stat(".")
	if err != nil {
		return environmentReport{}, errors.New("无法核对项目目录")
	}
	report := environmentReport{HostOS: runtime.GOOS, Tools: script.EnvironmentTools(), Ports: []environmentPort{}}
	// 版本探测可能耗时数秒。前后读取同一组根清单和解释器，不能拿旧版本检查结果为新文件签发创建许可。
	var before venvApproval
	if !p.Archived && check != "" {
		_, before = venvCandidate(p, root, handle)
	}
	report.Files = environmentFiles(ctx, handle, report.Tools)
	var python string
	// 工具按固定次序串行探测，不在并发请求间共享命令、输出或凭据。
	for i := range report.Tools {
		if ctx.Err() != nil {
			return environmentReport{}, ctx.Err()
		}
		tool := &report.Tools[i]
		path := inspectEnvironmentTool(ctx, root, tool)
		if tool.Name == "python3" && tool.State == "ready" && len(tool.Needs) > 0 {
			python = path
		}
	}
	sources := map[int]string{}
	for _, port := range ports {
		sources[port] = "input"
	}
	// 直接读取主工作树的本机覆盖。附属树的 .git 属于外部路径声明，不在此处解析。
	if git, err := handle.Lstat(".git"); err == nil && git.IsDir() {
		name := filepath.Join(".git", treePortFile)
		if info, err := handle.Lstat(name); err == nil {
			raw, readErr := readEnvironmentFile(handle, name, info)
			port, parseErr := strconv.Atoi(string(raw))
			if readErr != nil || parseErr != nil || port < 1024 || port > 65535 || strconv.Itoa(port) != string(raw) {
				report.PortWarning = true
			} else {
				sources[port] = "worktree"
			}
		} else if !os.IsNotExist(err) {
			report.PortWarning = true
		}
	}
	for _, run := range m.projectRuns(p.ID) {
		if run.Status == "running" {
			report.Running++
			if run.Port > 0 {
				sources[run.Port] = "run"
			}
		}
	}
	for port, source := range sources {
		report.Ports = append(report.Ports, environmentPort{port, environmentPortState(port), source})
	}
	// 按索引 i、j 指向的端口升序排列，返回是否前置，无错误，便于重复检查时比对。
	sort.Slice(report.Ports, func(i, j int) bool { return report.Ports[i].Number < report.Ports[j].Number })
	serviceCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	report.Services = m.serviceSummary(serviceCtx, p.ID)
	cancel()
	current, err := m.st.GetProject(p.ID)
	fresh, pathErr := environmentRoot(dir)
	actual, statErr := os.Stat(fresh)
	if ctx.Err() != nil || err != nil || statErr != nil || !os.SameFile(bound, actual) || current.LocalDir != p.LocalDir || !current.UpdatedAt.Equal(p.UpdatedAt) || pathErr != nil || fresh != root {
		return environmentReport{}, errors.New("检查超时或项目目录已变化，请重新检查")
	}
	if python != "" && before.digest != "" && !current.Archived {
		plan, after := venvCandidate(p, root, handle)
		if plan != nil && plan.Python == python && before.matches(after) && ctx.Err() == nil {
			plan.Token = m.environments.finishCheck(p.ID, check, after)
			if plan.Token != "" {
				report.Venv = plan
			}
		}
	}
	report.At = time.Now().UTC()
	return report, nil
}

// handleEnvironment 接收 w（响应流）与 r（用户主动检查请求），返回只读报告，无返回值。
// 限制手填端口个数与范围，不接受任意地址、路径、命令、安装参数或凭据。
func (m *Module) handleEnvironment(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	var in struct {
		Ports []int `json:"ports"`
	}
	if !decode(w, r, &in) {
		return
	}
	if len(in.Ports) > 12 {
		writeErr(w, 400, errors.New("一次最多检查 12 个端口"))
		return
	}
	for _, port := range in.Ports {
		if port < 1 || port > 65535 {
			writeErr(w, 400, errors.New("端口需在 1 到 65535 之间"))
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	report, err := m.inspectEnvironment(ctx, p, dir, in.Ports)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	writeJSON(w, 200, report)
}
