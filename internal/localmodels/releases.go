// 本文件编排托管模型的安装、导入和更新。一份版本目录包含完整运行库和权重，数据库中的单个目录名决定当前版本。
package localmodels

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// releasePlan 描述一次版本变更的来源。只有显式指定的组件才联网更新，其余组件从活动版本复制。
type releasePlan struct {
	action, token, modelSource, runtimeSource, voice string
	enable                                           *bool
	latestRuntime, latestModel                       bool
}

// activeRoot 在管理锁内定位当前版本，无参数，返回受管根目录，无错误。没有指针的旧安装沿用原有目录。
func (m *Manager) activeRoot() string {
	if m.release == "" {
		return m.dataDir
	}
	return filepath.Join(m.releaseRoot(), m.release)
}

// releaseRoot 无参数，返回本机版本父目录，不访问磁盘，无错误。所有目录均排除同步和备份。
func (m *Manager) releaseRoot() string { return filepath.Join(m.dataDir, "local", "neutts") }

// StartInstall 接收在线或缓存安装请求 req，返回权限、缓存缺失或任务互斥错误。不会把令牌持久化。
func (m *Manager) StartInstall(req InstallRequest) error {
	if err := m.authorize(); err != nil {
		return err
	}
	p := releasePlan{action: "install", token: strings.TrimSpace(req.HFToken), voice: req.Voice, enable: req.EnableAfterInstall}
	if req.UseLocalCache || (p.token == "" && readLocalHFToken() == "") {
		p.modelSource = detectLocalHFCache()
		if req.UseLocalCache && p.modelSource == "" {
			return errors.New("本机模型缓存已失效，请重新选择下载方式")
		}
	}
	return m.beginRelease(p)
}

// StartImport 接收本机导入请求 req，返回权限、目录或任务错误。指定运行库时不发起网络请求。
func (m *Manager) StartImport(req ImportRequest) error {
	if err := m.authorize(); err != nil {
		return err
	}
	dir := expandHomePath(strings.TrimSpace(req.ModelDir))
	if !hasModelWeights(dir) {
		return errors.New("请提供包含配置、主干和解码权重的完整模型目录")
	}
	return m.beginRelease(releasePlan{action: "import", modelSource: dir, runtimeSource: expandHomePath(strings.TrimSpace(req.RuntimePath)), enable: req.EnableAfterInstall, voice: req.Voice})
}

// StartUpdate 根据 req 选择需更新的组件。返回权限、空操作、未安装或任务互斥错误。
func (m *Manager) StartUpdate(req UpdateRequest) error {
	if err := m.authorize(); err != nil {
		return err
	}
	p := releasePlan{action: "update", token: strings.TrimSpace(req.HFToken), latestRuntime: req.UpdateRuntime == nil || *req.UpdateRuntime, latestModel: req.UpdateModel != nil && *req.UpdateModel}
	if !p.latestRuntime && !p.latestModel {
		return errors.New("未选择更新组件")
	}
	return m.beginRelease(p)
}

// beginRelease 为计划 p 取得独占任务槽。返回互斥或安装条件错误；耗时操作在锁外进行，旧进程可继续服务。
func (m *Manager) beginRelease(p releasePlan) error {
	m.mu.Lock()
	if m.closed || m.removing || m.taskDone != nil || m.starting != nil {
		m.mu.Unlock()
		return errBusy
	}
	rt, wt, dir, ver, _ := m.installedLocked()
	if p.action == "update" && (!rt || !wt) {
		m.mu.Unlock()
		return errors.New("请先安装本地模型")
	}
	if p.action == "update" && !p.latestModel {
		p.modelSource = m.modelDir()
	}
	if (p.action == "update" && !p.latestRuntime) || (p.action == "import" && p.runtimeSource == "" && rt) {
		p.runtimeSource = dir
	} else if !p.latestRuntime {
		ver = DefaultRuntimeVersion
	}
	ctx, cancel := context.WithCancel(context.Background())
	now := time.Now().UTC()
	m.task = &TaskProgress{Action: p.action, Stage: "preparing", Message: "正在准备独立版本目录…", Active: true, StartedAt: now, UpdatedAt: now}
	m.taskDone = make(chan struct{})
	m.taskCancel = cancel
	m.mu.Unlock()
	m.publishChanged()
	go m.runRelease(ctx, p, ver)
	return nil
}

