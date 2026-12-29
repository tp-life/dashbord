package localmodels

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/process"
	"github.com/tp-life/workbench/events"
)

// InstallRequest 描述在线或缓存安装，令牌只用于当前请求。
type InstallRequest struct {
	HFToken            string `json:"hf_token,omitempty"`
	UseLocalCache      bool   `json:"use_local_cache,omitempty"`
	EnableAfterInstall *bool  `json:"enable_after_install,omitempty"`
	Voice              string `json:"voice,omitempty"`
}

// ImportRequest 描述本机模型目录与可选运行库来源。
type ImportRequest struct {
	ModelDir           string `json:"model_dir"`
	RuntimePath        string `json:"runtime_path,omitempty"`
	EnableAfterInstall *bool  `json:"enable_after_install,omitempty"`
	Voice              string `json:"voice,omitempty"`
}

// UpdateRequest 选择需升级的组件和临时访问凭据。
type UpdateRequest struct {
	HFToken       string `json:"hf_token,omitempty"`
	UpdateRuntime *bool  `json:"update_runtime,omitempty"`
	UpdateModel   *bool  `json:"update_model,omitempty"`
}

// Manager 管理同一设备的版本、任务和进程，同一时间只允许一个版本变更。
type Manager struct {
	st      modelSettings
	dataDir string
	bus     *events.Bus

	// 通过宿主提供的代理解析回调下载运行库与权重，模型不直接依赖代理模块。
	ProxyResolver func(ctx context.Context) (string, error)
	// 每次操作均查询宿主执行权限，避免配置切换后沿用旧授权。
	CanInstallCheck func() (bool, string)
	// 测试可替换子进程路径，复现启动失败。
	ExecutableOverride string

	platform PlatformSupport
	cache    *clipLRU

	mu         sync.Mutex
	cfg        ModelConfig
	task       *TaskProgress
	taskCancel context.CancelFunc
	lastUpdate *UpdateInfo
	state      string // 进程状态依次区分停止、启动中、运行中和异常。
	lastError  string
	worker     *workerProcess
	// 同一代的请求共享启动操作。停止或切换版本时递增代号，旧请求不能借崩溃恢复重新拉起进程。
	generation       uint64
	starting         *startup
	taskDone         chan struct{}
	release          string
	closed, removing bool
	speaking         int
	lastUsedAt       time.Time
	consecutiveErr   int
	lastCrashAt      time.Time

	bgCancel context.CancelFunc
}

// NewManager 根据存储端口 st、数据目录字符串 dataDir 和可选总线 bus 恢复管理器。返回管理器，读取错误记录在状态中。
func NewManager(st modelSettings, dataDir string, bus *events.Bus) *Manager {
	m := &Manager{
		st:       st,
		dataDir:  dataDir,
		bus:      bus,
		platform: CheckPlatform(),
		cache:    newClipLRU(32 << 20),
		cfg:      defaultModelConfig(),
		state:    "stopped",
	}
	m.loadConfig()
	return m
}

// modelDir 无参数，返回活动版本权重目录字符串，无磁盘操作；调用方需持有管理锁或独占对象。
func (m *Manager) modelDir() string {
	return filepath.Join(m.activeRoot(), "models", ModelIDNeuTTSMini1)
}

// runtimesRoot 无参数，返回活动版本运行库根目录字符串，无磁盘操作；调用方需持有管理锁或独占对象。
func (m *Manager) runtimesRoot() string {
	return filepath.Join(m.activeRoot(), "runtimes", "neutts")
}

// logFilePath 无参数，返回本机子进程诊断日志路径，不创建文件，无错误。
func (m *Manager) logFilePath() string {
	return filepath.Join(m.dataDir, "local", "logs", "neutts-mini-1.log")
}

