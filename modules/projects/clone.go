// 项目模块的仓库克隆及远端引用导入。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/tp-life/workbench/events"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"dashbord/modules/projects/domain/repository"
)

const (
	maxCloneOutput = 1 << 20 // 1 MiB tail buffer per clone task
	keptCloneTasks = 40      // finished clone tasks kept in memory
	cloneTimeout   = 20 * time.Minute
)

// CloneTaskInfo describes the public status of a background git clone task.
type CloneTaskInfo struct {
	ID           string     `json:"id"`
	ProjectID    string     `json:"project_id,omitempty"`
	Name         string     `json:"name"`
	RepoURL      string     `json:"repo_url"`
	TargetDir    string     `json:"target_dir"`
	Branch       string     `json:"branch,omitempty"`
	Depth        int        `json:"depth,omitempty"`
	GitAccountID string     `json:"git_account_id,omitempty"`
	ViaProxy     bool       `json:"via_proxy,omitempty"`
	Status       string     `json:"status"` // running | success | error | cancelled
	Error        string     `json:"error,omitempty"`
	StartedAt    time.Time  `json:"started_at"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
}

type cloneStreamMsg struct {
	Chunk string         `json:"chunk,omitempty"`
	Next  int64          `json:"next,omitempty"`
	Task  *CloneTaskInfo `json:"task,omitempty"`
	Done  bool           `json:"done,omitempty"`
}

// CloneTask tracks one background git clone operation with its ring output buffer and live SSE subscribers.
type CloneTask struct {
	CloneTaskInfo

	mu      sync.Mutex
	buf     []byte
	start   int64
	stopped bool
	cancel  context.CancelFunc
	done    chan struct{}
	subs    map[chan cloneStreamMsg]struct{}
	secrets []string
}

func (t *CloneTask) redact(s string) string {
	for _, sec := range t.secrets {
		if sec != "" {
			s = strings.ReplaceAll(s, sec, "***")
		}
	}
	return s
}

func (t *CloneTask) Write(p []byte) (int, error) {
	cleaned := t.redact(string(p))
	b := []byte(cleaned)
	t.mu.Lock()
	t.buf = append(t.buf, b...)
	if over := len(t.buf) - maxCloneOutput; over > 0 {
		t.buf = append([]byte(nil), t.buf[over:]...)
		t.start += int64(over)
	}
	next := t.start + int64(len(t.buf))
	for ch := range t.subs {
		select {
		case ch <- cloneStreamMsg{Chunk: cleaned, Next: next}:
		default:
		}
	}
	t.mu.Unlock()
	return len(p), nil
}

func (t *CloneTask) output(since int64) (string, int64, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	end := t.start + int64(len(t.buf))
	trunc := false
	if since < t.start {
		since, trunc = t.start, t.start > 0
	}
	if since > end {
		since = end
	}
	return string(t.buf[since-t.start:]), end, trunc
}

func (t *CloneTask) snapshot() CloneTaskInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.CloneTaskInfo
}

func (t *CloneTask) subscribe() (string, int64, CloneTaskInfo, chan cloneStreamMsg, func()) {
	ch := make(chan cloneStreamMsg, 64)
	t.mu.Lock()
	initial := string(t.buf)
	next := t.start + int64(len(t.buf))
	info := t.CloneTaskInfo
	if info.Status == "running" {
		if t.subs == nil {
			t.subs = map[chan cloneStreamMsg]struct{}{}
		}
		t.subs[ch] = struct{}{}
	}
	t.mu.Unlock()
	unsub := func() {
		t.mu.Lock()
		delete(t.subs, ch)
		t.mu.Unlock()
	}
	return initial, next, info, ch, unsub
}

func (t *CloneTask) broadcastDone(info CloneTaskInfo) {
	t.mu.Lock()
	for ch := range t.subs {
		select {
		case ch <- cloneStreamMsg{Task: &info, Done: true}:
		default:
		}
	}
	t.subs = nil
	t.mu.Unlock()
}

type cloneManager struct {
	mu             sync.Mutex
	byID           map[string]*CloneTask
	list           []*CloneTask // newest first
	activeTargets  map[string]bool
	activeProjects map[string]bool
}

func (cm *cloneManager) reserve(targetDir, projectID string) error {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	if cm.activeTargets == nil {
		cm.activeTargets = map[string]bool{}
	}
	if cm.activeProjects == nil {
		cm.activeProjects = map[string]bool{}
	}
	cleanTarget := filepath.Clean(targetDir)
	if cm.activeTargets[cleanTarget] {
		return fmt.Errorf("目标目录正在克隆中：%s", cleanTarget)
	}
	if projectID != "" && cm.activeProjects[projectID] {
		return errors.New("该项目已有正在进行的克隆任务")
	}
	cm.activeTargets[cleanTarget] = true
	if projectID != "" {
		cm.activeProjects[projectID] = true
	}
	return nil
}

func (cm *cloneManager) release(targetDir, projectID string) {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	delete(cm.activeTargets, filepath.Clean(targetDir))
	if projectID != "" {
		delete(cm.activeProjects, projectID)
	}
}

func (cm *cloneManager) add(t *CloneTask) {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	if cm.byID == nil {
		cm.byID = map[string]*CloneTask{}
	}
	cm.byID[t.ID] = t
	cm.list = append([]*CloneTask{t}, cm.list...)
	cm.pruneLocked()
}

func (cm *cloneManager) pruneLocked() {
	kept, finished := cm.list[:0], 0
	for _, t := range cm.list {
		if t.snapshot().Status != "running" {
			if finished++; finished > keptCloneTasks {
				delete(cm.byID, t.ID)
				continue
			}
		}
		kept = append(kept, t)
	}
	cm.list = kept
}

func (cm *cloneManager) get(id string) *CloneTask {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	return cm.byID[id]
}

func (cm *cloneManager) snapshotList() []CloneTaskInfo {
	cm.mu.Lock()
	list := append([]*CloneTask(nil), cm.list...)
	cm.mu.Unlock()
	out := make([]CloneTaskInfo, 0, len(list))
	for _, t := range list {
		out = append(out, t.snapshot())
	}
	return out
}

func (m *Module) stopCloneTask(id string) bool {
	t := m.clones.get(id)
	if t == nil {
		return false
	}
	t.mu.Lock()
	running := t.Status == "running"
	if running {
		t.stopped = true
	}
	t.mu.Unlock()
	if running && t.cancel != nil {
		t.cancel()
	}
	return true
}

func (m *Module) stopAllClones() {
	m.clones.mu.Lock()
	all := append([]*CloneTask(nil), m.clones.list...)
	m.clones.mu.Unlock()
	for _, t := range all {
		m.stopCloneTask(t.ID)
	}
	for _, t := range all {
		if t.done != nil {
			select {
			case <-t.done:
			case <-time.After(6 * time.Second):
			}
		}
	}
}

// ---------------------------------------------------------------- URL & path safety

// validateCloneURL 校验 raw（string，待执行的克隆地址），返回可交给 Git 的地址与 error。
// 无效地址的解析错误可能包含完整输入，故只返回原因。文件协议仅供本机克隆使用。
func validateCloneURL(raw string) (string, error) {
	u := strings.TrimSpace(raw)
	if u == "" {
		return "", errors.New("请填写仓库地址")
	}
	if strings.HasPrefix(u, "-") {
		return "", errors.New("无效的仓库地址：不能以 - 开头")
	}
	if strings.ContainsAny(u, "\r\n\x00 \t") {
		return "", errors.New("仓库地址不能包含空白或控制字符")
	}
	if strings.Contains(u, "::") {
		return "", errors.New("不支持的仓库地址格式（禁止远程 helper 协议）")
	}
	lower := strings.ToLower(u)
	switch {
	case strings.HasPrefix(lower, "https://"),
		strings.HasPrefix(lower, "http://"),
		strings.HasPrefix(lower, "ssh://"),
		strings.HasPrefix(lower, "git://"),
		strings.HasPrefix(lower, "file://"):
		parsed, err := url.Parse(u)
		if err != nil {
			return "", errors.New("仓库地址格式无效")
		}
		if parsed.Scheme != "file" {
			host := parsed.Hostname()
			if host == "" {
				return "", errors.New("仓库地址缺少主机名")
			}
			if strings.HasPrefix(host, "-") {
				return "", errors.New("无效的主机名：不能以 - 开头")
			}
		}
		if _, hasPassword := parsed.User.Password(); hasPassword {
			return "", errors.New("仓库地址不能包含密码，请改用本机凭据")
		}
		if (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.User != nil {
			return "", errors.New("请勿在仓库 URL 中嵌入明文用户名/密码，请选用「Git 平台账号」或本机凭据鉴权")
		}
		return u, nil
	default:
		// Reject unknown URL schemes (e.g. ftp://)
		if strings.Contains(u, "://") {
			return "", errors.New("不支持的仓库地址协议（仅支持 https://、http://、ssh://、git://、file:// 或 git@host:path）")
		}
		// SCP-like SSH syntax: [user@]host:path (colon before any slash)
		if c := strings.Index(u, ":"); c > 0 && !strings.Contains(u[:c], "/") && c+1 < len(u) {
			hostPart := u[:c]
			pathPart := u[c+1:]
			if strings.HasPrefix(pathPart, ":") {
				return "", errors.New("无效的 SSH 仓库路径")
			}
			if at := strings.LastIndex(hostPart, "@"); at >= 0 {
				userPart := hostPart[:at]
				if userPart == "" || strings.HasPrefix(userPart, "-") {
					return "", errors.New("无效的 SSH 用户名")
				}
				hostPart = hostPart[at+1:]
			}
			if hostPart == "" || strings.HasPrefix(hostPart, "-") {
				return "", errors.New("无效的 SSH 主机名")
			}
			return u, nil
		}
		return "", errors.New("不支持的仓库地址格式（支持 https://、http://、ssh://、git@host:owner/repo.git）")
	}
}

func isHTTPGitURL(u string) bool {
	l := strings.ToLower(strings.TrimSpace(u))
	return strings.HasPrefix(l, "https://") || strings.HasPrefix(l, "http://")
}

func isSSHGitURL(u string) bool {
	l := strings.ToLower(strings.TrimSpace(u))
	if strings.HasPrefix(l, "ssh://") || strings.HasPrefix(l, "git+ssh://") {
		return true
	}
	if strings.Contains(u, "://") {
		return false
	}
	c := strings.Index(u, ":")
	return c > 0 && !strings.Contains(u[:c], "/")
}

// repoNameFromURL infers a clean default repository name from a Git URL.
func repoNameFromURL(raw string) string {
	u := strings.TrimSpace(raw)
	u = strings.TrimRight(u, "/")
	if strings.HasPrefix(strings.ToLower(u), "file://") {
		if parsed, err := url.Parse(u); err == nil && parsed.Path != "" {
			u = strings.TrimRight(parsed.Path, "/")
		}
	}
	// Strip query/fragment if present
	if i := strings.IndexAny(u, "?#"); i >= 0 {
		u = u[:i]
	}
	// Find last '/' or ':'
	if i := strings.LastIndexAny(u, "/:"); i >= 0 {
		u = u[i+1:]
	}
	u = strings.TrimSuffix(u, ".git")
	return strings.TrimSpace(u)
}

// sanitizeRepoDirName rejects path traversal or unsafe folder names.
func sanitizeRepoDirName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("项目目录名称不能为空")
	}
	if name == "." || name == ".." || strings.Contains(name, "..") {
		return "", fmt.Errorf("非法的目录名称：%q", name)
	}
	if strings.ContainsAny(name, `/\:`+"\x00\r\n") {
		return "", fmt.Errorf("目录名称不能包含路径分隔符或非法字符：%q", name)
	}
	if strings.HasPrefix(name, "-") {
		return "", fmt.Errorf("目录名称不能以 - 开头：%q", name)
	}
	return name, nil
}

// resolveCloneTarget validates target_root + dirName against path traversal and non-empty directory conflicts.
func resolveCloneTarget(targetRoot, dirName string) (targetDir string, existedEmpty bool, err error) {
	root := expandHome(targetRoot)
	if root == "" {
		return "", false, errors.New("请选择目标父目录")
	}
	fi, err := os.Stat(root)
	if err != nil {
		return "", false, fmt.Errorf("目标父目录不存在：%s", root)
	}
	if !fi.IsDir() {
		return "", false, fmt.Errorf("目标父路径不是目录：%s", root)
	}
	cleanName, err := sanitizeRepoDirName(dirName)
	if err != nil {
		return "", false, err
	}
	target := filepath.Join(root, cleanName)
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || strings.ContainsAny(rel, `/\`) {
		return "", false, fmt.Errorf("目标路径越界：%q", dirName)
	}
	if tfi, statErr := os.Stat(target); statErr == nil {
		if !tfi.IsDir() {
			return "", false, fmt.Errorf("目标路径已存在且不是目录：%s", target)
		}
		entries, readErr := os.ReadDir(target)
		if readErr != nil {
			return "", false, fmt.Errorf("无法读取目标目录：%w", readErr)
		}
		if len(entries) > 0 {
			return "", false, fmt.Errorf("目标目录已存在且非空：%s", target)
		}
		return target, true, nil
	} else if !os.IsNotExist(statErr) {
		return "", false, statErr
	}
	return target, false, nil
}

// ---------------------------------------------------------------- credential & proxy isolation

type gitExecConfig struct {
	env         []string
	globalFlags []string // git -c ... flags placed BEFORE subcommand (never written to .git/config)
	secrets     []string // strings to redact from output
	cleanup     func()
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

func (m *Module) resolveAccountCredentials(ctx context.Context, accountID string) (provider, username, token, sshKeyID string, viaProxy bool, err error) {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return "", "", "", "", false, nil
	}
	if accountID == BuiltinGitHubAccountID {
		tok, _, tokErr := m.gh.auth.token(ctx)
		if tokErr != nil {
			return GitProviderGitHub, "", "", "", false, tokErr
		}
		return GitProviderGitHub, "x-access-token", tok, "", false, nil
	}
	acct, err := m.st.GetGitAccount(accountID)
	if err != nil {
		return "", "", "", "", false, err
	}
	user := acct.Username
	if user == "" {
		switch acct.Provider {
		case GitProviderGitHub:
			user = "x-access-token"
		case GitProviderGitLab:
			user = "oauth2"
		default:
			user = "git"
		}
	}
	return acct.Provider, user, acct.Token, acct.SSHKeyID, acct.ViaProxy, nil
}

func validateProxyAddr(addr string) (string, error) {
	addr = strings.TrimSpace(addr)
	if addr == "" || strings.ContainsAny(addr, " \t\r\n'\"`$;|&<>\\") {
		return "", fmt.Errorf("无效的代理地址：%q", addr)
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host == "" || port == "" {
		return "", fmt.Errorf("无效的代理地址（需要 host:port）：%q", addr)
	}
	return addr, nil
}

