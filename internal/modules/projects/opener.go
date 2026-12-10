package projects

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
)

// Opener is an application on the machine running Dashbord that can open a project directory.
type Opener struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"` // editor | terminal | files
}

type editorDef struct {
	id, name, bin string
	tui           bool // runs inside a terminal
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

// terminalDef builds the argv that opens dir, optionally running argv inside.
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

func withE(base []string, flag string, run []string) []string {
	if len(run) == 0 {
		return base
	}
	return append(append(base, flag), run...)
}

func (m *Module) terminal() *terminalDef {
	for i := range terminalDefs {
		if _, err := lookPath(terminalDefs[i].bin); err == nil {
			return &terminalDefs[i]
		}
	}
	return nil
}

func hasDisplay() bool {
	return runtime.GOOS == "darwin" || os.Getenv("WAYLAND_DISPLAY") != "" || os.Getenv("DISPLAY") != ""
}

// openers lists what is installed. Terminal editors need a terminal.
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
		if _, err := lookPath(e.bin); err != nil || (e.tui && term == nil && runtime.GOOS != "darwin") {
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

// openCommand returns the argv that opens target (a directory or a file in it) with opener.
func (m *Module) openCommand(opener, dir, target string) ([]string, error) {
	mac := runtime.GOOS == "darwin"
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
			target = filepath.Dir(target) // file managers open folders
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
			args = []string{bin, dir, "-g", target} // file inside the project window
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

// launchDetached starts a GUI program in its own session; an exit with an error within a second
// (bad arguments, no display) is reported.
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

type limitedWriter struct {
	w interface{ WriteString(string) (int, error) }
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.n > 0 {
		k := min(len(p), l.n)
		_, _ = l.w.WriteString(string(p[:k]))
		l.n -= k
	}
	return len(p), nil
}

func (m *Module) handleOpeners(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"openers": m.openers(), "display": hasDisplay()})
}

func (m *Module) handleOpen(w http.ResponseWriter, r *http.Request) {
	_, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	var in struct {
		Opener string `json:"opener"`
		Path   string `json:"path"` // optional repository-relative file
	}
	if !decode(w, r, &in) {
		return
	}
	if !hasDisplay() {
		writeErr(w, http.StatusBadRequest, errors.New("Dashbord 所在的机器没有图形会话，无法打开本地程序"))
		return
	}
	target := dir
	workDir := dir
	if fi, err := os.Stat(dir); err == nil && !fi.IsDir() {
		workDir = filepath.Dir(dir)
		if in.Opener == "terminal" || in.Opener == "files" {
			target = workDir
		}
	}
	if in.Path != "" {
		rel, err := repoPath(workDir, in.Path)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		target = filepath.Join(workDir, filepath.FromSlash(rel))
	}
	argv, err := m.openCommand(in.Opener, workDir, target)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := launchDetached(argv, workDir); err != nil {
		writeErr(w, http.StatusBadGateway, fmt.Errorf("启动失败：%w", err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) mountOpeners(r chi.Router) {
	r.Get("/projects-hub/openers", m.handleOpeners)
	r.Post("/projects-hub/{id}/open", m.handleOpen)
}