// loadConfig 在启动前恢复本机版本指针和策略。无参数和返回值，缺少配置保留默认值，读取异常记录在状态中。
func (m *Manager) loadConfig() {
	if m.st == nil {
		return
	}
	var sc StoreConfig
	ok, err := m.st.GetAppSettingJSON(LocalSettingsKey, &sc)
	if err != nil {
		m.lastError = err.Error()
		return
	}
	if !ok || sc.Models == nil {
		return
	}
	if cfg, exists := sc.Models[ModelIDNeuTTSMini1]; exists {
		if cfg.Voice == "" {
			cfg.Voice = DefaultVoice
		}
		if cfg.IdleUnloadMinutes < 0 {
			cfg.IdleUnloadMinutes = DefaultIdleUnloadMinutes
		}
		if strings.HasPrefix(sc.Release, "version-") && filepath.Base(sc.Release) == sc.Release {
			m.release = sc.Release
		}
		m.cfg = cfg
		// 老版本把音色放在本机配置中。仅缺少可携带偏好时迁移，已有的远端选择优先。
		if v, err := m.st.GetLocalVoice(); err == nil && v == "" && cfg.Voice != DefaultVoice {
			if err := m.saveLocked(cfg, m.release, cfg.Voice); err != nil {
				m.lastError = err.Error()
			}
		}
	}
}

// voiceLocked 在管理锁内读取当前音色，无参数，读取失败沿用本机值。仅使用单行查询，不持有数据库事务。
func (m *Manager) voiceLocked() string {
	if m.st != nil {
		if v, err := m.st.GetLocalVoice(); err == nil && v != "" {
			return v
		}
	}
	return m.cfg.Voice
}

// saveLocked 持久化候选配置 cfg、版本目录 release 和可选音色 voice。返回数据库错误，失败时调用方必须保留旧版本。
func (m *Manager) saveLocked(cfg ModelConfig, release, voice string) error {
	if m.st == nil {
		return nil
	}
	cfg.Voice = ""
	return m.st.SaveLocalModelSettings(StoreConfig{Release: release, Models: map[string]ModelConfig{ModelIDNeuTTSMini1: cfg}}, voice)
}

// Start 接收生命周期上下文 ctx，启动空闲监控，返回启动错误。模型仍按需加载。
func (m *Manager) Start(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	m.mu.Lock()
	m.bgCancel = cancel
	m.mu.Unlock()
	go m.idleLoop(runCtx)
	return nil
}

// Close 无参数，取消任务并等待推理进程退出，返回清理错误。
func (m *Manager) Close() error {
	m.mu.Lock()
	if m.bgCancel != nil {
		m.bgCancel()
		m.bgCancel = nil
	}
	m.closed = true
	done := m.cancelLocked()
	m.mu.Unlock()
	if done != nil {
		<-done
	}
	return m.StopWorker()
}

// idleLoop 接收宿主上下文 ctx，定期检查空闲阈值，取消时释放计时器。无返回值和外抛错误。
func (m *Manager) idleLoop(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.checkIdleUnload()
		}
	}
}

// checkIdleUnload 无参数，原子判断空闲时间并回收无活动请求的进程，无返回值或错误。
func (m *Manager) checkIdleUnload() {
	m.mu.Lock()
	// 与接收朗读请求共用锁，避免计时器在排队和推理期间释放进程。
	if m.worker == nil || m.speaking != 0 || m.taskDone != nil || m.cfg.IdleUnloadMinutes <= 0 || time.Since(m.lastUsedAt) < time.Duration(m.cfg.IdleUnloadMinutes)*time.Minute {
		m.mu.Unlock()
		return
	}
	old := m.detachLocked()
	m.mu.Unlock()
	old.stop()
	m.publishChanged()
}

// publishChanged 无参数，向宿主发布状态刷新信号，无返回值，未配置总线时跳过。
func (m *Manager) publishChanged() {
	if m.bus != nil {
		m.bus.Publish(events.Event{
			Type:   "local_models.changed",
			Source: ModelIDNeuTTSMini1,
		})
	}
}