func buildSSHProxyOpt(proxyAddr string) (string, error) {
	clean, err := validateProxyAddr(proxyAddr)
	if err != nil {
		return "", err
	}
	if _, err := lookPath("nc"); err == nil {
		return fmt.Sprintf("-o ProxyCommand=%s", shellSingleQuote("nc -X 5 -x "+clean+" %h %p")), nil
	}
	if _, err := lookPath("connect"); err == nil {
		return fmt.Sprintf("-o ProxyCommand=%s", shellSingleQuote("connect -S "+clean+" %h %p")), nil
	}
	if _, err := lookPath("ncat"); err == nil {
		return fmt.Sprintf("-o ProxyCommand=%s", shellSingleQuote("ncat --proxy "+clean+" --proxy-type socks5 %h %p")), nil
	}
	return "", errors.New("通过代理执行 SSH 克隆需要本机安装 nc / connect / ncat")
}

// prepareGitExec builds isolated env vars and transient -c flags for git clone/fetch/pull/push.
// Tokens are passed ONLY via env vars to an ephemeral GIT_ASKPASS script (never written to disk
// or .git/config); managed SSH keys are written to a 0600 temp file and zeroed + removed on cleanup.
func (m *Module) prepareGitExec(ctx context.Context, repoURL, accountID, sshKeyID string, viaProxy bool) (*gitExecConfig, error) {
	cfg := &gitExecConfig{
		env:         gitEnv(),
		globalFlags: []string{"-c", "protocol.ext.allow=never"},
		cleanup:     func() {},
	}
	var tmpDir string
	var keyFilePath string
	ensureTmpDir := func() (string, error) {
		if tmpDir != "" {
			return tmpDir, nil
		}
		d, err := os.MkdirTemp("", "dashbord-gitauth-*")
		if err != nil {
			return "", err
		}
		_ = os.Chmod(d, 0o700)
		tmpDir = d
		return tmpDir, nil
	}
	cleanup := func() {
		if keyFilePath != "" {
			if fi, err := os.Stat(keyFilePath); err == nil && fi.Size() > 0 && fi.Size() < 1<<20 {
				zeros := make([]byte, fi.Size())
				_ = os.WriteFile(keyFilePath, zeros, 0o600)
			}
		}
		if tmpDir != "" {
			_ = os.RemoveAll(tmpDir)
		}
	}
	ok := false
	defer func() {
		if !ok {
			cleanup()
		}
	}()

	var acctUser, acctToken, acctSSHKeyID string
	if accountID != "" {
		_, u, tok, sk, _, err := m.resolveAccountCredentials(ctx, accountID)
		if err != nil {
			return nil, fmt.Errorf("读取平台账号凭据失败：%w", err)
		}
		acctUser, acctToken, acctSSHKeyID = u, tok, sk
	}

	// HTTPS token via ephemeral GIT_ASKPASS (reads credentials strictly from process env)
	if isHTTPGitURL(repoURL) && acctToken != "" {
		dir, err := ensureTmpDir()
		if err != nil {
			return nil, err
		}
		scriptPath := filepath.Join(dir, "askpass.sh")
		script := "#!/bin/sh\ncase \"$1\" in\n  *Username*|*username*) printf '%s\\n' \"$DASHBORD_GIT_USER\" ;;\n  *) printf '%s\\n' \"$DASHBORD_GIT_TOKEN\" ;;\nesac\n"
		if err := os.WriteFile(scriptPath, []byte(script), 0o700); err != nil {
			return nil, err
		}
		cfg.globalFlags = append(cfg.globalFlags, "-c", "credential.helper=")
		cfg.env = setEnvVar(cfg.env, "GIT_ASKPASS", scriptPath)
		cfg.env = setEnvVar(cfg.env, "GCM_INTERACTIVE", "never")
		cfg.env = setEnvVar(cfg.env, "DASHBORD_GIT_USER", acctUser)
		cfg.env = setEnvVar(cfg.env, "DASHBORD_GIT_TOKEN", acctToken)
		cfg.secrets = append(cfg.secrets, acctToken)
		if esc := url.QueryEscape(acctToken); esc != "" && esc != acctToken {
			cfg.secrets = append(cfg.secrets, esc)
		}
	}

	// Proxy resolution
	var proxyAddr string
	if viaProxy {
		if m.ProxyResolver == nil {
			return nil, errors.New("未配置本机代理（proxyd）")
		}
		addr, err := m.ProxyResolver(ctx)
		if err != nil {
			return nil, fmt.Errorf("无法获取本机代理地址：%w", err)
		}
		validAddr, err := validateProxyAddr(addr)
		if err != nil {
			return nil, err
		}
		proxyAddr = validAddr
		if isHTTPGitURL(repoURL) {
			cfg.globalFlags = append(cfg.globalFlags,
				"-c", "http.proxy=http://"+proxyAddr,
				"-c", "https.proxy=http://"+proxyAddr,
			)
		}
	}

	// SSH managed key and/or SSH proxy
	effSSHKeyID := strings.TrimSpace(sshKeyID)
	if effSSHKeyID == "" && isSSHGitURL(repoURL) {
		effSSHKeyID = acctSSHKeyID
	}
	if isSSHGitURL(repoURL) && (effSSHKeyID != "" || proxyAddr != "") {
		sshArgs := []string{"ssh", "-o", "StrictHostKeyChecking=accept-new"}
		useBatchMode := true
		if effSSHKeyID != "" {
			key, err := m.st.GetSSHKey(effSSHKeyID)
			if err != nil {
				return nil, fmt.Errorf("读取托管 SSH 密钥失败：%w", err)
			}
			if strings.TrimSpace(key.PrivateKey) == "" {
				return nil, errors.New("托管 SSH 密钥缺少私钥内容")
			}
			dir, err := ensureTmpDir()
			if err != nil {
				return nil, err
			}
			keyFilePath = filepath.Join(dir, "id_key")
			pem := strings.TrimSpace(key.PrivateKey) + "\n"
			if err := os.WriteFile(keyFilePath, []byte(pem), 0o600); err != nil {
				return nil, err
			}
			sshArgs = append(sshArgs, "-i", shellSingleQuote(keyFilePath), "-o", "IdentitiesOnly=yes")
			if key.Passphrase != "" {
				useBatchMode = false
				passScript := filepath.Join(dir, "ssh-askpass.sh")
				if err := os.WriteFile(passScript, []byte("#!/bin/sh\nprintf '%s\\n' \"$DASHBORD_SSH_PASSPHRASE\"\n"), 0o700); err != nil {
					return nil, err
				}
				cfg.env = setEnvVar(cfg.env, "SSH_ASKPASS", passScript)
				cfg.env = setEnvVar(cfg.env, "SSH_ASKPASS_REQUIRE", "force")
				cfg.env = setEnvVar(cfg.env, "DISPLAY", "dashbord:0")
				cfg.env = setEnvVar(cfg.env, "DASHBORD_SSH_PASSPHRASE", key.Passphrase)
				cfg.secrets = append(cfg.secrets, key.Passphrase)
			}
		}
		if useBatchMode {
			sshArgs = append(sshArgs, "-o", "BatchMode=yes")
		}
		if proxyAddr != "" {
			opt, err := buildSSHProxyOpt(proxyAddr)
			if err != nil {
				return nil, err
			}
			sshArgs = append(sshArgs, opt)
		}
		cfg.env = setEnvVar(cfg.env, "GIT_SSH_COMMAND", strings.Join(sshArgs, " "))
	}

	ok = true
	cfg.cleanup = cleanup
	return cfg, nil
}

