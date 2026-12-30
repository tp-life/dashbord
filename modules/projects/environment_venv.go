// 开发环境修复只允许在绑定目录新建不带 pip 的 Python 虚拟环境。批准仅驻留本机内存，离开本进程即失效。
package projects

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"
)

// venvPreview 是用户可核对的实际参数。提交只接收票据，不从浏览器接收可执行文件或工作目录。
type venvPreview struct {
	Token  string   `json:"token"`
	Dir    string   `json:"dir"`
	Python string   `json:"python"`
	Args   []string `json:"args"`
}

// venvApproval 保存目录和解释器的设备身份，配合同路径下清单摘要识别重新绑定、替换或过时预览。
type venvApproval struct {
	root, python  os.FileInfo
	token, digest string
	checking      string
	expires       time.Time
}

// environmentApprovals 每个项目只保留最新一次预览。锁不跨文件访问、子进程和数据库调用持有。
type environmentApprovals struct {
	mu      sync.Mutex
	pending map[string]venvApproval
}

// venvCandidate 接收 p（项目快照）、dir（规范目录）与 root（目录句柄），返回固定操作及其核对信息。
// 没有根清单、解释器来源不明确、目标存在或无法核验时返回空预览，不能因读取失败而覆盖既有目录。
func venvCandidate(p *Project, dir string, root *os.Root) (*venvPreview, venvApproval) {
	var empty venvApproval
	if _, err := root.Lstat(".venv"); !os.IsNotExist(err) {
		return nil, empty
	}
	bound, err := root.Stat(".")
	if err != nil {
		return nil, empty
	}
	path, state := environmentBinary(dir, "python3")
	if state != "ready" {
		return nil, empty
	}
	python, err := os.Stat(path)
	if err != nil {
		return nil, empty
	}
	files := map[string][]byte{}
	for _, name := range []string{"pyproject.toml", "requirements.txt", "Pipfile", ".python-version"} {
		info, err := root.Lstat(name)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, empty
		}
		raw, err := readEnvironmentFile(root, name, info)
		if err != nil {
			return nil, empty
		}
		if name == "pyproject.toml" {
			if _, _, ok := environmentDeclaration("python", raw); !ok {
				return nil, empty
			}
		}
		files[name] = raw
	}
	_, pinOnly := files[".python-version"]
	if len(files) == 0 || len(files) == 1 && pinOnly {
		return nil, empty
	}
	plan := &venvPreview{Dir: dir, Python: path, Args: []string{"-I", "-S", "-B", "-m", "venv", "--without-pip", ".venv"}}
	digest, err := partialDigest(p.ID, p.LocalDir, p.UpdatedAt, plan, files, python.Size(), python.ModTime(), python.Mode())
	if err != nil {
		return nil, empty
	}
	return plan, venvApproval{root: bound, python: python, digest: digest}
}

// beginCheck 接收 id（string，项目标识），返回仅在进程内使用的检查编号，容量不足时返回空串。
// 新检查开始即撤销旧创建票据。检查可能并发且乱序结束，不能让较慢的旧请求覆盖新结果。
func (a *environmentApprovals) beginCheck(id string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pending == nil {
		a.pending = make(map[string]venvApproval)
	}
	now := time.Now()
	for key, item := range a.pending {
		if key == id || !now.Before(item.expires) {
			delete(a.pending, key)
		}
	}
	if len(a.pending) >= 128 {
		return ""
	}
	check := uuid.NewString()
	a.pending[id] = venvApproval{checking: check, expires: now.Add(time.Minute)}
	return check
}

// finishCheck 接收 id、check（string，项目和检查编号）与 approval（venvApproval，核实过的现场或空值）。
// 返回新一次性票据，未取得创建资格或被后来的检查取代时返回空串。延迟清理只能释放自己的检查名额。
func (a *environmentApprovals) finishCheck(id, check string, approval venvApproval) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	item := a.pending[id]
	if check == "" || item.checking != check {
		return ""
	}
	delete(a.pending, id)
	if approval.digest == "" || !time.Now().Before(item.expires) {
		return ""
	}
	approval.token = uuid.NewString()
	approval.expires = time.Now().Add(5 * time.Minute)
	a.pending[id] = approval
	return approval.token
}

// claim 接收 id、token（string，项目及用户批准票据），返回首次领取的现场或空值。
// 先在锁内消费匹配的票据，再去读文件。即使解释器失效、目录被替换后又恢复，也不能重用本次授权。
func (a *environmentApprovals) claim(id, token string) venvApproval {
	a.mu.Lock()
	defer a.mu.Unlock()
	saved := a.pending[id]
	if token == "" || saved.token != token {
		return venvApproval{}
	}
	delete(a.pending, id)
	if !time.Now().Before(saved.expires) {
		return venvApproval{}
	}
	return saved
}