// activeRuntimeDirLocked 无参数，返回运行库路径和版本。未安装或读取失败返回空串，旧目录只在没有活动指针时扫描。
func (m *Manager) activeRuntimeDirLocked() (string, string) {
	if !m.platform.Supported {
		return "", ""
	}
	if m.cfg.ActiveRuntime != "" {
		if _, valid := runtimeVersion(m.cfg.ActiveRuntime); !valid {
			return "", ""
		}
		cand := filepath.Join(m.runtimesRoot(), m.cfg.ActiveRuntime)
		if runtimeDirValid(cand, m.platform.LibName) {
			return cand, m.cfg.ActiveRuntime
		}
		return "", ""
	}
	entries, err := os.ReadDir(m.runtimesRoot())
	if err != nil {
		return "", ""
	}
	var vers []string
	for _, ent := range entries {
		if _, valid := runtimeVersion(ent.Name()); valid && ent.IsDir() {
			cand := filepath.Join(m.runtimesRoot(), ent.Name())
			if runtimeDirValid(cand, m.platform.LibName) {
				vers = append(vers, ent.Name())
			}
		}
	}
	if len(vers) == 0 {
		return "", ""
	}
	// 旧式目录可能并存多个版本，按三段数值选择，避免把 2.0.9 误判为比 2.0.10 更新。
	sort.Slice(vers, func(i, j int) bool { return newerRuntime(vers[j], vers[i]) })
	ver := vers[len(vers)-1]
	return filepath.Join(m.runtimesRoot(), ver), ver
}

// installedLocked 无参数，返回运行库与权重完整标记、路径、版本和清单，读取失败以空值表示。
func (m *Manager) installedLocked() (runtimeReady, weightsReady bool, runtimeDir, runtimeVer string, manifest *InstalledManifest) {
	runtimeDir, runtimeVer = m.activeRuntimeDirLocked()
	runtimeReady = runtimeDir != ""
	weightsReady = hasModelWeights(m.modelDir())
	if weightsReady {
		manifest, _ = readManifest(m.modelDir())
	}
	return
}

// canInstall 无参数，返回宿主是否允许本机执行和拒绝原因。未挂接检查器时仅受平台限制。
func (m *Manager) canInstall() (bool, string) {
	if m.CanInstallCheck == nil {
		return true, ""
	}
	return m.CanInstallCheck()
}

// listVoicesLocked 接收运行库目录字符串 runtimeDir，返回内置排序后的可选音色，清单不可读时退回预置列表。
func (m *Manager) listVoicesLocked(runtimeDir string) []VoiceInfo {
	out := make([]VoiceInfo, 0, len(curatedVoices))
	seen := map[string]bool{}
	var manifest map[string]voiceManifestEntry
	if runtimeDir != "" {
		manifest, _ = loadVoicesManifest(filepath.Join(runtimeDir, "voices"))
	}
	for _, v := range curatedVoices {
		if len(manifest) > 0 {
			if _, ok := manifest[v.ID]; !ok {
				continue
			}
		}
		out = append(out, v)
		seen[v.ID] = true
	}
	if len(manifest) > 0 {
		var extraIDs []string
		for id := range manifest {
			if !seen[id] {
				extraIDs = append(extraIDs, id)
			}
		}
		sort.Strings(extraIDs)
		for _, id := range extraIDs {
			ent := manifest[id]
			name := strings.ToUpper(id[:1]) + id[1:]
			out = append(out, VoiceInfo{
				ID:          id,
				Name:        name,
				Language:    ent.Language,
				Description: languageLabel(ent.Language),
			})
		}
	}
	return out
}

// languageLabel 把字符串 lang 映射为语言名，未知代码原样返回，无错误。
func languageLabel(lang string) string {
	switch lang {
	case "zh":
		return "中文"
	case "en":
		return "英语"
	case "ja":
		return "日语"
	case "ko":
		return "韩语"
	case "fr":
		return "法语"
	case "de":
		return "德语"
	case "es":
		return "西班牙语"
	case "it":
		return "意大利语"
	case "pt":
		return "葡萄牙语"
	default:
		return lang
	}
}