func setEnvVar(env []string, key, val string) []string {
	prefix := key + "="
	for i, e := range env {
		if strings.HasPrefix(e, prefix) {
			env[i] = prefix + val
			return env
		}
	}
	return append(env, prefix+val)
}

// ---------------------------------------------------------------- clone execution

type cloneStartParams struct {
	ExistingProjectID string    // 非空表示克隆结果将绑定到已存在的项目。
	ExistingVersion   time.Time // 排队前的项目版本，克隆期间改动后需用户重新确认。
	ExistingRemote    string    // 用户选择的传输协议可以不同，但实际仓库必须与原项目一致。
	Name              string
	RepoURL           string
	TargetRoot        string
	DirName           string
	Branch            string
	Depth             int
	GithubRepo        string
	GitAccountID      string
	SSHKeyID          string
	ViaProxy          bool
	Description       string
}

// startCloneTask 在 ctx（context.Context）下按 p（cloneStartParams）启动克隆。
// 返回 *CloneTask，地址、权限、目录冲突或进程启动失败时返回 error。相同目录只允许一个任务。
func (m *Module) startCloneTask(ctx context.Context, p cloneStartParams) (*CloneTask, error) {
	cleanURL, err := validateCloneURL(p.RepoURL)
	if err != nil {
		return nil, err
	}
	// Git 可能把带签名的输入原样写入错误输出或 .git/config，执行前拒绝，避免悄悄改变请求目标。
	if strings.ContainsAny(cleanURL, "?#") {
		return nil, errors.New("请移除仓库地址中的查询参数和片段，改用 Git 平台账号鉴权")
	}
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name = repoNameFromURL(cleanURL)
	}
	dirName := strings.TrimSpace(p.DirName)
	if dirName == "" {
		dirName = name
	}
	targetDir, existedEmpty, err := resolveCloneTarget(p.TargetRoot, dirName)
	if err != nil {
		return nil, err
	}
	branch := strings.TrimSpace(p.Branch)
	if branch != "" {
		if err := validRef(branch); err != nil {
			return nil, err
		}
	}
	if p.Depth < 0 {
		p.Depth = 0
	}

	// Pre-validate auth / proxy before spawning the goroutine so errors return immediately.
	execCfg, err := m.prepareGitExec(ctx, cleanURL, p.GitAccountID, p.SSHKeyID, p.ViaProxy)
	if err != nil {
		return nil, err
	}
	// 绑定已有项目时在回收提交锁内复核归属，登记成功后由克隆管理器记录占用，网络操作不持锁。
	m.opMu.Lock()
	var reserveErr error
	if p.ExistingProjectID != "" && !m.st.projectVisible(p.ExistingProjectID) {
		reserveErr = errBatchChanged
	} else {
		reserveErr = m.clones.reserve(targetDir, p.ExistingProjectID)
	}
	m.opMu.Unlock()
	if err := reserveErr; err != nil {
		execCfg.cleanup()
		return nil, err
	}

	cloneCtx, cancel := context.WithTimeout(context.Background(), cloneTimeout)
	task := &CloneTask{
		CloneTaskInfo: CloneTaskInfo{
			ID:           uuid.NewString(),
			ProjectID:    p.ExistingProjectID,
			Name:         name,
			RepoURL:      repository.PortableRemote(cleanURL),
			TargetDir:    targetDir,
			Branch:       branch,
			Depth:        p.Depth,
			GitAccountID: p.GitAccountID,
			ViaProxy:     p.ViaProxy,
			Status:       "running",
			StartedAt:    time.Now().UTC(),
		},
		cancel:  cancel,
		done:    make(chan struct{}),
		secrets: execCfg.secrets,
	}
	m.clones.add(task)

	evTask := events.Task{
		ID:        task.ID,
		Kind:      "clone",
		Module:    "projects",
		Title:     "克隆 " + name,
		Status:    "running",
		Link:      &events.Link{Module: "projects", Tab: p.ExistingProjectID},
		StartedAt: task.StartedAt,
	}
	m.publish(events.TaskEvent(evTask, true))

	args := append([]string{}, execCfg.globalFlags...)
	args = append(args, "clone", "--progress")
	if branch != "" {
		args = append(args, "--branch", branch)
	}
	if p.Depth > 0 {
		args = append(args, "--depth", fmt.Sprint(p.Depth))
	}
	args = append(args, "--", cleanURL, targetDir)

	cmd := exec.Command("git", args...)
	cmd.Env = execCfg.env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	diagnostics := &cloneDiagnostics{task: task}
	cmd.Stdout = diagnostics
	cmd.Stderr = diagnostics

	fmt.Fprintf(task, "$ git clone --progress %s %s\n", repository.PortableRemote(cleanURL), targetDir)
	if err := cmd.Start(); err != nil {
		m.clones.release(targetDir, p.ExistingProjectID)
		execCfg.cleanup()
		cancel()
		fin := time.Now().UTC()
		task.mu.Lock()
		task.Status = "error"
		task.Error = err.Error()
		task.FinishedAt = &fin
		info := task.CloneTaskInfo
		task.mu.Unlock()
		close(task.done)
		task.broadcastDone(info)
		evTask.Status, evTask.Message, evTask.FinishedAt = "error", err.Error(), &fin
		m.publish(events.TaskEvent(evTask, false))
		return nil, err
	}

	// Cancel watcher: SIGTERM -> SIGKILL the whole process group.
	go func() {
		select {
		case <-cloneCtx.Done():
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
			select {
			case <-task.done:
			case <-time.After(4 * time.Second):
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
		case <-task.done:
		}
	}()

	// Completion watcher
	go func() {
		defer m.clones.release(targetDir, p.ExistingProjectID)
		defer execCfg.cleanup()
		defer cancel()

		waitErr := cmd.Wait()
		diagnostics.flush()
		task.mu.Lock()
		stopped := task.stopped
		task.mu.Unlock()

		var finalStatus, finalErr, projID string
		if stopped {
			finalStatus = "cancelled"
			finalErr = "已取消克隆"
			if !existedEmpty {
				_ = os.RemoveAll(targetDir)
			}
		} else if waitErr != nil {
			finalStatus = "error"
			outText, _, _ := task.output(0)
			if cloneCtx.Err() == context.DeadlineExceeded {
				finalErr = "克隆超时"
			} else if msg := lastLines(outText, 3); msg != "" {
				finalErr = msg
			} else {
				finalErr = waitErr.Error()
			}
			if !existedEmpty {
				_ = os.RemoveAll(targetDir)
			}
		} else {
			// Clone succeeded: register or bind project in
			proj, regErr := m.finalizeClonedProject(context.Background(), p, targetDir)
			if regErr != nil {
				finalStatus = "error"
				finalErr = "克隆完成但纳管失败：" + regErr.Error()
			} else {
				finalStatus = "success"
				projID = proj.ID
				fmt.Fprintf(task, "\n[克隆完成，已纳管项目 %s]\n", proj.Name)
			}
		}

		fin := time.Now().UTC()
		task.mu.Lock()
		task.Status = finalStatus
		task.Error = finalErr
		if projID != "" {
			task.ProjectID = projID
		}
		task.FinishedAt = &fin
		info := task.CloneTaskInfo
		task.mu.Unlock()

		close(task.done)
		task.broadcastDone(info)

		evTask.Status = finalStatus
		evTask.Message = finalErr
		evTask.FinishedAt = &fin
		if projID != "" {
			evTask.Link = &events.Link{Module: "projects", Tab: projID}
		}
		m.publish(events.TaskEvent(evTask, false))

		m.clones.mu.Lock()
		m.clones.pruneLocked()
		m.clones.mu.Unlock()
	}()

	return task, nil
}

