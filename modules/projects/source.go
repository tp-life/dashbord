// 项目源码仅从当前提交对象读取，路径、正文、文件历史与行来源都是可重建的本机投影，不写数据库、同步或备份。
package projects

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"dashbord/modules/projects/domain/repository"
)

const (
	sourceLimit       = 512 << 10
	sourcePage        = 200
	sourceHistoryPage = 30
)

var errSourceChanged = errors.New("项目、提交或文件已变化，请从根目录刷新")

// sourceEntry 的对象号来自已验证提交的树项。链接和子模块只显示元信息，永远不沿其目标继续读取。
type sourceEntry struct {
	Name   string `json:"name"`
	Mode   string `json:"mode"`
	Object string `json:"object"`
	Size   int64  `json:"size"`
}

// sourceOrigin 是一行对应的原始提交和作者，不保存文件内容副本。
type sourceOrigin struct {
	SHA    string `json:"sha"`
	Author string `json:"author"`
}

// sourcePageView 绑定完整提交、相对路径及分页基线。历史、目录和正文分页互相独立。
type sourcePageView struct {
	Workspace string       `json:"workspace"`
	Mode      string       `json:"mode"`
	Maximum   int          `json:"maximum"`
	Deferred  bool         `json:"deferred,omitempty"`
	Image     *sourceImage `json:"image,omitempty"`
	large     bool
	Head      string         `json:"head"`
	Path      string         `json:"path"`
	Limit     int            `json:"limit"`
	Entry     *sourceEntry   `json:"entry,omitempty"`
	Children  []sourceEntry  `json:"children,omitempty"`
	Skip      int            `json:"skip"`
	More      bool           `json:"more"`
	Lines     []string       `json:"lines,omitempty"`
	Origins   []sourceOrigin `json:"origins,omitempty"`
	Count     int            `json:"count"`
	Reason    string         `json:"reason,omitempty"`
	History   []Commit       `json:"history,omitempty"`
	// 只在编辑器定位时传入本次工作树文件，避免为比较全文再次打开可变路径。该字段不返回浏览器或持久化。
	expectedText []byte
}

// sourceGit 接收 ctx（限时上下文）、root（项目根目录）和 args（只读 Git 参数），返回有上限的原始输出或错误。
// 禁止按需拉取、替换对象和路径通配。历史、目录和逐行元信息也有总量上限，避免异常仓库耗尽进程内存。
func sourceGit(ctx context.Context, root string, args ...string) ([]byte, error) {
	flags := append([]string{"-C", root, "--literal-pathspecs", "--no-replace-objects"}, stableConfig...)
	cmd := exec.CommandContext(ctx, "git", append(flags, args...)...)
	cmd.Env = append(gitEnv(), "GIT_NO_LAZY_FETCH=1")
	// 用户取消或输出越界时，辅助进程也必须释放管道，否则主进程退出后读取仍可能阻塞。
	isolateCheckProcess(cmd)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	const limit = 8 << 20
	out, readErr := io.ReadAll(io.LimitReader(pipe, limit+1))
	if readErr != nil || len(out) > limit {
		// 先关管道再等待退出，避免 Git 在超出上限后继续等待写入。
		_ = pipe.Close()
		_ = cmd.Cancel()
		_ = cmd.Wait()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("源码信息过大或读取中断，请在本机查看")
	}
	if err = cmd.Wait(); ctx.Err() != nil {
		return nil, ctx.Err()
	} else if err != nil {
		return nil, errors.New("无法读取本机 Git 对象，请确认已有提交且对象完整")
	}
	return out, nil
}

// sourceEntries 输入 raw（ls-tree -lz 的零字节分隔记录），返回可安全展示的树项或格式错误。保留路径中的空格和通配字符。
func sourceEntries(raw []byte) ([]sourceEntry, error) {
	var items []sourceEntry
	for len(raw) > 0 {
		record, rest, ok := bytes.Cut(raw, []byte{0})
		if !ok {
			return nil, errSourceChanged
		}
		raw = rest
		meta, name, ok := strings.Cut(string(record), "\t")
		f := strings.Fields(meta)
		if !ok || len(f) != 4 || validSHA(f[2]) != nil {
			return nil, errSourceChanged
		}
		if repository.CheckSourcePath(name) != nil || name == "" {
			continue
		}
		item := sourceEntry{Name: name, Mode: f[0], Object: f[2]}
		if f[3] != "-" {
			size, err := strconv.ParseInt(f[3], 10, 64)
			if err != nil || size < 0 {
				return nil, errSourceChanged
			}
			item.Size = size
		}
		items = append(items, item)
	}
	return items, nil
}