// Status 无参数，在锁内复制版本与任务快照，锁外查询进程开销。返回管理视图，探测失败时省略指标。
func (m *Manager) Status() ModelStatus {
	canInst, denyReason := m.canInstall()

	m.mu.Lock()
	rtReady, wtReady, rtDir, rtVer, manifest := m.installedLocked()
	installed := rtReady && wtReady
	cfg := m.cfg
	cfg.Voice = m.voiceLocked()
	modelDir := m.modelDir()
	state := m.state
	var pid int
	var compute string
	if w := m.worker; w != nil {
		pid = w.cmd.Process.Pid
		compute = w.compute
	}
	lastErr := m.lastError
	lastUsed := m.lastUsedAt
	var taskCopy *TaskProgress
	if m.task != nil {
		cp := *m.task
		taskCopy = &cp
	}
	var updCopy *UpdateInfo
	if m.lastUpdate != nil {
		cp := *m.lastUpdate
		updCopy = &cp
	}
	voices := m.listVoicesLocked(rtDir)
	m.mu.Unlock()

	if taskCopy != nil && taskCopy.Active {
		state = "installing"
	} else if !installed {
		state = "not_installed"
	}

	var memBytes uint64
	if state == "running" && pid > 0 {
		if proc, err := process.NewProcess(int32(pid)); err == nil {
			if mi, merr := proc.MemoryInfo(); merr == nil && mi != nil {
				memBytes = mi.RSS
			}
		}
	}

	var installedBytes int64
	modelRev := cfg.ModelRevision
	if manifest != nil {
		installedBytes = manifest.TotalBytes
		if manifest.Revision != "" {
			modelRev = manifest.Revision
		}
	} else if wtReady {
		installedBytes = dirSizeBytes(modelDir)
	}

	var lastUsedPtr, idleAtPtr *time.Time
	if !lastUsed.IsZero() {
		t := lastUsed
		lastUsedPtr = &t
		if state == "running" && cfg.IdleUnloadMinutes > 0 {
			at := lastUsed.Add(time.Duration(cfg.IdleUnloadMinutes) * time.Minute)
			idleAtPtr = &at
		}
	}

	detectedCache := ""
	if !canInst {
		modelDir, rtDir, lastErr = "", "", ""
		taskCopy = nil
	} else if !wtReady {
		detectedCache = detectLocalHFCache()
	}

	return ModelStatus{
		ID:              ModelIDNeuTTSMini1,
		Name:            "NeuTTS Mini 1",
		Kind:            "tts",
		Summary:         "本地离线 AI 语音合成，支持包括中文在内的 9 种语言，使用本机 CPU 推理",
		Repo:            DefaultHFRepo,
		License:         "NeuTTS Open License 1.1",
		LicenseURL:      "https://github.com/neuphonic/neutts/blob/main/LICENSE",
		AccessURL:       "https://huggingface.co/" + DefaultHFRepo,
		ApproxSizeMB:    78.6,
		Platform:        m.platform,
		CanInstall:      canInst,
		InstallDenied:   denyReason,
		Installed:       installed,
		RuntimeReady:    rtReady,
		WeightsReady:    wtReady,
		RuntimeVersion:  rtVer,
		ModelRevision:   modelRev,
		InstalledBytes:  installedBytes,
		ModelDir:        modelDir,
		RuntimeDir:      rtDir,
		State:           state,
		PID:             pid,
		MemoryBytes:     memBytes,
		Compute:         compute,
		LastError:       lastErr,
		LastUsedAt:      lastUsedPtr,
		IdleUnloadAt:    idleAtPtr,
		DetectedHFCache: detectedCache,
		Config:          cfg,
		Voices:          voices,
		Task:            taskCopy,
		Update:          updCopy,
	}
}

