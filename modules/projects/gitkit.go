// 项目模块的本机 Git 命令适配和仓库信息读取。
package projects

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"dashbord/modules/projects/domain/repository"
)

// git runs the local git CLI. Everything is read-only except fetch / pull --ff-only / push.

const (
	readTimeout   = 20 * time.Second
	remoteTimeout = 3 * time.Minute
	// maxFileDiff caps one file's patch in a commit or working-tree diff.
	maxFileDiff = 200 << 10
	maxLog      = 500
)

var errNotRepo = errors.New("不是 git 仓库")

type gitError struct {
	args   []string
	stderr string
	err    error
}

// Error 无参数，返回清理了仓库地址的 string。诊断为空时回退到进程错误，不产生新错误。
func (e *gitError) Error() string {
	msg := strings.TrimSpace(e.stderr)
	if msg == "" {
		msg = e.err.Error()
	}
	return "git " + e.args[0] + ": " + gitDiagnostic(msg)
}

func gitEnv() []string {
	env := append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0", // never wait for a username/password on a terminal nobody sees
		"GIT_OPTIONAL_LOCKS=0",  // background status must not take index.lock from the user's editor
		"LC_ALL=C",              // parseable, untranslated output
		"GIT_PAGER=cat", "PAGER=cat",
	)
	if os.Getenv("GIT_SSH_COMMAND") == "" {
		// Fail instead of prompting for a key passphrase; ssh-agent keys still work.
		env = append(env, "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
	}
	return env
}

// stableConfig overrides user settings that change the output format we parse
// (mnemonic / no prefixes, signature lines in log, relative diffs, colors, quoted paths).
var stableConfig = []string{
	"-c", "color.ui=never",
	"-c", "core.quotepath=off",
	"-c", "diff.mnemonicPrefix=false",
	"-c", "diff.noprefix=false",
	"-c", "diff.relative=false",
	"-c", "log.showSignature=false",
	"-c", "diff.external=",
}

// runGit 接收 ctx（请求上下文）、dir（工作树）和 args（服务端构造的参数），返回标准输出或 Git 诊断。
func runGit(ctx context.Context, dir string, args ...string) ([]byte, error) {
	return runGitEnv(ctx, dir, nil, args...)
}

// isolatedGitRead 仅标记可随订阅或页面取消的只读调用。不能把立即终止进程组的策略用于提交、变基等写入。
type isolatedGitRead struct{}

// isolateCheckProcess 接收 cmd（尚未启动的只读 Git 命令），无返回值。
// 取消处理由 os/exec 在命令启动后调用，进程组已退出视为完成，其他系统错误交给 Wait 处理。
func isolateCheckProcess(cmd *exec.Cmd) {
	// 只结束 Git 主进程会让仍在扫描的辅助进程持有输出管道，导致最后一个订阅者无法释放并发槽。
	// 分组只覆盖本次命令。逃离组的进程仍可能保持管道，额外限制退出后的输出等待时间。
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 500 * time.Millisecond
	// 无参取消函数只作用于本命令独立的进程组。不存在的组表示命令已在取消前结束。
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
}

// runGitEnv 接收 ctx（限时请求）、dir（工作树）、extra（仅服务端提供的环境覆盖）和 args（固定参数）。
// 返回命令输出或已清理的诊断。缺少外层截止时间时使用读取上限，避免无人值守的编辑器或钩子持续占用执行权。
func runGitEnv(ctx context.Context, dir string, extra []string, args ...string) ([]byte, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, readTimeout)
		defer cancel()
	}
	cmd := exec.CommandContext(ctx, "git", append(append([]string{"-C", dir}, stableConfig...), args...)...)
	if queued, _ := ctx.Value(isolatedGitRead{}).(bool); queued {
		isolateCheckProcess(cmd)
	}
	cmd.Env = append(gitEnv(), extra...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return nil, fmt.Errorf("git %s 超时", args[0])
		}
		if strings.Contains(stderr.String(), "not a git repository") {
			return nil, errNotRepo
		}
		return nil, &gitError{args: args, stderr: stderr.String(), err: err}
	}
	return stdout.Bytes(), nil
}

