// 项目底部控制台只消费本进程的运行记录。清理后的日志、行号和目录身份都是短期状态，不进同步、备份或持久化偏好。
package projects

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"dashbord/modules/hostkit/safetext"
	"dashbord/modules/projects/domain/script"
	"github.com/go-chi/chi/v5"
)

// consoleTail 与所属运行共用互斥锁。展示缓冲区独立计数，不能用原始字节偏移绕过字段名或密钥头的过滤。
type consoleTail struct {
	data, pending     []byte
	start             int64
	hidden, oversized bool
}

// appendChunk 接收 chunk（进程写入的任意字节片段），无返回值。只发布完整行，防止分片输出拆开凭据字段和 UTF-8 字符。
// 对不能安全识别的多行密钥和超长行，后续内容保守隐藏。未换行输入的缓存也必须有界。
func (c *consoleTail) appendChunk(chunk []byte) {
	for len(chunk) > 0 && !c.hidden {
		line, rest, complete := bytes.Cut(chunk, []byte{'\n'})
		if len(c.pending)+len(line) > 8192 {
			c.oversized = true
			c.pending = nil
		} else if !c.oversized {
			c.pending = append(c.pending, line...)
		}
		if !complete {
			return
		}
		// 命令可能输出非 UTF-8 字节。先规范化再计数，避免 JSON 编码替换坏字节后浏览器与设备的字节位置不一致。
		text := consoleANSI.ReplaceAllString(strings.TrimSuffix(strings.ToValidUTF8(string(c.pending), "�"), "\r"), "")
		if c.oversized || strings.Contains(text, "-----BEGIN") || strings.Contains(text, "-----END") {
			// 密钥正文可能跨越日志保留窗口，禁止在缺少开头的情况下把后半段作为普通文本展示。
			c.hidden = true
			text = "[检测到密钥块或超长未分隔输出，已隐藏后续日志]"
		} else {
			text = safetext.Clean(text)
		}
		c.pending = c.pending[:0]
		c.data = append(c.data, text...)
		c.data = append(c.data, '\n')
		if over := len(c.data) - maxScriptOutput; over > 0 {
			// 按完整行淘汰，避免丢失半个中文字符或把路径残片识别为新文件。
			drop := over + bytes.IndexByte(c.data[over-1:], '\n')
			c.data = c.data[drop:]
			c.start += int64(drop)
		}
		chunk = rest
	}
}

var consoleANSI = regexp.MustCompile("\\x1b\\[[0-?]*[ -/]*[@-~]")

// consoleOutput 按 since（脱敏流的字节位置）返回同一时刻的状态、增量、下次位置和丢失标记，无异常。
// 只允许从完整行边界续读，越界或旧游标回退到保留窗口。锁内复制快照后再由调用方编码响应。
func (r *ScriptRun) consoleOutput(since int64) (RunInfo, string, int64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := &r.console
	end := c.start + int64(len(c.data))
	reset := since < c.start || since > end || since > c.start && c.data[since-c.start-1] != '\n'
	if reset {
		since = c.start
	}
	return r.RunInfo, string(c.data[since-c.start:]), end, reset
}

// handleConsoleRuns 接收 w（响应）与 r（项目请求），无返回值。只查可见性和运行索引，折叠时不扫描文件或读取脚本变量。
func (m *Module) handleConsoleRuns(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	id := chi.URLParam(r, "id")
	if !m.st.projectVisible(id) {
		writeErr(w, 404, ErrNotFound)
		return
	}
	writeJSON(w, 200, map[string]any{"runs": m.projectRuns(id)})
}