// TTSStatus 无参数，返回播放器需要的就绪与音色信息，安装中、禁用或启动异常时均报告未就绪。
func (m *Manager) TTSStatus() TTSStatus {
	st := m.Status()
	voiceName := st.Config.Voice
	for _, v := range st.Voices {
		if v.ID == st.Config.Voice {
			voiceName = v.Name
			break
		}
	}
	return TTSStatus{
		ModelID:         st.ID,
		ModelName:       st.Name,
		Supported:       st.Platform.Supported,
		Reason:          st.Platform.Reason,
		CanInstall:      st.CanInstall,
		Installed:       st.Installed,
		Enabled:         st.Config.Enabled,
		Ready:           st.CanInstall && st.Platform.Supported && st.Installed && st.Config.Enabled && (st.State == "running" || (st.State == "stopped" && st.Config.AutoStart)),
		State:           st.State,
		Voice:           st.Config.Voice,
		VoiceName:       voiceName,
		Voices:          st.Voices,
		ApproxSizeMB:    st.ApproxSizeMB,
		DetectedHFCache: st.DetectedHFCache,
		AccessURL:       st.AccessURL,
		Task:            st.Task,
	}
}

// TTSEnabled 无参数，返回用户是否已选择本地引擎，无错误。该结果决定正文是否只能在本机处理。
func (m *Manager) TTSEnabled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	// 已选择本机朗读时即使权重损坏，也必须阻止简报把正文交给云端。
	return m.cfg.Enabled
}

// UpdateConfig 保存设备策略和显式修改的音色。in 为请求配置，返回新状态或权限、互斥、持久化错误。
// 禁用和进程摘除由同一把锁保护，先入库再对外生效。
func (m *Manager) UpdateConfig(in ModelConfig) (ModelStatus, error) {
	return m.patchConfig(configPatch{Enabled: &in.Enabled, AutoStart: &in.AutoStart, IdleUnloadMinutes: &in.IdleUnloadMinutes, Voice: in.Voice})
}

// configPatch 仅允许修改用户可编辑项，读书页面更新音色时不必读回或覆盖其他客户端修改的设备策略。
type configPatch struct {
	Enabled           *bool  `json:"enabled"`
	AutoStart         *bool  `json:"auto_start"`
	IdleUnloadMinutes *int   `json:"idle_unload_minutes"`
	Voice             string `json:"voice"`
}

// patchConfig 在锁内合并请求 in 中显式提供的字段，返回生效状态或权限、并发、保存错误。
func (m *Manager) patchConfig(in configPatch) (ModelStatus, error) {
	if err := m.authorize(); err != nil {
		return ModelStatus{}, err
	}
	m.mu.Lock()
	if m.closed || m.removing || m.taskDone != nil {
		m.mu.Unlock()
		return ModelStatus{}, errBusy
	}
	next := m.cfg
	if in.Enabled != nil {
		next.Enabled = *in.Enabled
	}
	if in.AutoStart != nil {
		next.AutoStart = *in.AutoStart
	}
	if in.IdleUnloadMinutes != nil {
		next.IdleUnloadMinutes = max(0, min(240, *in.IdleUnloadMinutes))
	}
	voice := strings.TrimSpace(in.Voice)
	if voice == m.voiceLocked() {
		voice = ""
	}
	if voice != "" {
		next.Voice = voice
	}
	if err := m.saveLocked(next, m.release, voice); err != nil {
		m.mu.Unlock()
		return ModelStatus{}, err
	}
	m.cfg = next
	var old *workerProcess
	var pending *startup
	if !next.Enabled {
		old, pending = m.stopLocked()
		m.cache.clear()
	}
	m.mu.Unlock()
	old.stop()
	if pending != nil {
		<-pending.done
	}
	m.publishChanged()
	return m.Status(), nil
}

// CancelTask 请求取消下载或自检，无参数和返回值。工作协程负责清理候选目录并发布最终状态。
func (m *Manager) CancelTask() { m.mu.Lock(); m.cancelLocked(); m.mu.Unlock() }