// ---------------------------------------------------------------- status

// FileChange is one entry of `git status`.
type FileChange struct {
	Path     string `json:"path"`
	OrigPath string `json:"orig_path,omitempty"`
	// Index / Worktree are the porcelain status letters ('.' = unchanged, M A D R C T U, '?' untracked).
	Index    string `json:"index"`
	Worktree string `json:"worktree"`
	Kind     string `json:"kind"` // modified | added | deleted | renamed | untracked | conflict | typechange
	Staged   bool   `json:"staged"`
}

// Status is a full working-tree status.
type Status struct {
	GitSnapshot
	Files []FileChange `json:"files"`
}

// gitStatus reads branch, upstream, ahead/behind and changed files.
func gitStatus(ctx context.Context, dir string) (*Status, error) {
	out, err := runGit(ctx, dir, "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all")
	if err != nil {
		return nil, err
	}
	st := parseStatus(out)
	st.IsRepo = true
	if st.HeadSHA != "" {
		if c, err := gitLog(ctx, dir, "HEAD", 0, 1); err == nil && len(c) == 1 {
			st.HeadMsg, st.HeadAuthor, st.HeadAt = c[0].Subject, c[0].Author, c[0].At
		}
	}
	st.CheckedAt = time.Now().UTC()
	return st, nil
}

func parseStatus(out []byte) *Status {
	st := &Status{Files: []FileChange{}}
	recs := strings.Split(string(out), "\x00")
	for i := 0; i < len(recs); i++ {
		r := recs[i]
		if r == "" {
			continue
		}
		switch {
		case strings.HasPrefix(r, "# branch.oid "):
			if oid := strings.TrimPrefix(r, "# branch.oid "); oid != "(initial)" {
				st.HeadSHA = oid
			}
		case strings.HasPrefix(r, "# branch.head "):
			h := strings.TrimPrefix(r, "# branch.head ")
			if h == "(detached)" {
				st.Detached = true
			} else {
				st.Branch = h
			}
		case strings.HasPrefix(r, "# branch.upstream "):
			st.Upstream = strings.TrimPrefix(r, "# branch.upstream ")
		case strings.HasPrefix(r, "# branch.ab "):
			for _, f := range strings.Fields(strings.TrimPrefix(r, "# branch.ab ")) {
				n, _ := strconv.Atoi(f[1:])
				if f[0] == '+' {
					st.Ahead = n
				} else {
					st.Behind = n
				}
			}
		case strings.HasPrefix(r, "1 "):
			if f := strings.SplitN(r, " ", 9); len(f) == 9 {
				st.Files = append(st.Files, change(f[1], f[8], ""))
			}
		case strings.HasPrefix(r, "2 "):
			if f := strings.SplitN(r, " ", 10); len(f) == 10 {
				orig := ""
				if i+1 < len(recs) {
					orig = recs[i+1]
					i++
				}
				st.Files = append(st.Files, change(f[1], f[9], orig))
			}
		case strings.HasPrefix(r, "u "):
			if f := strings.SplitN(r, " ", 11); len(f) == 11 {
				st.Files = append(st.Files, FileChange{Path: f[10], Index: f[1][:1], Worktree: f[1][1:], Kind: "conflict"})
			}
		case strings.HasPrefix(r, "? "):
			st.Files = append(st.Files, FileChange{Path: r[2:], Index: "?", Worktree: "?", Kind: "untracked"})
		}
	}
	for _, f := range st.Files {
		switch f.Kind {
		case "untracked":
			st.Untracked++
		case "conflict":
			st.Conflicted++
		default:
			st.Changed++
		}
	}
	return st
}

func change(xy, path, orig string) FileChange {
	x, y := xy[:1], xy[1:]
	c := FileChange{Path: path, OrigPath: orig, Index: x, Worktree: y, Staged: x != "."}
	code := x
	if code == "." {
		code = y
	}
	switch code {
	case "A":
		c.Kind = "added"
	case "D":
		c.Kind = "deleted"
	case "R", "C":
		c.Kind = "renamed"
	case "T":
		c.Kind = "typechange"
	default:
		c.Kind = "modified"
	}
	return c
}

