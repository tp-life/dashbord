// 本机打开方式由项目模块按宿主图形会话与可执行程序动态发现。目录、应用清单和打开行为只属于本机。
package projects

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
)

// Opener 描述当前宿主上可用的应用，前端只传标识，不能提供可执行文件名。
type Opener struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"` // 编辑器、终端或文件管理器。
}

// editorDef 是内置应用白名单项，终端编辑器需要独立的终端程序。
type editorDef struct {
	id, name, bin string
	tui           bool // 通过终端启动。
}

var editorDefs = []editorDef{
	{"code", "VS Code", "code", false},
	{"cursor", "Cursor", "cursor", false},
	{"zed", "Zed", "zeditor", false},
	{"zed", "Zed", "zed", false},
	{"subl", "Sublime Text", "subl", false},
	{"idea", "IntelliJ IDEA", "idea", false},
	{"goland", "GoLand", "goland", false},
	{"webstorm", "WebStorm", "webstorm", false},
	{"nvim", "Neovim", "nvim", true},
	{"hx", "Helix", "hx", true},
}

// terminalDef 封装各终端的工作目录参数。args 接收目录和可选的程序参数，返回独立实参数组，不拼接命令行。
type terminalDef struct {
	bin  string
	args func(dir string, run []string) []string
}

var terminalDefs = []terminalDef{
	{"xdg-terminal-exec", func(dir string, run []string) []string { return append([]string{"--dir=" + dir}, run...) }},
	{"ghostty", func(dir string, run []string) []string {
		return withE([]string{"--working-directory=" + dir}, "-e", run)
	}},
	{"alacritty", func(dir string, run []string) []string { return withE([]string{"--working-directory", dir}, "-e", run) }},
	{"kitty", func(dir string, run []string) []string { return append([]string{"--directory", dir}, run...) }},
	{"foot", func(dir string, run []string) []string { return append([]string{"-D", dir}, run...) }},
	{"wezterm", func(dir string, run []string) []string { return withE([]string{"start", "--cwd", dir}, "--", run) }},
	{"gnome-terminal", func(dir string, run []string) []string {
		return withE([]string{"--working-directory=" + dir}, "--", run)
	}},
	{"konsole", func(dir string, run []string) []string { return withE([]string{"--workdir", dir}, "-e", run) }},
}

// withE 接收 base（终端基础参数）、flag（执行标志）和 run（可选应用参数），返回最终参数，不执行命令。
func withE(base []string, flag string, run []string) []string {
	if len(run) == 0 {
		return base
	}
	return append(append(base, flag), run...)
}

// terminal 无参数，返回首个可用终端，未安装任何已知终端时返回空指针。
func (m *Module) terminal() *terminalDef {
	for i := range terminalDefs {
		if _, err := lookPath(terminalDefs[i].bin); err == nil {
			return &terminalDefs[i]
		}
	}
	return nil
}

// hasDisplay 无参数，返回当前宿主是否有受支持的图形会话，环境变量缺失时不抛错。
func hasDisplay() bool {
	return runtime.GOOS == "darwin" || os.Getenv("WAYLAND_DISPLAY") != "" || os.Getenv("DISPLAY") != ""
}

// openers 无参数，返回当前可启动的应用。没有图形会话时返回空列表，探测失败的程序不进入候选。
func (m *Module) openers() []Opener {
	out := []Opener{}
	if !hasDisplay() {
		return out
	}
	term := m.terminal()
	seen := map[string]bool{}
	for _, e := range editorDefs {
		if seen[e.id] {
			continue
		}
		// macOS 的终端入口只能打开目录，无法把编辑器作为子进程可靠传递，不宣告无法兑现的选项。
		if _, err := lookPath(e.bin); err != nil || (e.tui && (term == nil || runtime.GOOS == "darwin")) {
			continue
		}
		seen[e.id] = true
		out = append(out, Opener{ID: e.id, Name: e.name, Kind: "editor"})
	}
	if term != nil || runtime.GOOS == "darwin" {
		out = append(out, Opener{ID: "terminal", Name: "终端", Kind: "terminal"})
	}
	if runtime.GOOS == "darwin" {
		out = append(out, Opener{ID: "files", Name: "Finder", Kind: "files"})
	} else if _, err := lookPath("xdg-open"); err == nil {
		out = append(out, Opener{ID: "files", Name: "文件管理器", Kind: "files"})
	}
	return out
}