// cancelLocked 在管理锁内发出取消信号，无参数，返回任务完成通道；没有活动任务时返回空。
func (m *Manager) cancelLocked() chan struct{} {
	if m.taskCancel != nil {
		m.taskCancel()
	}
	return m.taskDone
}

// CheckUpdate 接收请求上下文 ctx，返回版本差异与授权错误。单一上游查询失败时保留另一项结果及错误说明。
func (m *Manager) CheckUpdate(ctx context.Context) (UpdateInfo, error) {
	if err := m.authorize(); err != nil {
		return UpdateInfo{}, err
	}
	m.mu.Lock()
	_, _, _, curRT, manifest := m.installedLocked()
	curRev := m.cfg.ModelRevision
	if manifest != nil && manifest.Revision != "" {
		curRev = manifest.Revision
	}
	m.mu.Unlock()

	info := UpdateInfo{
		CheckedAt:            time.Now().UTC(),
		CurrentRuntime:       curRT,
		CurrentModelRevision: curRev,
	}
	hc := m.downloadHTTPClient(ctx)

	if m.platform.Supported {
		if latestVer, _, _, _, _, err := resolvePyPIWheel(ctx, hc, "", m.platform.WheelTag); err == nil {
			info.LatestRuntime = latestVer
			if curRT != "" && latestVer != "" && newerRuntime(latestVer, curRT) {
				info.HasRuntimeUpdate = true
			}
		} else {
			info.Error = err.Error()
		}
	}

	if latestSHA, err := queryLatestHFRevision(ctx, hc, DefaultHFRepo, readLocalHFToken()); err == nil && latestSHA != "" {
		info.LatestModelRevision = latestSHA
		if curRev != "" && latestSHA != curRev {
			info.HasModelUpdate = true
		}
	} else if err != nil && info.Error == "" {
		info.Error = err.Error()
	}

	m.mu.Lock()
	m.lastUpdate = &info
	m.mu.Unlock()
	m.publishChanged()
	return info, nil
}