// runRelease 在后台执行 p，ctx 为任务取消信号，ver 为默认或复用的运行库版本。无返回值，错误写入状态。
// 同一临界区发布结果和释放任务槽，防止旧任务清空新任务的取消函数。
func (m *Manager) runRelease(ctx context.Context, p releasePlan, ver string) {
	err := m.stageRelease(ctx, p, ver)
	m.mu.Lock()
	m.task.Active = false
	m.task.UpdatedAt = time.Now().UTC()
	switch {
	case errors.Is(err, context.Canceled):
		m.task.Stage, m.task.Message = "canceled", "已取消操作，原版本未变更"
	case err != nil:
		m.task.Stage, m.task.Error, m.task.Message = "error", err.Error(), err.Error()
		m.lastError = err.Error()
	default:
		m.task.Stage, m.task.Message, m.task.Percent = "done", "已通过试读并完成版本切换", 100
		m.lastError = ""
	}
	m.taskCancel()
	m.taskCancel = nil
	close(m.taskDone)
	m.taskDone = nil
	m.mu.Unlock()
	m.publishChanged()
}

// stageRelease 在唯一目录中构建候选版本。ctx 为取消上下文，p 为发布计划，ver 为运行库版本。
// 返回下载、文件校验、真实试读或提交错误。中断时只删除候选目录，不触碰正在使用的文件。
func (m *Manager) stageRelease(ctx context.Context, p releasePlan, ver string) (err error) {
	if err = os.MkdirAll(m.releaseRoot(), 0700); err != nil {
		return err
	}
	root, err := os.MkdirTemp(m.releaseRoot(), "version-")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(root)
		}
	}()
	rtRoot := filepath.Join(root, "runtimes", "neutts")
	modelDir := filepath.Join(root, "models", ModelIDNeuTTSMini1)
	report := m.makeProgressReporter(p.action)
	if p.runtimeSource != "" {
		report("extracting_runtime", "正在导入原生运行库…", 12, 0, 0)
		ver, err = importRuntimeFromLocal(p.runtimeSource, rtRoot, ver, m.platform)
	} else {
		if p.latestRuntime {
			latest, _, _, _, _, e := resolvePyPIWheel(ctx, m.downloadHTTPClient(ctx), "", m.platform.WheelTag)
			if e != nil {
				return e
			}
			if latest != ver && !newerRuntime(latest, ver) {
				return errors.New("已拒绝降级运行库")
			}
			ver = latest
		}
		ver, err = installRuntimeFromPyPI(ctx, m.downloadHTTPClient(ctx), rtRoot, ver, m.platform, report)
	}
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var manifest *InstalledManifest
	if p.modelSource != "" {
		label := "local_import"
		if p.action == "install" {
			label = "hf_cache"
		} else if p.action == "update" {
			label = "reuse"
		}
		manifest, err = copyWeightsFromLocalDir(ctx, p.modelSource, modelDir, label, ver, report)
	} else {
		hc := m.downloadHTTPClient(ctx)
		rev := DefaultModelRevision
		if p.latestModel {
			rev, err = queryLatestHFRevision(ctx, hc, DefaultHFRepo, p.token)
			if err != nil {
				return err
			}
		}
		manifest, err = installWeightsOnline(ctx, hc, modelDir, DefaultHFRepo, rev, p.token, ver, report)
	}
	if err != nil {
		return err
	}
	if err = m.authorize(); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	report("starting", "正在使用候选版本试读并校验音频…", 97, manifest.TotalBytes, manifest.TotalBytes)
	testCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	w, err := m.launchWorker(testCtx, filepath.Join(rtRoot, ver), modelDir)
	if err != nil {
		return fmt.Errorf("候选版本启动失败，原版本未变更：%w", err)
	}
	// 试读使用固定短句，既不读取用户正文也不命中旧缓存。探活成功无法证明音色文件可用。
	m.mu.Lock()
	voice := m.voiceLocked()
	m.mu.Unlock()
	if strings.TrimSpace(p.voice) != "" {
		voice = strings.TrimSpace(p.voice)
	}
	if _, err = w.speak(testCtx, "这是本地朗读测试。", voice, "high"); err != nil {
		w.stop()
		return fmt.Errorf("候选版本试读失败，原版本未变更：%w", err)
	}
	if err = m.activate(testCtx, p, filepath.Base(root), manifest, w); err != nil {
		w.stop()
		return err
	}
	return nil
}