// openCommand 接收 opener（应用标识）、dir（工作目录）及 target（已核实的路径），返回启动参数或应用不可用错误。
func (m *Module) openCommand(opener, dir, target string) ([]string, error) {
	mac := runtime.GOOS == "darwin"
	// 点击时重新探测系统入口，不能信任上次列出应用时的安装状态。
	if mac && (opener == "terminal" || opener == "files") {
		if _, err := lookPath("open"); err != nil {
			return nil, errors.New("系统打开工具不可用")
		}
	}
	switch opener {
	case "terminal":
		if mac {
			return []string{"open", "-a", "Terminal", dir}, nil
		}
		t := m.terminal()
		if t == nil {
			return nil, errors.New("没有找到终端程序")
		}
		return append([]string{t.bin}, t.args(dir, nil)...), nil
	case "files":
		if mac {
			return []string{"open", target}, nil
		}
		if target != dir {
			target = filepath.Dir(target) // 文件管理器仅定位到目录。
		}
		if _, err := lookPath("xdg-open"); err != nil {
			return nil, errors.New("文件管理器不可用")
		}
		return []string{"xdg-open", target}, nil
	}
	for _, e := range editorDefs {
		if e.id != opener {
			continue
		}
		bin, err := lookPath(e.bin)
		if err != nil {
			continue
		}
		args := []string{bin, target}
		if target != dir && (e.id == "code" || e.id == "cursor") {
			args = []string{bin, dir, "-g", target} // 在项目窗口定位文件。
		}
		if !e.tui {
			return args, nil
		}
		if mac {
			return nil, errors.New("macOS 上请用终端打开后再启动 " + e.name)
		}
		t := m.terminal()
		if t == nil {
			return nil, errors.New("没有找到终端程序")
		}
		return append([]string{t.bin}, t.args(dir, args)...), nil
	}
	return nil, fmt.Errorf("本机没有安装 %s", opener)
}

// launchDetached 接收 argv（已核对的实参数组）与 dir（工作目录），返回启动或首秒内的异常退出错误。
// 图形程序可能长期驻留，单独回收进程，首秒后不再阻塞请求。超时不重试，防止弹出多个窗口。
func launchDetached(argv []string, dir string) error {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	var errBuf strings.Builder
	cmd.Stderr = &limitedWriter{w: &errBuf, n: 4096}
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	// 无参后台回收器通过容量为一的通道传递退出错误，HTTP 请求结束后也不会阻塞。
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			if msg := strings.TrimSpace(errBuf.String()); msg != "" {
				return fmt.Errorf("%v：%s", err, lastLines(msg, 2))
			}
			return err
		}
	case <-time.After(time.Second):
	}
	return nil
}

// limitedWriter 只保留有限长度的启动错误，防止长时间运行的程序耗尽宿主内存。
type limitedWriter struct {
	w interface{ WriteString(string) (int, error) }
	n int
}

// Write 接收 p（标准错误字节），返回已消费字节数与空错误。超过容量时丢弃多余内容，避免阻塞子进程。
func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.n > 0 {
		k := min(len(p), l.n)
		_, _ = l.w.WriteString(string(p[:k]))
		l.n -= k
	}
	return len(p), nil
}

// handleOpeners 接收 w（响应）和 r（请求），返回当前设备应用清单，无函数返回值。禁止缓存以便撤权或卸载后更新。
func (m *Module) handleOpeners(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, http.StatusOK, map[string]any{"openers": m.openers(), "display": hasDisplay()})
}

// openerTarget 接收 dir（项目绑定）、path（可选仓库相对文件）与 opener（应用标识），返回工作目录、目标及错误。
// 只允许现有普通文件或目录。先规范化绝对路径，再解析子路径中的符号链接，不能依靠字符串前缀判断归属。
func openerTarget(dir, path, opener string) (string, string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", "", errors.New("请先绑定本机路径")
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		return "", "", errors.New("本机路径不可用，请重新绑定")
	}
	info, err := os.Stat(root)
	if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
		return "", "", errors.New("本机路径不可用，请重新绑定")
	}
	if !info.IsDir() {
		// 单文件项目没有仓库根目录。不能把其父目录中的其他文件当作项目成员打开。
		if path != "" {
			return "", "", errors.New("单文件项目不能指定其他文件")
		}
		parent := filepath.Dir(root)
		if opener == "terminal" || opener == "files" {
			return parent, parent, nil
		}
		return parent, root, nil
	}
	if path == "" {
		return root, root, nil
	}
	rel, err := repoPath(root, path)
	if err != nil {
		return "", "", errors.New("请指定项目内的相对路径")
	}
	resolved, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", "", errors.New("无法核对项目目录")
	}
	target, err := filepath.EvalSymlinks(filepath.Join(resolved, filepath.FromSlash(rel)))
	if err != nil {
		return "", "", errors.New("目标文件不存在或不可访问")
	}
	within, err := filepath.Rel(resolved, target)
	if err != nil || !filepath.IsLocal(within) {
		return "", "", errors.New("只能打开项目内的文件")
	}
	info, err = os.Stat(target)
	if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) {
		return "", "", errors.New("目标文件不可用")
	}
	return resolved, target, nil
}