// launchWorker 为指定版本启动独立进程。ctx 控制取消和期限，rtDir、modelDir 为运行库和权重目录。
// 返回尚未发布的进程或启动、通信、探活错误。失败时必须先回收进程再允许删除目录。
func (m *Manager) launchWorker(ctx context.Context, rtDir, modelDir string) (*workerProcess, error) {
	exe := m.ExecutableOverride
	if exe == "" {
		var err error
		exe, err = os.Executable()
		if err != nil {
			return nil, fmt.Errorf("定位 Dashbord 可执行文件失败: %w", err)
		}
	}
	tokenBytes := make([]byte, 24)
	if _, err := rand.Read(tokenBytes); err != nil {
		return nil, err
	}
	token := hex.EncodeToString(tokenBytes)

	args := []string{
		"local-tts-worker",
		"--lib", filepath.Join(rtDir, m.platform.LibName),
		"--data-dir", filepath.Join(rtDir, "neutts-data"),
		"--model-dir", modelDir,
		"--voices-dir", filepath.Join(rtDir, "voices"),
		"--parent-pid", strconv.Itoa(os.Getpid()),
	}
	cmd := exec.Command(exe, args...)
	cmd.Env = append(os.Environ(), "HF_HUB_OFFLINE=1", "NEUTTS_TELEMETRY=0")

	// 每次启动重建诊断日志，朗读正文只通过回环请求传输。
	_ = os.MkdirAll(filepath.Dir(m.logFilePath()), 0o755)
	logFile, _ := os.OpenFile(m.logFilePath(), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if logFile != nil {
		cmd.Stderr = logFile
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		if logFile != nil {
			_ = logFile.Close()
		}
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		if logFile != nil {
			_ = logFile.Close()
		}
		return nil, err
	}

	if err := cmd.Start(); err != nil {
		if logFile != nil {
			_ = logFile.Close()
		}
		return nil, fmt.Errorf("启动本地语音推理进程失败: %w", err)
	}
	_, _ = io.WriteString(stdin, token+"\n")
	_ = stdin.Close()

	// 等待子进程在标准输出报告实际绑定端口，避免预留端口与启动之间发生竞争。
	readyCh := make(chan string, 1)
	readErrCh := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if strings.HasPrefix(line, "READY ") {
				readyCh <- strings.TrimSpace(strings.TrimPrefix(line, "READY "))
				return
			}
		}
		if err := sc.Err(); err != nil {
			readErrCh <- err
		} else {
			readErrCh <- errors.New("推理进程在就绪前退出")
		}
	}()

	doneCh := make(chan struct{})
	go func() {
		waitErr := cmd.Wait()
		if logFile != nil {
			_ = logFile.Close()
		}
		close(doneCh)
		m.onWorkerExit(cmd, waitErr)
	}()

	startTimeout := time.NewTimer(25 * time.Second)
	defer startTimeout.Stop()

	var addr string
	select {
	case addr = <-readyCh:
	case rerr := <-readErrCh:
		_ = killProcess(cmd)
		<-doneCh
		return nil, fmt.Errorf("本地语音引擎启动失败: %s", m.enrichWorkerError(rerr))
	case <-doneCh:
		return nil, fmt.Errorf("本地语音引擎意外退出: %s", m.enrichWorkerError(errors.New("process exited")))
	case <-startTimeout.C:
		_ = killProcess(cmd)
		<-doneCh
		return nil, errors.New("本地语音引擎启动超时")
	case <-ctx.Done():
		_ = killProcess(cmd)
		<-doneCh
		return nil, ctx.Err()
	}

	// 验证进程令牌和健康响应，防止误连同一端口上的其他服务。
	compute, err := m.probeWorkerHealth(ctx, addr, token, filepath.Base(rtDir))
	if err != nil {
		_ = killProcess(cmd)
		<-doneCh
		return nil, fmt.Errorf("本地语音引擎健康检查失败: %w", err)
	}

	return &workerProcess{cmd: cmd, addr: addr, token: token, compute: compute, done: doneCh}, nil
}