// load 接收 ctx（限时上下文）、root（已核实根目录）和 mode（浏览、历史或逐行来源）。返回读取错误。
// 每次先从固定提交精确查找路径，后续只使用 Git 返回的对象号，不能凭客户端对象号读取无关对象。
func (v *sourcePageView) load(ctx context.Context, root, mode string) error {
	tree := v.Head
	if v.Path != "" {
		raw, err := sourceGit(ctx, root, "ls-tree", "-lz", "--full-tree", v.Head, "--", v.Path)
		if err != nil {
			return err
		}
		entries, err := sourceEntries(raw)
		if err != nil || len(entries) != 1 || entries[0].Name != v.Path {
			return errSourceChanged
		}
		v.Entry = &entries[0]
		tree = v.Entry.Object
		switch v.Entry.Mode {
		case "040000":
		case "100644", "100755":
			if mode == "history" {
				return v.history(ctx, root)
			}
			return v.content(ctx, root, mode == "blame")
		default:
			return errors.New("符号链接与子模块仅显示目录条目")
		}
	}
	if mode != "browse" {
		return errors.New("请选择普通文件")
	}
	raw, err := sourceGit(ctx, root, "ls-tree", "-lz", tree)
	if err != nil {
		return err
	}
	items, err := sourceEntries(raw)
	if err != nil || v.Skip > len(items) {
		return errSourceChanged
	}
	end := min(len(items), v.Skip+sourcePage)
	v.Children, v.More = items[v.Skip:end], end < len(items)
	return nil
}

// history 输入 ctx（请求上下文）和 root（工作树根目录），返回历史读取错误。独立于正文阈值，允许查看大文件及二进制历史。
// 跟随重命名，只取作者、摘要和提交号。以同一完整提交逐页读取，多取一项判断是否还有下一页。
func (v *sourcePageView) history(ctx context.Context, root string) error {
	raw, err := sourceGit(ctx, root, "log", "--no-ext-diff", "--no-textconv", "--follow", "--format=%H%x00%x00%an%x00%x00%at%x00%x00%s%x00%x1e", "--skip="+strconv.Itoa(v.Skip), "-n", strconv.Itoa(sourceHistoryPage+1), v.Head, "--", v.Path)
	if err != nil {
		return err
	}
	commits := parseLog(raw)
	v.More = len(commits) > sourceHistoryPage
	v.History = commits[:min(len(commits), sourceHistoryPage)]
	return nil
}

// content 输入 ctx（请求上下文）、root（根目录）、blame（是否读取本页行来源），返回正文或来源错误。
// 只读原始 blob，不触发检出过滤器；末尾换行不另算一行，保持行号和 Git 一致。超限与二进制文件禁止截取后冒充完整文本。
func (v *sourcePageView) content(ctx context.Context, root string, blame bool) error {
	if v.Entry.Size > sourceMaximum {
		v.Reason = "文件超过按需加载上限，可查看历史或从本机目录打开"
		return nil
	}
	if v.Entry.Size > sourceLimit && !v.large {
		v.Deferred = true
		return nil
	}
	raw, err := sourceGit(ctx, root, "cat-file", "blob", v.Entry.Object)
	if err != nil {
		return err
	}
	if int64(len(raw)) != v.Entry.Size {
		return errSourceChanged
	}
	// 行号只对全文相同的版本有效。分页输出不能发现当前页之外的插入、换行或末尾变化。
	if v.expectedText != nil && !bytes.Equal(raw, v.expectedText) {
		return errors.New("工作树文件与提交内容不同，请从本机目录打开")
	}
	if img := inspectImage(raw); img != nil {
		v.Image = img
		return nil
	}
	if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		v.Reason = "二进制或非 UTF-8 文件，仅展示元数据和历史"
		return nil
	}
	if len(raw) == 0 {
		return nil
	}
	// 对大量短行的文件只分配当前页的字符串。按实际换行计算总数，末尾没有换行的最后一行同样可定位。
	text := bytes.TrimSuffix(raw, []byte("\n"))
	v.Count = bytes.Count(text, []byte("\n")) + 1
	if v.Skip >= v.Count {
		return errSourceChanged
	}
	end := min(v.Count, v.Skip+sourcePage)
	v.More = end < v.Count
	for i := 0; i < end; i++ {
		line, rest, _ := bytes.Cut(text, []byte("\n"))
		if i >= v.Skip {
			v.Lines = append(v.Lines, string(line))
		}
		text = rest
	}
	if !blame {
		return nil
	}
	span := strconv.Itoa(v.Skip+1) + "," + strconv.Itoa(end)
	data, err := sourceGit(ctx, root, "blame", "--no-textconv", "--line-porcelain", "-L", span, v.Head, "--", v.Path)
	if err != nil {
		return err
	}
	v.Origins, err = sourceOrigins(data, v.Skip, v.Lines)
	return err
}

