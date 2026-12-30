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
	return plan, venvApproval{root: bound, python: python, digest: digest, expires: time.Now().Add(5 * time.Minute)}
}

// previewVenv 接收 p（项目）、dir（真实路径）和 root（本机句柄），返回五分钟内可确认的预览，无法安全创建时省略。
// 过期项按需清理，控制并发预览的内存使用。新预览使本项目先前的批准失效。
func (m *Module) previewVenv(p *Project, dir string, root *os.Root) *venvPreview {
	plan, approval := venvCandidate(p, dir, root)
	if plan == nil {
		return nil
	}
	ledger := &m.environments
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	if ledger.pending == nil {
		ledger.pending = make(map[string]venvApproval)
	}
	for id, item := range ledger.pending {
		if id == p.ID || !time.Now().Before(item.expires) {
			delete(ledger.pending, id)
		}
	}
	if len(ledger.pending) >= 128 {
		return nil
	}
	plan.Token = uuid.NewString()
	approval.token = plan.Token
	ledger.pending[p.ID] = approval
	return plan
}

// consume 接收 id（项目）、token（用户确认的随机票据）及 current（执行前重新核对的环境），返回是否允许一次创建。
// 先比对票据和实际目标，再在同一锁内消费，网络重试、并发点击及过期操作均无权再次执行。
func (a *environmentApprovals) consume(id, token string, current venvApproval) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	saved, ok := a.pending[id]
	if !ok || token == "" || saved.token != token || saved.digest != current.digest || !time.Now().Before(saved.expires) ||
		!os.SameFile(saved.root, current.root) || !os.SameFile(saved.python, current.python) {
		return false
	}
	delete(a.pending, id)
	return true
}

// createEnvironmentVenv 接收 ctx（请求时限）、p（项目快照）、dir（绑定路径）和 token（一次确认），返回创建错误。
// 调用方已独占项目操作。仅在本机写入，不持有数据库事务。原子占用新目录后失败保留现场，禁止自动删除或重试。
func (m *Module) createEnvironmentVenv(ctx context.Context, p *Project, dir, token string) error {
	stale := errors.New("预览已过期、目标已存在或环境已变化，请重新检查")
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
	if plan == nil || !m.environments.consume(p.ID, token, current) {
		return stale
	}
	latest, err := m.st.GetProject(p.ID)
	actual, pathErr := os.Stat(dir)
	if err != nil || latest.LocalDir != p.LocalDir || !latest.UpdatedAt.Equal(p.UpdatedAt) || pathErr != nil || !os.SameFile(current.root, actual) || ctx.Err() != nil {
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
	if err = cmd.Run(); err != nil {
		return incomplete
	}
	after, err := root.Lstat(".venv")
	if err != nil || !os.SameFile(created, after) {
		return incomplete
	}
	cfg, err := root.Lstat(filepath.Join(".venv", "pyvenv.cfg"))
	if err != nil || !cfg.Mode().IsRegular() {
		return incomplete
	}
	return nil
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