// finalizeClonedProject 按 ctx（context.Context）、p（cloneStartParams）和 targetDir（string，本地路径）登记项目。
// 返回 *Project，绑定或持久化出错时返回 error。克隆过程不占用数据库事务，登记时重新读取实际远端。
func (m *Module) finalizeClonedProject(ctx context.Context, p cloneStartParams, targetDir string) (*Project, error) {
	info, _ := gitRepoInfo(ctx, targetDir)
	repoRemote := repository.PortableRemote(p.RepoURL)
	ghRepo := repository.GitHubSlug(p.GithubRepo)
	defBranch := strings.TrimSpace(p.Branch)
	if info != nil {
		if info.Remote != "" {
			repoRemote = info.Remote
		}
		if info.GithubRepo != "" && ghRepo == "" {
			ghRepo = info.GithubRepo
		}
		if info.DefaultBranch != "" && defBranch == "" {
			defBranch = info.DefaultBranch
		}
	}
	if ghRepo == "" {
		ghRepo = resolveGitHubRepo(ctx, repoRemote)
	}

	var svcType, buildCmd string
	if m.Detect != nil {
		svcType, buildCmd = m.Detect(targetDir)
	}

	if p.ExistingProjectID != "" {
		// 此处只信任实际检出的仓库标识，不用表单中的旧平台标识为新的远端背书。
		var resolved string
		if info != nil {
			resolved = info.GithubRepo
		}
		if err := repository.CheckCheckout(p.ExistingRemote, p.GithubRepo, repoRemote, resolved); err != nil {
			return nil, err
		}
		proj, err := m.st.bindProjectLocal(p.ExistingProjectID, targetDir, svcType, buildCmd, p.ExistingVersion)
		if err != nil {
			return nil, err
		}
		meta := ProjectMeta{RepoRemote: &repoRemote}
		if ghRepo != "" {
			meta.GithubRepo = &ghRepo
		}
		if defBranch != "" {
			meta.DefaultBranch = &defBranch
		}
		if p.GitAccountID != "" {
			meta.GitAccountID = &p.GitAccountID
		}
		if updated, err := m.st.UpdateProjectMeta(proj.ID, meta); err == nil {
			proj = updated
		}
		m.Refresh(ctx, proj)
		m.changed("克隆了项目 " + proj.Name)
		return proj, nil
	}

	// Create new project
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name = baseName(targetDir)
	}
	slug, err := m.st.UniqueProjectSlug("", name)
	if err != nil {
		return nil, err
	}
	newProj := Project{
		Name:         name,
		Slug:         slug,
		LocalDir:     targetDir,
		Kind:         ProjectKindCode,
		ServiceType:  "script",
		Description:  strings.TrimSpace(p.Description),
		GitAccountID: p.GitAccountID,
	}
	if svcType != "" {
		newProj.ServiceType = svcType
	}
	if buildCmd != "" {
		newProj.BuildCommand = buildCmd
	}
	created, err := m.st.CreateProject(newProj)
	if err != nil {
		return nil, err
	}
	meta := ProjectMeta{
		RepoRemote:    &repoRemote,
		GithubRepo:    &ghRepo,
		DefaultBranch: &defBranch,
		GitAccountID:  &p.GitAccountID,
	}
	if updated, err := m.st.UpdateProjectMeta(created.ID, meta); err == nil {
		created = updated
	}
	m.Refresh(ctx, created)
	m.changed("克隆并导入了项目 " + created.Name)
	return created, nil
}

