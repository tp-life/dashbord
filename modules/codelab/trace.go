// 调用路径能力只返回提交内的函数位置与静态候选。禁止提供源码、工作区路径、远端地址或未确认的项目引用。
package codelab

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"dashbord/modules/codelab/domain"
	"github.com/tp-life/workbench/broker"
)

const traceID = "codelab.trace.v1"

var traceSHA = regexp.MustCompile("^(?:[0-9a-f]{40}|[0-9a-f]{64})$")
var traceName = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]{0,127}$")
var errTrace = errors.New("无法读取指定提交，请核对本机仓库、阅读范围和版本")

// traceQuery 使用阅读仓库编号与相对文件名，禁止传入 Git 表达式或本机目录。空基线表示只分析当前提交。
type traceQuery struct {
	Repo  string          `json:"repo"`
	Head  string          `json:"head"`
	Base  string          `json:"base"`
	Steps []traceLocation `json:"steps"`
}

// traceLocation 仅接收用户选定的仓库相对位置。行号始终由源码模块重新计算。
type traceLocation struct {
	File   string `json:"file"`
	Symbol string `json:"symbol"`
}

// tracePoint 只携带本次查询需要的结构化数据。基线不存在同名定义与正文发生变化必须区分。
type tracePoint struct {
	traceLocation
	Line      int      `json:"line"`
	Readable  bool     `json:"readable"`
	Calls     []string `json:"calls"`
	Unknown   []string `json:"unknown"`
	Truncated bool     `json:"truncated"`
	Change    string   `json:"change,omitempty"`
	Before    int      `json:"before,omitempty"`
	Prior     []string `json:"prior,omitempty"`
}

// traceReply 提供当前版本和本机可读的最近历史提交号。不可用原因不含本机文件系统信息。
type traceReply struct {
	Reason   string       `json:"reason,omitempty"`
	Head     string       `json:"head"`
	Versions []string     `json:"versions"`
	Steps    []tracePoint `json:"steps"`
}

// traceGit 接收限时上下文、已授权目录、输出上限和固定只读命令，返回原始字节或统一错误。
// 禁止按需拉取、交互、对象替换和继承宿主 Git 配置。输出超过上限立即杀掉客户端，不展示错误输出中的本机路径。
func traceGit(ctx context.Context, dir string, max int, args ...string) ([]byte, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-replace-objects", "--literal-pathspecs", "-C", dir}, args...)...)
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/local/bin", "HOME=/nonexistent", "GIT_CONFIG_NOSYSTEM=1", "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0"}
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return nil, errTrace
	}
	raw, err := io.ReadAll(io.LimitReader(out, int64(max)+1))
	if err != nil || len(raw) > max {
		cancel()
		_ = cmd.Wait()
		return nil, errTrace
	}
	if cmd.Wait() != nil {
		return nil, errTrace
	}
	return raw, nil
}

// traceFile 接收上下文、授权仓库、固定提交和相对文件名，返回普通文本或读取错误。直接读取提交对象，不触碰未提交内容、符号链接或子模块。
func traceFile(ctx context.Context, dir, sha, file string) ([]byte, error) {
	row, err := traceGit(ctx, dir, 2048, "ls-tree", "-z", sha, "--", file)
	header, name, ok := strings.Cut(string(row), "\t")
	info := strings.Fields(header)
	if err != nil || !ok || name != file+"\x00" || len(info) != 3 || info[1] != "blob" || !traceSHA.MatchString(info[2]) || (info[0] != "100644" && info[0] != "100755") {
		return nil, errTrace
	}
	raw, err := traceGit(ctx, dir, 1<<20, "cat-file", "blob", info[2])
	if err != nil || bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return nil, errTrace
	}
	return raw, nil
}

// traceReadable 接收已授权仓库目录、相对文件名和提交正文，返回工作区是否仍能准确定位。
// 只比较普通文件的原始字节；即使工作树已改动，仍可比较提交，但不能把旧行号直接用于阅读。
func traceReadable(dir, file string, committed []byte) bool {
	full, rel, err := resolveSafeRepoPath(dir, file)
	if err != nil || filepath.ToSlash(rel) != file {
		return false
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return false
	}
	root, err = filepath.Abs(root)
	if err != nil || full != filepath.Join(root, rel) {
		return false
	}
	info, err := os.Stat(full)
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(len(committed)) {
		return false
	}
	f, err := os.OpenInRoot(root, rel)
	if err != nil {
		return false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(len(committed))+1))
	return err == nil && bytes.Equal(data, committed)
}

// traceDirectory 接收请求上下文和仓库快照，返回是否仍可读取。项目路径每次向所属能力核对，克隆只接受本模块管理的目录。
func (m *Module) traceDirectory(ctx context.Context, r *CodelabRepo) bool {
	if !m.localAllowed() || r == nil || !dirExists(r.LocalDir) {
		return false
	}
	if r.Source == "clone" {
		return m.ownsDir(r.LocalDir)
	}
	if r.Source != "project" || r.ProjectID == "" {
		return false
	}
	refs, err := m.localProjects(ctx, r.ProjectID)
	if err != nil || len(refs) != 1 {
		return false
	}
	return boundReader(refs[0], []CodelabRepo{*r}, readerTarget{ProjectID: r.ProjectID, File: strings.TrimSuffix(r.Subdir, "/") + "/probe"}) == r.ID
}