// sourceOrigins 接收 raw（逐行记录）、skip（页前行数）和 lines（预览原文），返回对齐后的来源或漂移错误。
// 只在记录开头解析提交及目标行号，以制表符开头的源码必须原样匹配，防止代码文本被解释成作者字段。
func sourceOrigins(raw []byte, skip int, lines []string) ([]sourceOrigin, error) {
	var out []sourceOrigin
	var item sourceOrigin
	for _, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		if len(out) >= len(lines) {
			return nil, errSourceChanged
		}
		if item.SHA == "" {
			f := strings.Fields(line)
			if len(f) < 3 || validSHA(f[0]) != nil || f[2] != strconv.Itoa(skip+len(out)+1) {
				return nil, errSourceChanged
			}
			item.SHA = f[0]
		} else if strings.HasPrefix(line, "author ") {
			item.Author = strings.TrimPrefix(line, "author ")
		} else if strings.HasPrefix(line, "\t") {
			if line[1:] != lines[len(out)] {
				return nil, errSourceChanged
			}
			out = append(out, item)
			item = sourceOrigin{}
		}
	}
	if len(out) != len(lines) {
		return nil, errSourceChanged
	}
	return out, nil
}

// handleSource 接收 w（响应）和 r（项目、版本、路径与分页请求），无返回值，参数无效或现场变化时拒绝读取。
// 数据库只取项目快照，不持有事务等待 Git。跨页核对绑定版本与 HEAD，避免重绑目录后把新仓库内容放到旧页面。
func (m *Module) handleSource(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !m.requireSource(w, false) {
		return
	}
	p, _, ok := m.project(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	version, err := time.Parse(time.RFC3339Nano, q.Get("updated_at"))
	if err != nil || !version.Equal(p.UpdatedAt) {
		writeErr(w, 409, errSourceChanged)
		return
	}
	skip, err := strconv.Atoi(q.Get("skip"))
	mode := q.Get("mode")
	v := sourcePageView{Mode: mode, Path: q.Get("path"), Skip: skip, Limit: sourceLimit, Maximum: sourceMaximum, large: q.Get("large") == "1"}
	if err != nil || skip < 0 || skip > sourceMaximum || repository.CheckSourcePath(v.Path) != nil || (mode != "browse" && mode != "blame" && mode != "history") {
		writeErr(w, 400, errors.New("源码路径、模式或页码无效"))
		return
	}
	ctx, cancel := context.WithTimeout(context.WithValue(r.Context(), isolatedGitRead{}, true), readTimeout)
	defer cancel()
	root, scope, err := sourceWorkspace(ctx, p)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	// 新页面从最新根目录建立基线，后续请求必须原样传回。旧版省略该参数时保留只读入口，
	// 仍核对项目版本、完整提交和单次读取前后的目录。显式发送空摘要不能冒充省略参数。
	v.Workspace = scope
	start := v.Path == "" && skip == 0 && mode == "browse" && q.Get("head") == "" && q.Get("workspace") == ""
	if !start && (q.Get("head") == "" || q.Has("workspace") && q.Get("workspace") != scope) {
		writeErr(w, 409, errSourceChanged)
		return
	}
	raw, err := sourceGit(ctx, root, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	v.Head = strings.TrimSpace(string(raw))
	if validSHA(v.Head) != nil || (!start && q.Get("head") != v.Head) {
		writeErr(w, 409, errSourceChanged)
		return
	}
	if err = v.load(ctx, root, mode); err != nil {
		writeErr(w, 409, err)
		return
	}
	if !m.sourceCurrent(ctx, p.ID, scope, v.Head) {
		writeErr(w, 409, errSourceChanged)
		return
	}
	if !m.requireSource(w, false) {
		return
	}
	writeJSON(w, 200, v)
}