// ---------------------------------------------------------------- HTTP endpoints

func (m *Module) mountRemoteImport(r chi.Router) {
	r.Post("/projects-hub/remote/import", m.handleRemoteImport)
	r.Get("/projects-hub/clone-tasks", m.handleListCloneTasks)
	r.Get("/projects-hub/clone-tasks/{tid}", m.handleGetCloneTask)
	r.Get("/projects-hub/clone-tasks/{tid}/stream", m.handleStreamCloneTask)
	r.Post("/projects-hub/clone-tasks/{tid}/cancel", m.handleCancelCloneTask)
	r.Post("/projects-hub/{id}/clone", m.handleCloneExisting)
	r.Post("/projects-hub/{id}/bind-local", m.handleBindLocal)
	r.Post("/projects-hub/{id}/bind-remote", m.handleBindRemote)
}

type remoteImportItem struct {
	Name          string `json:"name"`
	RepoURL       string `json:"repo_url"`
	DefaultBranch string `json:"default_branch"`
	GithubRepo    string `json:"github_repo"`
	GitAccountID  string `json:"git_account_id"`
	Description   string `json:"description"`
}

type remoteImportRequest struct {
	Items      []remoteImportItem `json:"items"`
	Mode       string             `json:"mode"` // clone (default) | reference
	TargetRoot string             `json:"target_root"`
	Protocol   string             `json:"protocol"` // https | ssh (informational; item.repo_url already picked)
	SSHKeyID   string             `json:"ssh_key_id"`
	ViaProxy   bool               `json:"via_proxy"`
	Depth      int                `json:"depth"`
}