// consoleFile 接收 run（本机运行）、p（当前项目）、path（日志中的相对文件）及 line（行号），返回工作根、文件绝对路径或核对错误。
// 路径只能来自该任务仍保留的已清理日志。目录重绑、同名替换、符号链接、越界及单文件绑定均不能扩大编辑器访问范围。
func consoleFile(run *ScriptRun, p *Project, path string, line int) (string, string, error) {
	invalid := errors.New("日志位置已失效，请核对项目目录、文件和行号")
	if run == nil || run.ProjectID != p.ID || run.binding != p.LocalDir || run.directory == nil || line < 1 || line > sourceMaximum || !filepath.IsLocal(path) || strings.ContainsAny(path, ":\\\x00\r\n") || strings.TrimSpace(path) != path {
		return "", "", invalid
	}
	bound, err := environmentRoot(expandHome(p.LocalDir))
	if err != nil || run.Worktree == "" && bound != run.root || run.Worktree != "" && run.Worktree != run.root {
		return "", "", invalid
	}
	_, text, _, _ := run.consoleOutput(0)
	if !consoleContainsLocation(text, path, line) {
		return "", "", invalid
	}
	wd := filepath.Join(run.root, filepath.FromSlash(run.Dir))
	info, err := os.Stat(wd)
	if err != nil || !os.SameFile(run.directory, info) {
		return "", "", invalid
	}
	target := filepath.Join(wd, filepath.FromSlash(path))
	actual, err := filepath.EvalSymlinks(target)
	if err != nil || actual != target || !treeContains(run.root, target) {
		return "", "", invalid
	}
	file, err := os.Stat(actual)
	if err != nil || !file.Mode().IsRegular() || file.Size() > sourceMaximum {
		return "", "", invalid
	}
	// 日志只有行号，没有源码快照。至少保证本次确认行数时读取的是刚才核对过的同一文件版本。
	content, err := readComparedFile(wd, path, compareState(file))
	if err != nil || len(content) == 0 || bytes.IndexByte(content, 0) >= 0 || line > 1+bytes.Count(bytes.TrimSuffix(content, []byte("\n")), []byte("\n")) {
		return "", "", invalid
	}
	return wd, actual, nil
}

// consoleContainsLocation 接收 text（保留日志）、path（相对文件）、line（行号），返回是否包含完整位置，无错误。
// 限定前后分隔符，不能从另一个路径或更长行号中截取用户未点选的位置。
func consoleContainsLocation(text, path string, line int) bool {
	if len(path) > 512 || path == "" {
		return false
	}
	re, err := regexp.Compile(`(?:^|[[:space:](])` + regexp.QuoteMeta(path) + `[:(]` + strconv.Itoa(line) + `(?:$|[[:space:]:,)])`)
	return err == nil && re.MatchString(text)
}