// ---------------------------------------------------------------- log

// Commit is one log entry.
type Commit struct {
	SHA         string    `json:"sha"`
	Parents     []string  `json:"parents"`
	Author      string    `json:"author"`
	AuthorEmail string    `json:"author_email"`
	At          time.Time `json:"at"`
	Refs        []string  `json:"refs,omitempty"`
	Subject     string    `json:"subject"`
	Body        string    `json:"body,omitempty"`
}

const logFormat = "%H%x00%P%x00%an%x00%ae%x00%at%x00%D%x00%s%x00%b%x1e"

func gitLog(ctx context.Context, dir, ref string, skip, limit int) ([]Commit, error) {
	return gitLogFiltered(ctx, dir, ref, skip, limit, "", "", "")
}

func gitLogFiltered(ctx context.Context, dir, ref string, skip, limit int, query, author, pathFilter string) ([]Commit, error) {
	if limit <= 0 || limit > maxLog {
		limit = 100
	}
	args := []string{"log", "--format=" + logFormat, "--date-order", "-n", strconv.Itoa(limit)}
	if skip > 0 {
		args = append(args, "--skip", strconv.Itoa(skip))
	}
	if q := strings.TrimSpace(query); q != "" {
		args = append(args, "--regexp-ignore-case", "--fixed-strings", "--grep="+q)
	}
	if a := strings.TrimSpace(author); a != "" {
		args = append(args, "--regexp-ignore-case", "--author="+a)
	}
	switch ref {
	case "", "HEAD":
		args = append(args, "HEAD")
	case "--all":
		args = append(args, "--all")
	default:
		if err := validRef(ref); err != nil {
			return nil, err
		}
		args = append(args, ref)
	}
	args = append(args, "--")
	if pf := strings.TrimSpace(pathFilter); pf != "" {
		if _, err := repoPath(dir, pf); err != nil {
			return nil, err
		}
		args = append(args, pf)
	}
	out, err := runGit(ctx, dir, args...)
	if err != nil {
		// An empty repository has no HEAD yet.
		var ge *gitError
		if errors.As(err, &ge) && (strings.Contains(ge.stderr, "does not have any commits") ||
			((ref == "" || ref == "HEAD") && strings.Contains(ge.stderr, "bad revision 'HEAD'"))) {
			return []Commit{}, nil
		}
		return nil, err
	}
	return parseLog(out), nil
}

// gitLogRange lists commits reachable from to but not from, newest first.
func gitLogRange(ctx context.Context, dir, from, to string, limit int) ([]Commit, error) {
	if err := validSHA(from); err != nil {
		return nil, err
	}
	if err := validSHA(to); err != nil {
		return nil, err
	}
	out, err := runGit(ctx, dir, "log", "--format="+logFormat, "-n", strconv.Itoa(limit), to, "^"+from, "--")
	if err != nil {
		return nil, err
	}
	return parseLog(out), nil
}

func parseLog(out []byte) []Commit {
	commits := []Commit{}
	for _, rec := range strings.Split(string(out), "\x1e") {
		rec = strings.TrimLeft(rec, "\n")
		if rec == "" {
			continue
		}
		f := strings.SplitN(rec, "\x00", 8)
		if len(f) < 8 {
			continue
		}
		ts, _ := strconv.ParseInt(f[4], 10, 64)
		c := Commit{
			SHA: f[0], Parents: strings.Fields(f[1]), Author: f[2], AuthorEmail: f[3],
			At: time.Unix(ts, 0).UTC(), Subject: f[6], Body: strings.TrimSpace(f[7]),
		}
		if c.Parents == nil {
			c.Parents = []string{}
		}
		for _, r := range strings.Split(f[5], ", ") {
			if r = strings.TrimSpace(r); r != "" {
				c.Refs = append(c.Refs, r)
			}
		}
		commits = append(commits, c)
	}
	return commits
}