// handleOpen 接收 w（HTTP 响应）和 r（用户主动打开请求），无返回值。路径变化返回冲突，程序或目标失效时不启动。
// 定位时在启动前重查绑定，无写入和长事务。旧调用方没有路径基线时仍按当前绑定核实文件，绝不使用客户端提供的绝对路径启动。
func (m *Module) handleOpen(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Opener          string  `json:"opener"`
		TerminalPreview bool    `json:"terminal_preview"`
		TerminalToken   string  `json:"terminal_token"`
		Path            string  `json:"path"`
		ExpectedDir     *string `json:"expected_local_dir"`
		Line            int     `json:"line"`
		Head            string  `json:"head"`
		Digest          string  `json:"digest"`
		Workspace       string  `json:"workspace"`
	}
	if !decode(w, r, &in) {
		return
	}
	locating := in.Line != 0 || in.Head != "" || in.Digest != "" || in.Workspace != ""
	if locating && !m.requireSource(w, true) {
		return
	}
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	if in.ExpectedDir != nil && *in.ExpectedDir != p.LocalDir {
		writeErr(w, http.StatusConflict, errors.New("项目已更换本机路径，请刷新后重新选择"))
		return
	}
	workDir, target, err := openerTarget(dir, in.Path, in.Opener)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if !hasDisplay() {
		writeErr(w, http.StatusBadRequest, errors.New("Dashbord 所在的机器没有图形会话，无法打开本地程序"))
		return
	}
	// 源码入口必须核对提交和相对路径，普通目录打开继续走原协议。
	var argv []string
	var selected compareFileState
	if locating {
		if in.Workspace == "" || in.ExpectedDir == nil || in.Path == "" || target != filepath.Join(workDir, filepath.FromSlash(in.Path)) {
			writeErr(w, 400, errSourceChanged)
			return
		}
		// 比对正文、查找编辑器和查询仓库绑定都可能耗时。把首次读取的版本一直保留到启动前，
		// 防止行号正确但文件已在后续检查期间被另一个应用保存。
		info, statErr := compareStat(workDir, in.Path)
		selected = compareState(info)
		if statErr != nil || selected.ID == [2]uint64{} || selected.Size > sourceMaximum {
			writeErr(w, 409, errSourceChanged)
			return
		}
		if in.Digest != "" {
			if in.Head != "" {
				writeErr(w, 400, errCompareChanged)
				return
			}
			argv, err = m.compareEditor(in.Opener, workDir, target, in.Path, in.Digest, in.Line, selected)
		} else {
			argv, err = m.sourceEditor(r.Context(), in.Opener, workDir, target, in.Path, in.Head, in.Line, selected)
		}
	} else {
		argv, err = m.openCommand(in.Opener, workDir, target)
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	// 终端必须独立预览再授权。只接收已登记的系统终端，禁止传入命令或借用其他打开操作的确认。
	if in.Opener == "terminal" {
		w.Header().Set("Cache-Control", "private, no-store")
		if in.TerminalPreview == (in.TerminalToken != "") || in.Line != 0 || in.Digest != "" || in.Head != "" {
			writeErr(w, 409, errors.New("打开终端需要单独预览和确认"))
			return
		}
		root, err := filepath.EvalSymlinks(workDir)
		if err != nil {
			writeErr(w, 409, errScriptChanged)
			return
		}
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			writeErr(w, 409, errScriptChanged)
			return
		}
		scope, err := partialDigest("terminal", p.ID, p.UpdatedAt, p.LocalDir, root, workflowIdentity(info), in.Path, argv)
		if err != nil {
			writeErr(w, 409, errScriptChanged)
			return
		}
		approval := m.terminals.check(in.TerminalToken, sha256.Sum256([]byte(scope)), time.Now())
		if approval == "" {
			writeErr(w, 409, errors.New("终端确认已失效，请重新预览"))
			return
		}
		if in.TerminalPreview {
			writeJSON(w, 200, map[string]string{"token": approval, "dir": root, "project": p.Name})
			return
		}
	} else if in.TerminalPreview || in.TerminalToken != "" {
		writeErr(w, 400, errors.New("终端批准不能用于其他操作"))
		return
	}
	// 查找编辑器和比对正文可能耗时。启动前最后检查本机绑定，防止相同路径的新仓库沿用旧行号。
	if locating {
		ctx, cancel := context.WithTimeout(r.Context(), readTimeout)
		defer cancel()
		if !m.sourceCurrent(ctx, p.ID, in.Workspace, in.Head) || !selected.matches(workDir, in.Path) || ctx.Err() != nil {
			writeErr(w, 409, errSourceChanged)
			return
		}
		if !m.requireSource(w, true) || ctx.Err() != nil {
			return
		}
	}
	if err := launchDetached(argv, workDir); err != nil {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("启动失败：%w", err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// mountOpeners 接收 r（受项目权限保护的路由器），注册查询和显式打开操作，无返回值，重复路由由宿主检查。
func (m *Module) mountOpeners(r chi.Router) {
	r.Get("/projects-hub/openers", m.handleOpeners)
	r.Post("/projects-hub/{id}/open", m.handleOpen)
}

// sourceEditor 接收 ctx（context.Context，请求）、id、dir、target、path、head（string，编辑器、目录、目标、相对路径及提交）、
// line（int，行号）和 selected（compareFileState，定位时的本机版本）。
// 返回白名单启动参数或版本错误。仅为行号语法已知的程序定位，文件已改动时阻止跳到错行。
func (m *Module) sourceEditor(ctx context.Context, id, dir, target, path, head string, line int, selected compareFileState) ([]string, error) {
	if line < 1 || line > sourceMaximum || strings.Contains(path, ":") || strings.TrimSpace(path) != path || validSHA(head) != nil {
		return nil, errSourceChanged
	}
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	current, err := sourceGit(ctx, dir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil || strings.TrimSpace(string(current)) != head {
		return nil, errSourceChanged
	}
	// 复用受限根目录读取，避免把一个可变的磁盘路径再次交给 Git 打开。只与本次加载的完整提交正文比较。
	raw, err := readComparedFile(dir, path, selected)
	if err != nil || len(raw) == 0 {
		return nil, errSourceChanged
	}
	v := sourcePageView{Head: head, Path: path, large: true, expectedText: raw}
	if err = v.load(ctx, dir, "browse"); err != nil {
		return nil, err
	}
	if v.Entry == nil || line > v.Count {
		return nil, errSourceChanged
	}
	return m.lineCommand(id, dir, target, line)
}

// compareEditor 输入 id、dir、target、path、digest（string，编辑器、目录、目标、相对路径及所选侧摘要）、
// line（int，行号）和 selected（compareFileState，定位时的本机版本）。
// 返回本机启动参数或内容变化错误。两个方向都仅允许定位与当前磁盘内容完全一致的一侧，不将历史行号套在别的版本上。
func (m *Module) compareEditor(id, dir, target, path, digest string, line int, selected compareFileState) ([]string, error) {
	if line < 1 || line > sourceMaximum || strings.Contains(path, ":") || strings.TrimSpace(path) != path || len(digest) != 64 {
		return nil, errCompareChanged
	}
	raw, err := readComparedFile(dir, path, selected)
	if err != nil || len(raw) == 0 || compareDigest(raw) != digest || line > 1+bytes.Count(bytes.TrimSuffix(raw, []byte("\n")), []byte("\n")) {
		return nil, errors.New("所选版本与本机文件不一致，请选择工作树一侧或重新比较")
	}
	return m.lineCommand(id, dir, target, line)
}

// lineCommand 输入 id（编辑器标识）、dir（工作目录）、target（已核实文件）及 line（有效行号），返回白名单命令参数或不支持错误。
func (m *Module) lineCommand(id, dir, target string, line int) ([]string, error) {
	argv, err := m.openCommand(id, dir, target)
	if err != nil {
		return nil, err
	}
	number := strconv.Itoa(line)
	switch id {
	case "code", "cursor", "subl", "zed":
		argv[len(argv)-1] = target + ":" + number
	case "idea", "goland", "webstorm":
		argv = []string{argv[0], "--line", number, target}
	default:
		return nil, errors.New("此编辑器不支持行号定位")
	}
	return argv, nil
}