// handleConsoleFile 接收 w（响应）与 r（运行标识、位置、编辑器），无返回值。只允许用户显式打开编辑器，不执行日志中的命令。
func (m *Module) handleConsoleFile(w http.ResponseWriter, r *http.Request) {
	if !m.requireSource(w, true) {
		return
	}
	var in struct {
		Run    string `json:"run"`
		Path   string `json:"path"`
		Line   int    `json:"line"`
		Editor string `json:"editor"`
	}
	if !decode(w, r, &in) {
		return
	}
	p, _, ok := m.project(w, r)
	if !ok {
		return
	}
	m.runs.mu.Lock()
	run := m.runs.byID[in.Run]
	m.runs.mu.Unlock()
	if run == nil || run.ProjectID != p.ID || run.binding != p.LocalDir {
		writeErr(w, 404, ErrNotFound)
		return
	}
	if run.Worktree != "" {
		// 工作树可能在运行结束后被移除，定位前重读同仓库登记关系，不能只信任旧运行里的路径。
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		if _, err := resolveProfileLocation(ctx, p, run.Worktree); err != nil {
			writeErr(w, 409, errScriptChanged)
			return
		}
	}
	dir, target, err := consoleFile(run, p, in.Path, in.Line)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	if !hasDisplay() {
		writeErr(w, 409, errors.New("执行设备没有图形会话"))
		return
	}
	argv, err := m.lineCommand(in.Editor, dir, target, in.Line)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	// 定位期间可能发生权限撤回或客户端取消。只在启动前检查，已经交给系统的程序不自动终止或重启。
	if !m.requireSource(w, true) || r.Context().Err() != nil {
		return
	}
	if err := launchDetached(argv, dir); err != nil {
		writeErr(w, 502, errors.New("未能打开编辑器，请核对本机安装"))
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// replayConsole 接收 w、r（请求边界）、p（当前项目）、dir（绑定目录）、id（历史运行）与 token（可选的一次批准）。
// 无返回值。拒绝将流程步骤和工作树命令降级为普通执行，也不允许将已删除的配置或历史文本当作新的命令。
func (m *Module) replayConsole(w http.ResponseWriter, r *http.Request, p *Project, dir, id, token string) {
	w.Header().Set("Cache-Control", "private, no-store")
	// 先取走重跑批准再读本机清单。目录暂时失联、重绑或删除定义时也不得留下可以重放的确认。
	var claimed actionApproval
	if token != "" {
		var ok bool
		claimed, ok = m.replays.claim(token, [32]byte{}, time.Now())
		if !ok {
			writeErr(w, 409, errScriptChanged)
			return
		}
	}
	m.runs.mu.Lock()
	run := m.runs.byID[id]
	m.runs.mu.Unlock()
	if run == nil || run.ProjectID != p.ID || p.Archived || run.binding != p.LocalDir || run.snapshot().Status == "running" || run.Workflow {
		writeErr(w, 409, errScriptChanged)
		return
	}
	if profile, ok := strings.CutPrefix(run.ScriptID, "profile:"); ok {
		rows, err := readRunProfiles(m.st.db, p.ID, profile)
		heads := script.Heads(rows)
		if err != nil || len(heads) != 1 || token != "" {
			writeErr(w, 409, errScriptChanged)
			return
		}
		def, err := profileAtVersion(m.st.db, p.ID, profile, heads[0])
		if err != nil || def.Kind != "task" {
			writeErr(w, 409, errScriptChanged)
			return
		}
		writeJSON(w, 200, map[string]string{"profile": profile, "version": heads[0]})
		return
	}
	if run.ci != nil {
		writeErr(w, 409, errors.New("请从本地 CI 或 Git 操作重新预览检查"))
		return
	}
	if run.Worktree != "" {
		writeErr(w, 409, errors.New("请重新预览工作树命令"))
		return
	}
	scripts, _, version, err := m.scriptsOf(p, dir)
	if err != nil {
		storeErr(w, err)
		return
	}
	for _, candidate := range scripts {
		if candidate.ID != run.ScriptID {
			continue
		}
		wd := filepath.Join(run.root, filepath.FromSlash(candidate.Dir))
		actual, err := filepath.EvalSymlinks(dir)
		if err != nil {
			writeErr(w, 409, errScriptChanged)
			return
		}
		if stat, err := os.Stat(actual); err == nil && !stat.IsDir() {
			actual = filepath.Dir(actual)
		}
		resolved, err := filepath.EvalSymlinks(wd)
		if err != nil || resolved != wd || actual != run.root || !treeContains(run.root, wd) {
			writeErr(w, 409, errScriptChanged)
			return
		}
		info, err := os.Stat(wd)
		if err != nil || !info.IsDir() {
			writeErr(w, 409, errScriptChanged)
			return
		}
		// 清单内容也要核对，不能只看 make 或包管理器的目标名称是否变化。
		_, manifest := treeCommands(wd)
		if manifest == "" && candidate.Source != "custom" {
			writeErr(w, 409, errScriptChanged)
			return
		}
		scope, err := partialDigest("replay", p.ID, p.LocalDir, p.UpdatedAt, id, candidate, version, manifest, workflowIdentity(info))
		if err != nil {
			writeErr(w, 409, errScriptChanged)
			return
		}
		digest := sha256.Sum256([]byte(scope))
		if token == "" {
			approval := m.replays.check("", digest, time.Now())
			if approval == "" {
				writeErr(w, 409, errScriptChanged)
				return
			}
			writeJSON(w, 200, map[string]any{"token": approval, "command": candidate.Command, "directory": wd, "has_env": candidate.HasEnv})
			return
		}
		if claimed.fingerprint != digest || !time.Now().Before(claimed.expires) {
			writeErr(w, 409, errScriptChanged)
			return
		}
		if r.Context().Err() != nil {
			return
		}
		next, err := m.startScript(p, dir, candidate)
		if err != nil {
			writeErr(w, 409, err)
			return
		}
		writeJSON(w, 200, map[string]any{"run": next.snapshot()})
		return
	}
	writeErr(w, 409, errScriptChanged)
}