// validRef rejects anything that could be read as an option or a range expression with side effects.
func validRef(ref string) error {
	if ref == "" || strings.HasPrefix(ref, "-") || strings.ContainsAny(ref, " \t\n\x00~^:?*[\\") || strings.Contains(ref, "..") {
		return fmt.Errorf("无效的引用：%q", ref)
	}
	return nil
}

func validSHA(sha string) error {
	if len(sha) < 4 || len(sha) > 64 {
		return fmt.Errorf("无效的提交：%q", sha)
	}
	for _, r := range sha {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return fmt.Errorf("无效的提交：%q", sha)
		}
	}
	return nil
}

// ---------------------------------------------------------------- commit detail & diffs

// FileDiff is one file of a patch.
type FileDiff struct {
	Path      string `json:"path"`
	OrigPath  string `json:"orig_path,omitempty"`
	Status    string `json:"status"` // A M D R C T
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Binary    bool   `json:"binary,omitempty"`
	Patch     string `json:"patch"`
	Truncated bool   `json:"truncated,omitempty"`
}

// CommitDetail is a commit with its per-file diff against the first parent.
type CommitDetail struct {
	Commit
	Committer string     `json:"committer"`
	Files     []FileDiff `json:"files"`
}

func gitShow(ctx context.Context, dir, sha string) (*CommitDetail, error) {
	if err := validSHA(sha); err != nil {
		return nil, err
	}
	head, err := runGit(ctx, dir, "show", "-s", "--format="+logFormat+"%cn", sha, "--")
	if err != nil {
		return nil, err
	}
	parts := strings.SplitN(string(head), "\x1e", 2)
	cs := parseLog([]byte(parts[0] + "\x1e"))
	if len(cs) != 1 {
		return nil, fmt.Errorf("找不到提交 %s", sha)
	}
	d := &CommitDetail{Commit: cs[0], Files: []FileDiff{}}
	if len(parts) == 2 {
		d.Committer = strings.TrimSpace(parts[1])
	}
	// Merge commits: diff against the first parent, like most web UIs.
	args := []string{"show", "--format=", "--patch", "-M", "--first-parent", "--no-ext-diff", "--src-prefix=a/", "--dst-prefix=b/", sha, "--"}
	if len(d.Parents) == 0 {
		args = []string{"show", "--format=", "--patch", "--root", "--no-ext-diff", "--src-prefix=a/", "--dst-prefix=b/", sha, "--"}
	}
	patch, err := runGit(ctx, dir, args...)
	if err != nil {
		return nil, err
	}
	d.Files = splitPatch(string(patch))
	return d, nil
}