type remoteImportRefResult struct {
	RepoURL string   `json:"repo_url"`
	Project *Project `json:"project,omitempty"`
	Existed bool     `json:"existed,omitempty"`
	Error   string   `json:"error,omitempty"`
}

type remoteImportCloneError struct {
	Name    string `json:"name"`
	RepoURL string `json:"repo_url"`
	Error   string `json:"error"`
}

// handleRemoteImport 从 r（*http.Request）读取导入列表，向 w（http.ResponseWriter）写入逐项结果。
// 无返回值，请求错误或单项克隆失败分别通过 HTTP 状态及脱敏结果报告。
func (m *Module) handleRemoteImport(w http.ResponseWriter, r *http.Request) {
	var in remoteImportRequest
	if !decode(w, r, &in) {
		return
	}
	if len(in.Items) == 0 {
		writeErr(w, http.StatusBadRequest, errors.New("请至少提供一个要导入的仓库"))
		return
	}
	mode := strings.ToLower(strings.TrimSpace(in.Mode))
	if mode == "" {
		mode = "clone"
	}
	if mode != "clone" && mode != "reference" {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("不支持的导入模式：%s", mode))
		return
	}

	if mode == "reference" {
		existing, _ := m.st.ListProjects()
		results := make([]remoteImportRefResult, 0, len(in.Items))
		added := 0
		for _, item := range in.Items {
			res := m.importReferenceOne(r.Context(), item, existing)
			if res.Project != nil && !res.Existed {
				existing = append(existing, *res.Project)
				added++
			}
			results = append(results, res)
		}
		if added > 0 {
			m.changed("登记了远程引用项目")
		}
		writeJSON(w, http.StatusOK, map[string]any{"mode": "reference", "results": results})
		return
	}

	// Clone mode
	if strings.TrimSpace(in.TargetRoot) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("请选择克隆目标父目录"))
		return
	}
	tasks := make([]CloneTaskInfo, 0, len(in.Items))
	errs := make([]remoteImportCloneError, 0)
	for _, item := range in.Items {
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = repoNameFromURL(item.RepoURL)
		}
		task, err := m.startCloneTask(r.Context(), cloneStartParams{
			Name:         name,
			RepoURL:      item.RepoURL,
			TargetRoot:   in.TargetRoot,
			DirName:      name,
			Branch:       item.DefaultBranch,
			Depth:        in.Depth,
			GithubRepo:   item.GithubRepo,
			GitAccountID: item.GitAccountID,
			SSHKeyID:     in.SSHKeyID,
			ViaProxy:     in.ViaProxy,
			Description:  item.Description,
		})
		if err != nil {
			errs = append(errs, remoteImportCloneError{Name: name, RepoURL: repository.PortableRemote(item.RepoURL), Error: err.Error()})
			continue
		}
		tasks = append(tasks, task.snapshot())
	}
	if len(tasks) == 0 && len(errs) > 0 {
		writeErr(w, http.StatusBadRequest, errors.New(errs[0].Error))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"mode": "clone", "tasks": tasks, "errors": errs})
}