// tracePath 接收上下文、调用者和定位清单，返回按输入顺序核对后的版本与静态结构。仓库读取不加写锁，外部工作不持有数据库事务。
// 只允许内置学习模块按用户选定范围调用，权限、版本或任一符号不成立时不返回部分结果。
func (m *Module) tracePath(ctx context.Context, caller broker.Caller, q traceQuery) (traceReply, error) {
	if !caller.Internal || caller.ID != "practice" || caller.Kind != "builtin" || !m.localAllowed() {
		return traceReply{}, broker.ErrCapabilityDenied
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	if len(q.Repo) != 36 || len(q.Steps) > 12 {
		return traceReply{Reason: "请选择仓库，最多核对十二个函数"}, nil
	}
	r, err := m.Store.GetCodelabRepo(q.Repo)
	if err != nil || !m.traceDirectory(ctx, r) {
		return traceReply{Reason: "仓库未关联、未克隆或无权访问，请在源码阅读中核对本机版本"}, nil
	}
	reply, err := inspectTrace(ctx, r, q)
	if err != nil {
		return traceReply{Reason: err.Error()}, nil
	}
	// 版本切换、删除仓库或撤销路径绑定后不能继续回送旧位置。
	latest, err := m.Store.GetCodelabRepo(q.Repo)
	if err != nil || latest == nil || latest.Subdir != r.Subdir || latest.LocalDir != r.LocalDir || latest.Commit != r.Commit || !m.traceDirectory(ctx, latest) {
		return traceReply{Reason: "仓库绑定已变化，请重新核对"}, nil
	}
	return reply, nil
}

// inspectTrace 接收限时上下文、只读仓库快照和位置清单，返回固定提交下的符号位置和对比结果。仅查询本机祖先历史，绝不切换实际工作树。
func inspectTrace(ctx context.Context, r *CodelabRepo, q traceQuery) (traceReply, error) {
	dir := r.LocalDir
	var out traceReply
	versions, err := traceGit(ctx, dir, 4096, "rev-list", "--max-count=24", "HEAD")
	if err != nil {
		return out, errTrace
	}
	out.Versions = strings.Fields(string(versions))
	if len(out.Versions) == 0 || !traceSHA.MatchString(out.Versions[0]) {
		return out, errTrace
	}
	out.Head = out.Versions[0]
	if (q.Head != "" && q.Head != out.Head) || (r.Commit != "" && !sameCommit(r.Commit, out.Head)) {
		return out, errors.New("仓库提交已变化，请重新选择或在源码阅读中关联对应版本")
	}
	if q.Base != "" {
		if !traceSHA.MatchString(q.Base) || q.Base == out.Head {
			return out, errors.New("请选择另一个完整提交号作为对照")
		}
		if _, err = traceGit(ctx, dir, 64, "merge-base", "--is-ancestor", q.Base, out.Head); err != nil {
			return out, errors.New("缺少本机祖先提交，无法比较两个版本")
		}
	}
	cache := map[string][]byte{}
	// read 接收固定提交和仓库内定位，返回符号分析或错误。同一文件只读取一次，限制单次请求的解析总量。
	read := func(sha string, loc traceLocation) (domain.Function, error) {
		key := sha + ":" + loc.File
		if ctx.Err() != nil {
			return domain.Function{}, errTrace
		}
		data, ok := cache[key]
		if !ok {
			var e error
			data, e = traceFile(ctx, dir, sha, loc.File)
			if e != nil {
				return domain.Function{}, e
			}
			cache[key] = data
		}
		return domain.InspectFunction(path.Ext(loc.File), data, loc.Symbol)
	}
	for _, loc := range q.Steps {
		file := loc.File
		if !traceName.MatchString(loc.Symbol) || len(file) > 384 || file == "" || path.IsAbs(file) || path.Clean(file) != file || strings.HasPrefix(file, "../") || strings.ContainsAny(file, "\\:\x00\r\n") || r.Subdir != "" && !strings.HasPrefix(file, strings.TrimSuffix(r.Subdir, "/")+"/") {
			return out, errTrace
		}
		fn, err := read(out.Head, loc)
		if err != nil {
			return out, err
		}
		point := tracePoint{traceLocation: loc, Readable: traceReadable(dir, file, cache[out.Head+":"+file]), Line: fn.Line, Calls: fn.Calls, Unknown: fn.Unknown, Truncated: fn.Truncated}
		if q.Base != "" {
			point.Change = "unresolved"
			if prior, err := read(q.Base, loc); err == nil {
				point.Before, point.Prior = prior.Line, prior.Calls
				point.Change = "same"
				if prior.Digest != fn.Digest {
					point.Change = "changed"
				}
				point.Truncated = point.Truncated || prior.Truncated
			}
		}
		out.Steps = append(out.Steps, point)
	}
	head, err := traceGit(ctx, dir, 100, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil || strings.TrimSpace(string(head)) != out.Head {
		return out, errTrace
	}
	return out, nil
}