// splitPatch splits a unified git patch into files and counts added / removed lines.
func splitPatch(patch string) []FileDiff {
	files := []FileDiff{}
	chunks := strings.Split("\n"+patch, "\ndiff --git ")
	for _, ch := range chunks[1:] {
		body := "diff --git " + ch
		fd := FileDiff{Status: "M"}
		lines := strings.Split(body, "\n")
		inHunk := false
		for _, ln := range lines {
			switch {
			case !inHunk && strings.HasPrefix(ln, "--- "):
				if p := strings.TrimPrefix(ln, "--- "); p != "/dev/null" {
					fd.OrigPath = strings.TrimPrefix(p, "a/")
				}
			case !inHunk && strings.HasPrefix(ln, "+++ "):
				if p := strings.TrimPrefix(ln, "+++ "); p != "/dev/null" {
					fd.Path = strings.TrimPrefix(p, "b/")
				}
			case !inHunk && strings.HasPrefix(ln, "new file mode"):
				fd.Status = "A"
			case !inHunk && strings.HasPrefix(ln, "deleted file mode"):
				fd.Status = "D"
			case !inHunk && strings.HasPrefix(ln, "rename from "):
				fd.Status, fd.OrigPath = "R", strings.TrimPrefix(ln, "rename from ")
			case !inHunk && strings.HasPrefix(ln, "rename to "):
				fd.Path = strings.TrimPrefix(ln, "rename to ")
			case !inHunk && strings.HasPrefix(ln, "Binary files "):
				fd.Binary = true
			case strings.HasPrefix(ln, "@@"):
				inHunk = true
			case inHunk && strings.HasPrefix(ln, "+"):
				fd.Additions++
			case inHunk && strings.HasPrefix(ln, "-"):
				fd.Deletions++
			}
		}
		if fd.Path == "" {
			fd.Path = fd.OrigPath
		}
		if fd.Path == "" {
			// Binary or mode-only change without ---/+++ lines: take the path from the header.
			if h := strings.TrimPrefix(lines[0], "diff --git "); strings.HasPrefix(h, "a/") {
				if i := strings.Index(h, " b/"); i > 0 {
					fd.OrigPath, fd.Path = h[2:i], h[i+3:]
				}
			}
		}
		if fd.Status == "M" && fd.OrigPath == fd.Path {
			fd.OrigPath = ""
		}
		if fd.Status == "D" {
			fd.Path, fd.OrigPath = fd.OrigPath, ""
		}
		fd.Patch = strings.TrimRight(body, "\n")
		if len(fd.Patch) > maxFileDiff {
			fd.Patch, fd.Truncated = truncUTF8(fd.Patch, maxFileDiff), true
		}
		files = append(files, fd)
	}
	return files
}

func truncUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && n < len(s) && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n]
}

// gitWorkDiff 接收 ctx（上下文）、dir（工作树）、path（单文件路径）、staged（比较索引与提交还是工作区与索引）。
// 返回仅供展示的差异或 Git 错误。禁用路径展开，确保显示文件与后续按行选择完全对应。
func gitWorkDiff(ctx context.Context, dir, path string, staged bool) (*FileDiff, error) {
	clean, err := repoPath(dir, path)
	if err != nil {
		return nil, err
	}
	args := []string{"--literal-pathspecs", "diff", "--no-ext-diff", "--no-textconv", "-M", "--src-prefix=a/", "--dst-prefix=b/"}
	if staged {
		args = append(args, "--cached")
	}
	out, err := runGit(ctx, dir, append(args, "--", clean)...)
	if err != nil {
		return nil, err
	}
	// 未合并文件通常使用双列组合差异。统一差异解析器只认识单列，不能把冲突误报成空文件。
	if !staged && (bytes.HasPrefix(out, []byte("diff --cc ")) || bytes.HasPrefix(out, []byte("diff --combined ")) || bytes.HasPrefix(out, []byte("* Unmerged path "))) {
		return &FileDiff{Path: clean, Status: "U", Patch: truncUTF8(string(out), maxFileDiff), Truncated: len(out) > maxFileDiff, Binary: bytes.Contains(out, []byte("Binary files "))}, nil
	}
	if files := splitPatch(string(out)); len(files) > 0 {
		return &files[0], nil
	}
	if staged {
		return &FileDiff{Path: clean, Status: "M"}, nil
	}
	// 空差异也可能是未改动或已忽略的文件。仅为 Git 确认的单个未跟踪文件生成新增预览，
	// 不允许将此入口当作读取仓库私有配置、忽略项或工作树外任意路径的通道。
	unknown, err := runGit(ctx, dir, "--literal-pathspecs", "ls-files", "--others", "--exclude-standard", "-z", "--", clean)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(unknown, []byte(clean+"\x00")) {
		return &FileDiff{Path: clean, Status: "M"}, nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Lstat(clean)
	if err != nil {
		return &FileDiff{Path: clean, Status: "M"}, nil
	}
	fd := &FileDiff{Path: clean, Status: "A"}
	if !info.Mode().IsRegular() {
		return fd, nil
	}
	file, err := root.Open(clean)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if actual, err := file.Stat(); err != nil || !os.SameFile(info, actual) {
		return nil, errPartialChanged
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxFileDiff+1))
	if err != nil {
		return nil, err
	}
	if bytes.IndexByte(raw, 0) >= 0 {
		fd.Binary = true
		return fd, nil
	}
	if len(raw) > maxFileDiff {
		raw, fd.Truncated = []byte(truncUTF8(string(raw), maxFileDiff)), true
	}
	text := strings.TrimSuffix(string(raw), "\n")
	var b strings.Builder
	n := strings.Count(text, "\n") + 1
	fmt.Fprintf(&b, "diff --git a/%s b/%s\nnew file\n--- /dev/null\n+++ b/%s\n@@ -0,0 +1,%d @@\n", clean, clean, clean, n)
	for _, ln := range strings.Split(text, "\n") {
		b.WriteString("+" + ln + "\n")
	}
	fd.Patch, fd.Additions = strings.TrimRight(b.String(), "\n"), n
	return fd, nil
}