// importReferenceOne 在 ctx（context.Context）中按 item（remoteImportItem）及 existing（[]Project）匹配项目。
// 返回 remoteImportRefResult，校验或写入失败由 Error 字段报告。文件路径不能作为跨端引用单独导入。
// 沿用已有独立创建和元数据写入流程，数据库唯一约束裁决并发创建的同名项目。
func (m *Module) importReferenceOne(ctx context.Context, item remoteImportItem, existing []Project) remoteImportRefResult {
	res := remoteImportRefResult{RepoURL: repository.PortableRemote(item.RepoURL)}
	cleanURL, err := validateCloneURL(item.RepoURL)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	cleanURL = repository.PortableRemote(cleanURL)
	if cleanURL == "" {
		res.Error = "无法保存为远端引用，请使用本地导入或克隆"
		return res
	}
	res.RepoURL = cleanURL

	ghRepo := repository.GitHubSlug(item.GithubRepo)
	if ghRepo == "" {
		ghRepo = resolveGitHubRepo(ctx, cleanURL)
	}
	key := normalizeRepoKey(cleanURL)

	for i := range existing {
		p := &existing[i]
		if (key != "" && normalizeRepoKey(p.RepoRemote) == key) ||
			(ghRepo != "" && strings.EqualFold(p.GithubRepo, ghRepo)) {
			res.Project = p
			res.Existed = true
			return res
		}
	}

	name := strings.TrimSpace(item.Name)
	if name == "" {
		name = repoNameFromURL(cleanURL)
	}
	if name == "" {
		name = "remote-repo"
	}
	slug, err := m.st.UniqueProjectSlug("", name)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	created, err := m.st.CreateProject(Project{
		Name:         name,
		Slug:         slug,
		LocalDir:     "",
		Kind:         ProjectKindCode,
		ServiceType:  "script",
		Description:  strings.TrimSpace(item.Description),
		GitAccountID: strings.TrimSpace(item.GitAccountID),
	})
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defBranch := strings.TrimSpace(item.DefaultBranch)
	acctID := strings.TrimSpace(item.GitAccountID)
	updated, err := m.st.UpdateProjectMeta(created.ID, ProjectMeta{
		RepoRemote:    &cleanURL,
		GithubRepo:    &ghRepo,
		DefaultBranch: &defBranch,
		GitAccountID:  &acctID,
	})
	if err != nil {
		res.Error = err.Error()
		return res
	}
	m.Refresh(ctx, updated)
	res.Project = updated
	return res
}

func (m *Module) handleListCloneTasks(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, m.clones.snapshotList())
}

func (m *Module) handleGetCloneTask(w http.ResponseWriter, r *http.Request) {
	t := m.clones.get(chi.URLParam(r, "tid"))
	if t == nil {
		writeErr(w, http.StatusNotFound, errors.New("克隆任务不存在（仅保留在内存中）"))
		return
	}
	var since int64
	if raw := r.URL.Query().Get("since"); raw != "" {
		_, _ = fmt.Sscan(raw, &since)
	}
	out, next, trunc := t.output(since)
	writeJSON(w, http.StatusOK, map[string]any{"task": t.snapshot(), "output": out, "next": next, "truncated": trunc})
}

func (m *Module) handleStreamCloneTask(w http.ResponseWriter, r *http.Request) {
	t := m.clones.get(chi.URLParam(r, "tid"))
	if t == nil {
		writeErr(w, http.StatusNotFound, errors.New("克隆任务不存在"))
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, errors.New("streaming unsupported"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	sendEvent := func(event string, payload any) {
		raw, _ := json.Marshal(payload)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, raw)
		flusher.Flush()
	}

	initial, next, info, ch, unsub := t.subscribe()
	defer unsub()

	sendEvent("init", map[string]any{"task": info, "output": initial, "next": next})
	if info.Status != "running" {
		sendEvent("done", map[string]any{"task": info})
		return
	}

	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-t.done:
			// Drain any buffered log chunks before emitting done so SSE never hangs when ch was full.
			for {
				select {
				case msg := <-ch:
					if msg.Chunk != "" {
						sendEvent("log", map[string]any{"chunk": msg.Chunk, "next": msg.Next})
					}
				default:
					finalInfo := t.snapshot()
					sendEvent("done", map[string]any{"task": &finalInfo})
					return
				}
			}
		case <-ping.C:
			_, _ = io.WriteString(w, ": ping\n\n")
			flusher.Flush()
		case msg := <-ch:
			if msg.Chunk != "" {
				sendEvent("log", map[string]any{"chunk": msg.Chunk, "next": msg.Next})
			}
			if msg.Done {
				sendEvent("done", map[string]any{"task": msg.Task})
				return
			}
		}
	}
}