// matches 接收 current（venvApproval，重新读取的现场），返回是否仍为同一目录、解释器和清单。
// 两份空快照不表示核验通过。仅比较已有文件身份，不执行命令，不持有读写锁。
func (a venvApproval) matches(current venvApproval) bool {
	return a.digest != "" && a.digest == current.digest && os.SameFile(a.root, current.root) && os.SameFile(a.python, current.python)
}

// createEnvironmentVenv 接收 ctx（请求时限）、p（项目快照）、dir（绑定路径）和 token（一次确认），返回创建错误。
// 调用方已独占项目操作。仅在本机写入，不持有数据库事务。原子占用新目录后失败保留现场，禁止自动删除或重试。
func (m *Module) createEnvironmentVenv(ctx context.Context, p *Project, dir, token string) error {
	stale := errors.New("预览已过期、目标已存在或环境已变化，请重新检查")
	approved := m.environments.claim(p.ID, token)
	if approved.digest == "" || p.Archived || ctx.Err() != nil {
		return stale
	}
	resolved, err := environmentRoot(dir)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(resolved)
	if err != nil {
		return stale
	}
	defer root.Close()
	plan, current := venvCandidate(p, resolved, root)
	if plan == nil || !approved.matches(current) {
		return stale
	}
	latest, err := m.st.GetProject(p.ID)
	actual, pathErr := os.Stat(dir)
	if err != nil || latest.Archived || !time.Now().Before(approved.expires) || latest.LocalDir != p.LocalDir || !latest.UpdatedAt.Equal(p.UpdatedAt) || pathErr != nil || !os.SameFile(current.root, actual) || ctx.Err() != nil {
		return stale
	}
	if err = root.Mkdir(".venv", 0700); err != nil {
		return errors.New("无法新建 .venv，请检查目录权限和同名文件")
	}
	incomplete := errors.New("创建未完成，已保留 .venv 现场，请检查后手动处理")
	// 目录仅允许当前用户进入。运行时隔离用户包、启动脚本和环境变量，不经 shell，不引导 pip 或安装项目依赖。
	created, err := root.Lstat(".venv")
	if err != nil || !created.IsDir() {
		return incomplete
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, plan.Python, plan.Args...)
	cmd.Dir = resolved
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=/nonexistent", "LC_ALL=C", "PYTHONNOUSERSITE=1"}
	// 原子创建目录后再次检查路径指向。操作系统不能锁住外部程序的重命名，异常只保留现场，绝不递归清理。
	if !venvLocationCurrent(dir, resolved, plan.Python, current, created) {
		return incomplete
	}
	isolateCheckProcess(cmd)
	if err = cmd.Run(); err != nil {
		return incomplete
	}
	after, err := root.Lstat(".venv")
	if err != nil || !os.SameFile(created, after) || !venvLocationCurrent(dir, resolved, plan.Python, current, created) {
		return incomplete
	}
	cfg, err := root.Lstat(filepath.Join(".venv", "pyvenv.cfg"))
	if err != nil || !cfg.Mode().IsRegular() {
		return incomplete
	}
	return nil
}

// venvLocationCurrent 接收 dir、resolved、python（string，绑定路径、进程工作目录和解释器）、approved（venvApproval，已核实现场）和 created（os.FileInfo，新目录）。
// 返回进程将使用的路径是否仍指向批准对象，链接替换、解释器变化及任一读取失败均返回假。
func venvLocationCurrent(dir, resolved, python string, approved venvApproval, created os.FileInfo) bool {
	path, err := environmentRoot(dir)
	if err != nil || path != resolved {
		return false
	}
	root, err := os.Stat(resolved)
	if err != nil || !os.SameFile(root, approved.root) {
		return false
	}
	target, err := os.Lstat(filepath.Join(resolved, ".venv"))
	if err != nil || !target.IsDir() || !os.SameFile(target, created) {
		return false
	}
	program, err := os.Lstat(python)
	return err == nil && os.SameFile(program, approved.python) && program.Size() == approved.python.Size() &&
		program.ModTime().Equal(approved.python.ModTime()) && program.Mode() == approved.python.Mode()
}

// handleEnvironmentVenv 接收 w（响应）与 r（显式创建请求），无返回值。失败回传可操作的提示，不暴露进程输出。
// 与目录解绑、回收共用项目操作锁。浏览器收到结果后重新检查，不推断其他依赖已就绪。
func (m *Module) handleEnvironmentVenv(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	var in struct {
		Token string `json:"token"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Token == "" {
		writeErr(w, 400, errors.New("请先检查并确认创建 .venv"))
		return
	}
	release, ok := m.acquireProjectOp(w, p, "创建 Python 虚拟环境")
	if !ok {
		return
	}
	defer release()
	if err := m.createEnvironmentVenv(r.Context(), p, dir, in.Token); err != nil {
		writeErr(w, 409, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"created": true})
}