// readHead 接收 path（本机路径）与 n（最大字节数），返回有界内容或打开、读取错误。
// 调用者负责检查路径归属，工作树文件预览须使用绑定目录的文件句柄。
func readHead(path string, n int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, int64(n)))
}

// repoPath validates a repository-relative path so it cannot escape the work tree.
func repoPath(dir, p string) (string, error) {
	p = filepath.ToSlash(filepath.Clean(strings.TrimSpace(p)))
	if p == "." || p == "" || strings.HasPrefix(p, "../") || p == ".." || filepath.IsAbs(p) || strings.HasPrefix(p, "-") {
		return "", fmt.Errorf("无效的路径：%q", p)
	}
	return p, nil
}

// ---------------------------------------------------------------- refs

// Ref is a branch or tag.
type Ref struct {
	Name     string    `json:"name"` // short name
	Kind     string    `json:"kind"` // local | remote | tag
	SHA      string    `json:"sha"`
	Upstream string    `json:"upstream,omitempty"`
	Track    string    `json:"track,omitempty"` // e.g. "[ahead 1, behind 2]"
	Current  bool      `json:"current,omitempty"`
	Subject  string    `json:"subject"`
	At       time.Time `json:"at"`
}

func gitRefs(ctx context.Context, dir string) ([]Ref, error) {
	out, err := runGit(ctx, dir, "for-each-ref", "--sort=-committerdate",
		"--format=%(refname)%00%(objectname)%00%(upstream:short)%00%(upstream:track)%00%(HEAD)%00%(contents:subject)%00%(committerdate:unix)%00%(*committerdate:unix)",
		"refs/heads", "refs/remotes", "refs/tags")
	if err != nil {
		return nil, err
	}
	refs := []Ref{}
	for _, ln := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Split(ln, "\x00")
		if len(f) < 8 {
			continue
		}
		r := Ref{SHA: f[1], Upstream: f[2], Track: f[3], Current: f[4] == "*", Subject: f[5]}
		ts := f[6]
		if ts == "" {
			ts = f[7] // annotated tag: date of the tagged commit
		}
		if n, err := strconv.ParseInt(ts, 10, 64); err == nil {
			r.At = time.Unix(n, 0).UTC()
		}
		switch {
		case strings.HasPrefix(f[0], "refs/heads/"):
			r.Kind, r.Name = "local", strings.TrimPrefix(f[0], "refs/heads/")
		case strings.HasPrefix(f[0], "refs/remotes/"):
			r.Kind, r.Name = "remote", strings.TrimPrefix(f[0], "refs/remotes/")
			if strings.HasSuffix(r.Name, "/HEAD") {
				continue
			}
		default:
			r.Kind, r.Name = "tag", strings.TrimPrefix(f[0], "refs/tags/")
		}
		refs = append(refs, r)
	}
	return refs, nil
}

// ---------------------------------------------------------------- repo info

// RepoInfo is what import / refresh learn about a repository.
type RepoInfo struct {
	Root          string `json:"root"`
	Remote        string `json:"remote"`      // URL of the chosen remote (after insteadOf rewrites)
	RemoteName    string `json:"remote_name"` // e.g. origin
	GithubRepo    string `json:"github_repo"` // owner/name when the remote is on GitHub
	DefaultBranch string `json:"default_branch"`
}