// activate 提交通过自检的版本。ctx 为任务上下文，p 是计划，release 是目录名，man 是文件清单，w 为已试读进程。
// 返回取消、权限或提交错误。配置事务是唯一切换点，成功后才回收旧进程和旧目录。
func (m *Manager) activate(ctx context.Context, p releasePlan, release string, man *InstalledManifest, w *workerProcess) error {
	m.mu.Lock()
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return err
	}
	if m.closed || m.removing {
		m.mu.Unlock()
		return context.Canceled
	}
	if err := m.authorize(); err != nil {
		m.mu.Unlock()
		return err
	}
	if err := w.alive(); err != nil {
		m.mu.Unlock()
		return err
	}
	next := m.cfg
	next.ActiveRuntime, next.ModelRevision = man.RuntimeVersion, man.Revision
	voice := strings.TrimSpace(p.voice)
	if voice == m.voiceLocked() {
		voice = ""
	}
	if voice != "" {
		next.Voice = voice
	}
	if p.action != "update" {
		next.Enabled = p.enable == nil || *p.enable
	}
	if err := m.saveLocked(next, release, voice); err != nil {
		m.mu.Unlock()
		return err
	}
	previous := m.activeRoot()
	old := m.detachLocked()
	m.cfg, m.release = next, release
	m.lastUpdate = nil
	m.consecutiveErr = 0
	m.cache.clear()
	keep := next.Enabled && (p.action != "update" || old != nil)
	if keep {
		m.worker = w
		m.state = "running"
		m.lastUsedAt = time.Now()
	}
	m.mu.Unlock()
	if !keep {
		w.stop()
	}
	old.stop()
	// 旧式目录的父级包含宿主数据库，只允许清理本模型的两个子目录。
	if previous == m.dataDir {
		_ = os.RemoveAll(filepath.Join(previous, "models", ModelIDNeuTTSMini1))
		_ = os.RemoveAll(filepath.Join(previous, "runtimes", "neutts"))
	} else {
		_ = os.RemoveAll(previous)
	}
	return nil
}

// Uninstall 取消并等待所有任务，再清理本机文件。无参数，返回权限、并发、保存或文件错误，保留可携带音色。
func (m *Manager) Uninstall() error {
	if err := m.authorize(); err != nil {
		return err
	}
	m.mu.Lock()
	if m.closed || m.removing {
		m.mu.Unlock()
		return errBusy
	}
	m.removing = true
	m.mu.Unlock()
	defer func() { m.mu.Lock(); m.removing = false; m.mu.Unlock(); m.publishChanged() }()
	_ = m.StopWorker()
	m.mu.Lock()
	next := m.cfg
	next.Enabled = false
	next.ActiveRuntime, next.ModelRevision = "", ""
	if err := m.saveLocked(next, "", ""); err != nil {
		m.mu.Unlock()
		return err
	}
	m.cfg, m.release = next, ""
	m.task, m.lastUpdate, m.lastError = nil, nil, ""
	m.cache.clear()
	m.mu.Unlock()
	return errors.Join(os.RemoveAll(m.releaseRoot()), os.RemoveAll(filepath.Join(m.dataDir, "models", ModelIDNeuTTSMini1)), os.RemoveAll(filepath.Join(m.dataDir, "runtimes", "neutts")))
}