// probeWorkerHealth 使用上下文 ctx、地址字符串 addr 和临时凭据 token 和期望版本 version 探测进程，返回计算后端或超时、认证、协议错误。
func (m *Manager) probeWorkerHealth(ctx context.Context, addr, token, version string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/health", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	hc := &http.Client{Timeout: 5 * time.Second}
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var out struct {
		Status  string `json:"status"`
		Version string `json:"version"`
		Compute string `json:"compute"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&out); err != nil || out.Status != "ok" {
		return "", errors.New("语音引擎未返回有效的健康状态")
	}
	// 校验加载的实际版本，防止误把用户导入的其他运行库标成当前版本，造成后续更新判断错误。
	if out.Version != version {
		return "", fmt.Errorf("运行库版本不匹配，预期 %s，实际 %s", version, out.Version)
	}
	if out.Compute == "" {
		out.Compute = "cpu"
	}
	return out.Compute, nil
}

// enrichWorkerError 接收基础错误 base，返回最近的启动诊断，日志不可读时保留原错误。
func (m *Manager) enrichWorkerError(base error) string {
	raw, err := os.ReadFile(m.logFilePath())
	if err == nil {
		msg := strings.TrimSpace(string(raw))
		if msg != "" {
			if len(msg) > 400 {
				msg = msg[len(msg)-400:]
			}
			return msg
		}
	}
	return base.Error()
}

// speak 请求当前进程合成音频。ctx 为取消上下文，text、voice、priority 分别是正文、音色与优先级。
// 返回 WAV 或通信、推理、格式错误。该方法也供未发布的候选进程自检，避免误读上一版缓存。
func (w *workerProcess) speak(ctx context.Context, text, voice, priority string) ([]byte, error) {
	addr, token := w.addr, w.token
	payload, _ := json.Marshal(workerSpeechReq{
		Model:          DefaultHFRepo,
		Input:          text,
		Voice:          voice,
		ResponseFormat: "wav",
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/v1/audio/speech", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	if priority != "" {
		req.Header.Set("X-TTS-Priority", priority)
	}

	hc := &http.Client{Timeout: 60 * time.Second}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("调用本地语音引擎失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		var er struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &er) == nil && er.Error != "" {
			return nil, errors.New(er.Error)
		}
		return nil, fmt.Errorf("本地语音引擎返回 HTTP %d", resp.StatusCode)
	}
	// 子进程只输出固定头的单声道短整型采样。逐项核对长度和格式，防止截断文件被当作升级成功或进入缓存。
	le := binary.LittleEndian
	if len(body) <= 44 || len(body)%2 != 0 || string(body[:4]) != "RIFF" || le.Uint32(body[4:]) != uint32(len(body)-8) ||
		string(body[8:16]) != "WAVEfmt " || le.Uint32(body[16:]) != 16 || le.Uint16(body[20:]) != 1 || le.Uint16(body[22:]) != 1 ||
		le.Uint32(body[24:]) != SampleRate || le.Uint32(body[28:]) != SampleRate*2 || le.Uint16(body[32:]) != 2 || le.Uint16(body[34:]) != 16 ||
		string(body[36:40]) != "data" || le.Uint32(body[40:]) != uint32(len(body)-44) {
		return nil, errors.New("本地语音引擎返回了无效音频")
	}
	return body, nil
}

// speechCacheKey 根据运行库版本、模型提交、音色和正文四个字符串生成缓存键，返回摘要字符串，无错误。
func speechCacheKey(rtVer, modelRev, voice, text string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{rtVer, modelRev, voice, text}, "\x00")))
	return hex.EncodeToString(sum[:16])
}

// downloadHTTPClient 接收请求上下文 ctx，返回限时下载客户端。代理不可用时沿用系统设置，下载错误由请求方处理。
func (m *Manager) downloadHTTPClient(ctx context.Context) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if m.ProxyResolver != nil {
		if addr, err := m.ProxyResolver(ctx); err == nil {
			addr = strings.TrimSpace(addr)
			if addr != "" {
				if !strings.Contains(addr, "://") {
					addr = "http://" + addr
				}
				if pu, perr := url.Parse(addr); perr == nil && pu.Host != "" {
					tr.Proxy = http.ProxyURL(pu)
				}
			}
		}
	}
	return &http.Client{Transport: tr, Timeout: 15 * time.Minute}
}

// makeProgressReporter 接收任务名字符串 action，返回线程安全的进度回调，越界百分比会被截断，无错误。
func (m *Manager) makeProgressReporter(action string) progressFunc {
	return func(stage, message string, percent int, downloaded, total int64) {
		if percent < 0 {
			percent = 0
		}
		if percent > 100 {
			percent = 100
		}
		m.mu.Lock()
		started := time.Now().UTC()
		if m.task != nil && !m.task.StartedAt.IsZero() {
			started = m.task.StartedAt
		}
		m.task = &TaskProgress{
			Active:          true,
			Action:          action,
			Stage:           stage,
			Message:         message,
			Percent:         percent,
			DownloadedBytes: downloaded,
			TotalBytes:      total,
			StartedAt:       started,
			UpdatedAt:       time.Now().UTC(),
		}
		m.mu.Unlock()
		m.publishChanged()
	}
}

// killProcess 接收进程命令 cmd，返回强制终止错误，空进程无需处理。
func killProcess(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	return cmd.Process.Kill()
}

// dirSizeBytes 统计目录字符串 dir 下文件字节数，返回整数总量，忽略已删除或不可读的文件。
func dirSizeBytes(dir string) int64 {
	var total int64
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, ierr := d.Info(); ierr == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}

// expandHomePath 展开字符串 p 开头的用户目录简写，返回路径，主目录不可用时保留原值。
func expandHomePath(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}