// gitRepoInfo 在 ctx（context.Context）控制下读取 dir（string，本机工作区）的仓库信息。
// 返回 *RepoInfo，根目录无法读取时返回 error。优先 GitHub，其次按上游、origin、其他远端选择。
// 地址替换可能注入认证信息，必须先净化再推导仓库标识，避免污染另一个可同步字段。
func gitRepoInfo(ctx context.Context, dir string) (*RepoInfo, error) {
	out, err := runGit(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	info := &RepoInfo{Root: strings.TrimSpace(string(out))}
	var order []string
	if u, err := runGit(ctx, dir, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}"); err == nil {
		if r, _, ok := strings.Cut(strings.TrimSpace(string(u)), "/"); ok {
			order = append(order, r)
		}
	}
	order = append(order, "origin")
	if out, err := runGit(ctx, dir, "remote"); err == nil {
		order = append(order, strings.Fields(string(out))...)
	}
	seen := map[string]bool{}
	for _, name := range order {
		if seen[name] {
			continue
		}
		seen[name] = true
		u, err := runGit(ctx, dir, "remote", "get-url", name) // applies url.<base>.insteadOf
		if err != nil {
			continue
		}
		url := repository.PortableRemote(string(u))
		gh := repository.GitHubSlug(resolveGitHubRepo(ctx, url))
		if info.RemoteName == "" || (info.GithubRepo == "" && gh != "") {
			info.Remote, info.RemoteName, info.GithubRepo = url, name, gh
		}
		if gh != "" {
			break
		}
	}
	if info.RemoteName != "" {
		if h, err := runGit(ctx, dir, "symbolic-ref", "--short", "refs/remotes/"+info.RemoteName+"/HEAD"); err == nil {
			info.DefaultBranch = strings.TrimPrefix(strings.TrimSpace(string(h)), info.RemoteName+"/")
		}
	}
	if info.DefaultBranch == "" {
		if h, err := runGit(ctx, dir, "symbolic-ref", "--short", "HEAD"); err == nil {
			info.DefaultBranch = strings.TrimSpace(string(h))
		}
	}
	return info, nil
}

// splitRemoteURL returns host and path of https / ssh / scp-like (user@host:path) remote URLs.
func splitRemoteURL(u string) (host, path string, ssh bool) {
	u = strings.TrimSpace(u)
	if i := strings.Index(u, "://"); i > 0 {
		scheme, rest := u[:i], u[i+3:]
		hostport, p, _ := strings.Cut(rest, "/")
		if at := strings.LastIndex(hostport, "@"); at >= 0 {
			hostport = hostport[at+1:]
		}
		host = hostport
		if h, _, ok := strings.Cut(hostport, ":"); ok {
			host = h
		}
		return strings.ToLower(host), p, scheme == "ssh" || scheme == "git+ssh"
	}
	// scp-like: [user@]host:path (no slash before the colon)
	if c := strings.Index(u, ":"); c > 0 && !strings.Contains(u[:c], "/") {
		hostpart := u[:c]
		if at := strings.LastIndex(hostpart, "@"); at >= 0 {
			hostpart = hostpart[at+1:]
		}
		return strings.ToLower(hostpart), u[c+1:], true
	}
	return "", "", false
}

func ownerRepo(path string) string {
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	parts := strings.Split(path, "/")
	if len(parts) == 2 && parts[0] != "" && parts[1] != "" {
		return parts[0] + "/" + parts[1]
	}
	return ""
}

// githubRepoFromURL extracts owner/name from a github.com remote URL.
func githubRepoFromURL(u string) string {
	host, path, _ := splitRemoteURL(u)
	if host != "github.com" && host != "www.github.com" && host != "ssh.github.com" {
		return ""
	}
	return ownerRepo(path)
}