func (m *Module) handleCancelCloneTask(w http.ResponseWriter, r *http.Request) {
	if !m.stopCloneTask(chi.URLParam(r, "tid")) {
		writeErr(w, http.StatusNotFound, errors.New("克隆任务不存在"))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleCloneExisting 接收 w（http.ResponseWriter）和 r（*http.Request），无返回值。
// 先核对弹窗打开时的版本及仓库再启动克隆，版本变化返回冲突，执行失败由原任务回执报告。
func (m *Module) handleCloneExisting(w http.ResponseWriter, r *http.Request) {
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	var in struct {
		Expected     *time.Time `json:"expected_updated_at"`
		TargetRoot   string     `json:"target_root"`
		DirName      string     `json:"dir_name"`
		RepoURL      string     `json:"repo_url"`
		Branch       string     `json:"branch"`
		Depth        int        `json:"depth"`
		GitAccountID *string    `json:"git_account_id"`
		SSHKeyID     string     `json:"ssh_key_id"`
		ViaProxy     *bool      `json:"via_proxy"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Expected != nil && !in.Expected.Equal(p.UpdatedAt) {
		writeErr(w, http.StatusConflict, repository.ErrBindingChanged)
		return
	}
	repoURL := strings.TrimSpace(in.RepoURL)
	if repoURL == "" {
		repoURL = strings.TrimSpace(p.RepoRemote)
	}
	if repoURL == "" && p.GithubRepo != "" {
		repoURL = "https://github.com/" + p.GithubRepo + ".git"
	}
	if repoURL == "" {
		writeErr(w, http.StatusBadRequest, errors.New("该项目没有设置远端仓库地址"))
		return
	}
	if err := repository.CheckCheckout(p.RepoRemote, p.GithubRepo, repoURL, ""); err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	acctID := p.GitAccountID
	if in.GitAccountID != nil {
		acctID = strings.TrimSpace(*in.GitAccountID)
	}
	viaProxy := false
	if in.ViaProxy != nil {
		viaProxy = *in.ViaProxy
	} else if acctID != "" && acctID != BuiltinGitHubAccountID {
		if a, err := m.st.GetGitAccount(acctID); err == nil {
			viaProxy = a.ViaProxy
		}
	}
	dirName := strings.TrimSpace(in.DirName)
	if dirName == "" {
		dirName = repoNameFromURL(repoURL)
	}
	if dirName == "" {
		dirName = p.Slug
	}
	branch := strings.TrimSpace(in.Branch)
	if branch == "" {
		branch = p.DefaultBranch
	}

	task, err := m.startCloneTask(r.Context(), cloneStartParams{
		ExistingProjectID: p.ID,
		ExistingRemote:    p.RepoRemote,
		ExistingVersion:   p.UpdatedAt,
		Name:              p.Name,
		RepoURL:           repoURL,
		TargetRoot:        in.TargetRoot,
		DirName:           dirName,
		Branch:            branch,
		Depth:             in.Depth,
		GithubRepo:        p.GithubRepo,
		GitAccountID:      acctID,
		SSHKeyID:          in.SSHKeyID,
		ViaProxy:          viaProxy,
		Description:       p.Description,
	})
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, task.snapshot())
}

// handleBindLocal 接收 w（http.ResponseWriter）和 r（*http.Request），无返回值。
// 缺失路径或非仓库返回输入错误，版本与实际远端变化返回冲突。探测目录期间不持有数据库连接。
func (m *Module) handleBindLocal(w http.ResponseWriter, r *http.Request) {
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	var in struct {
		Expected *time.Time `json:"expected_updated_at"`
		LocalDir string     `json:"local_dir"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Expected != nil && !in.Expected.Equal(p.UpdatedAt) {
		writeErr(w, http.StatusConflict, repository.ErrBindingChanged)
		return
	}
	dir := expandHome(in.LocalDir)
	if dir == "" {
		writeErr(w, http.StatusBadRequest, errors.New("请选择本地目录或文件"))
		return
	}
	fi, err := os.Stat(dir)
	if err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("本地路径不存在：%s", dir))
		return
	}
	requireGit := strings.TrimSpace(p.RepoRemote) != "" || strings.TrimSpace(p.GithubRepo) != ""
	if !fi.IsDir() {
		if requireGit {
			writeErr(w, http.StatusBadRequest, errors.New("该远程 Git 仓库只能绑定到本地目录"))
			return
		}
	} else if requireGit {
		// 比较仓库身份时保留用户选择的子目录，单仓库下不同工作目录不自动提升到根目录。
		info, gerr := gitRepoInfo(r.Context(), dir)
		if gerr != nil {
			writeErr(w, http.StatusBadRequest, errors.New("所选目录不是有效的 Git 仓库"))
			return
		}
		if err := repository.CheckCheckout(p.RepoRemote, p.GithubRepo, info.Remote, info.GithubRepo); err != nil {
			writeErr(w, http.StatusConflict, err)
			return
		}
	}

	// 路径占用检查只读取本模块的项目列表，读取失败时不能推断路径可用。
	all, err := m.st.ListProjects()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, errors.New("暂时无法核对路径占用"))
		return
	}
	for _, other := range all {
		if other.ID != p.ID && sameDir(dir, expandHome(other.LocalDir)) {
			writeErr(w, http.StatusConflict, fmt.Errorf("该路径已被项目「%s」纳管", other.Name))
			return
		}
	}

	var svcType, buildCmd string
	if m.DetectPath != nil {
		if d, derr := m.DetectPath(dir); derr == nil {
			svcType, buildCmd = d.ServiceType, d.BuildCommand
		}
	} else if fi.IsDir() && m.Detect != nil {
		svcType, buildCmd = m.Detect(dir)
	}
	updated, err := m.st.bindProjectLocal(p.ID, dir, svcType, buildCmd, p.UpdatedAt)
	if errors.Is(err, repository.ErrBindingChanged) {
		writeErr(w, http.StatusConflict, err)
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if fi.IsDir() {
		m.syncRemote(r.Context(), updated, dir)
	}
	m.Refresh(r.Context(), updated)
	m.changed("绑定了本地路径：" + updated.Name)
	writeJSON(w, http.StatusOK, updated)
}