// sshHostname resolves an ssh config alias (Host github-work → HostName github.com) without
// connecting; replaceable in tests.
var sshHostname = func(ctx context.Context, alias string) string {
	if _, err := lookPath("ssh"); err != nil || strings.HasPrefix(alias, "-") {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ssh", "-G", alias).Output()
	if err != nil {
		return ""
	}
	for _, ln := range strings.Split(string(out), "\n") {
		if v, ok := strings.CutPrefix(ln, "hostname "); ok {
			return strings.ToLower(strings.TrimSpace(v))
		}
	}
	return ""
}

// resolveGitHubRepo is githubRepoFromURL plus ssh host aliases.
func resolveGitHubRepo(ctx context.Context, u string) string {
	if r := githubRepoFromURL(u); r != "" {
		return r
	}
	host, path, ssh := splitRemoteURL(u)
	if !ssh || host == "" {
		return ""
	}
	switch sshHostname(ctx, host) {
	case "github.com", "ssh.github.com":
		return ownerRepo(path)
	}
	return ""
}

// ---------------------------------------------------------------- remote operations

// gitRemoteOp runs fetch, pull (fast-forward only) or push (current branch to its upstream).
func gitRemoteOp(ctx context.Context, dir, op string) (string, error) {
	return gitRemoteOpWithExec(ctx, dir, op, nil)
}

// gitRemoteOpWithExec 在 ctx（context.Context）约束下对 dir（string，工作区）执行 op（string，远端操作）。
// execCfg（*gitExecConfig）可选，提供认证及代理。返回清理后的输出 string 与校验、超时或 Git 执行错误。
// 远端写入不自动重试，超时后需由用户核实远端状态，避免重复推送。
func gitRemoteOpWithExec(ctx context.Context, dir, op string, execCfg *gitExecConfig) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, remoteTimeout)
	defer cancel()
	var args []string
	switch op {
	case "fetch":
		args = []string{"fetch", "--all", "--prune"}
	case "pull":
		args = []string{"pull", "--ff-only"}
	case "push":
		st, err := gitStatus(ctx, dir)
		if err != nil {
			return "", err
		}
		if st.Detached || st.Branch == "" {
			return "", errors.New("当前不在分支上，无法推送")
		}
		if st.Upstream == "" {
			return "", fmt.Errorf("分支 %s 没有设置上游分支，请先在终端执行 git push -u", st.Branch)
		}
		// Never force: plain push of the current branch to its configured upstream.
		args = []string{"push"}
	default:
		return "", fmt.Errorf("不支持的操作：%s", op)
	}
	return runRemoteArgs(ctx, dir, op, execCfg, args)
}

// runRemoteArgs 以 ctx（限时上下文）、dir（工作树）、op（错误标签）、execCfg（认证环境）及 args（服务端核实的固定参数）执行 Git。
// 返回清理后的输出及超时或执行错误。单仓与批次共用凭据清理，批次只抓取已经确认的上游。
func runRemoteArgs(ctx context.Context, dir, op string, execCfg *gitExecConfig, args []string) (string, error) {
	fullArgs := []string{}
	if execCfg != nil && len(execCfg.globalFlags) > 0 {
		fullArgs = append(fullArgs, execCfg.globalFlags...)
	}
	fullArgs = append(fullArgs, "-C", dir)
	fullArgs = append(fullArgs, args...)
	cmd := exec.CommandContext(ctx, "git", fullArgs...)
	if execCfg != nil && len(execCfg.env) > 0 {
		cmd.Env = execCfg.env
	} else {
		cmd.Env = gitEnv()
	}
	out, err := cmd.CombinedOutput()
	text := gitDiagnostic(strings.TrimSpace(string(out)))
	if execCfg != nil {
		for _, sec := range execCfg.secrets {
			if sec != "" {
				text = strings.ReplaceAll(text, sec, "***")
			}
		}
	}
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			// 子命令的独立超时不一定取消外层请求，保留原因让批量回执禁止重试未知结果。
			return text, fmt.Errorf("git %s 超时：%w", op, ctx.Err())
		}
		if text == "" {
			text = err.Error()
		}
		return text, errors.New(lastLines(text, 6))
	}
	return text, nil
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
