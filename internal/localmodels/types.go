// Package localmodels 管理本机模型的安装、校验、版本切换、独立进程与语音合成。
// 权重、运行库、日志、内存缓存和进程策略绑定设备，排除同步与备份。默认音色由偏好适配器独立同步。
package localmodels

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	// 托管模型的稳定标识。
	ModelIDNeuTTSMini1 = "neutts-mini-1"

	// 默认权重源为官方模型仓库。
	DefaultHFRepo = "neuphonic/neutts-mini-1"
	// 固定与运行库匹配的不可变模型提交。
	DefaultModelRevision = "0d00c58515ae2063ef41a9781a64005a0bab6ed0"
	// 首次安装使用经过验证的运行库版本。
	DefaultRuntimeVersion = "2.0.1"
	// 携带原生运行库的发行包名称。
	DefaultPyPIPackage = "neutts"

	// 默认普通话音色。
	DefaultVoice = "mei"
	// 默认空闲五分钟后释放进程内存。
	DefaultIdleUnloadMinutes = 5

	// 设备专属的加密配置键，不参与偏好同步。
	LocalSettingsKey = "local_models"

	backboneFile = "neutts-backbone-q8_0.gguf"
	decoderFile  = "neutts-decoder-q8_0.gguf"
	configFile   = "config.json"
	licenseFile  = "LICENSE"
)

// VoiceInfo 描述音色名称、语言和参考文本。
type VoiceInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Language    string `json:"language"`
	Description string `json:"description,omitempty"`
	Transcript  string `json:"-"`
}

// 常用音色提供中文描述，
// 其余音色按安装包清单动态补充。
var curatedVoices = []VoiceInfo{
	{ID: "mei", Name: "Mei", Language: "zh", Description: "中文女声 · 温和自然"},
	{ID: "wei", Name: "Wei", Language: "zh", Description: "中文男声 · 沉稳清晰"},
	{ID: "hao", Name: "Hao", Language: "zh", Description: "中文男声 · 朗润明快"},
	{ID: "amelia", Name: "Amelia", Language: "en", Description: "英语女声"},
	{ID: "oscar", Name: "Oscar", Language: "en", Description: "英语男声"},
}

// PlatformSupport 汇总本机运行要求与适配的安装包标签。
type PlatformSupport struct {
	Supported bool   `json:"supported"`
	OS        string `json:"os"`
	Arch      string `json:"arch"`
	LibName   string `json:"lib_name,omitempty"`
	WheelTag  string `json:"wheel_tag,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// ModelConfig 是设备策略和可携带音色的组合视图，落盘时拆分。
type ModelConfig struct {
	Enabled           bool   `json:"enabled"`
	Voice             string `json:"voice"`
	IdleUnloadMinutes int    `json:"idle_unload_minutes"`
	AutoStart         bool   `json:"auto_start"`
	ActiveRuntime     string `json:"active_runtime,omitempty"`
	ModelRevision     string `json:"model_revision,omitempty"`
}

// StoreConfig 记录本机活动版本和设备策略，不同步。
type StoreConfig struct {
	Release string                 `json:"release,omitempty"`
	Models  map[string]ModelConfig `json:"models"`
}

// InstalledManifest 保存通过校验的版本来源、文件大小和摘要。
type InstalledManifest struct {
	ModelID        string            `json:"model_id"`
	Repo           string            `json:"repo"`
	Revision       string            `json:"revision"`
	RuntimeVersion string            `json:"runtime_version"`
	Source         string            `json:"source"` // 来源区分在线、缓存、手动导入和原版本复用。
	InstalledAt    time.Time         `json:"installed_at"`
	UpdatedAt      time.Time         `json:"updated_at"`
	TotalBytes     int64             `json:"total_bytes"`
	FilesSHA256    map[string]string `json:"files_sha256,omitempty"`
}

// TaskProgress 描述独占安装任务的阶段、进度和最终结果。
type TaskProgress struct {
	Active          bool      `json:"active"`
	Action          string    `json:"action,omitempty"` // 安装、导入或更新。
	Stage           string    `json:"stage,omitempty"`  // 供前端区分下载、验证、启动与终态。
	Message         string    `json:"message,omitempty"`
	Percent         int       `json:"percent"`
	DownloadedBytes int64     `json:"downloaded_bytes,omitempty"`
	TotalBytes      int64     `json:"total_bytes,omitempty"`
	Error           string    `json:"error,omitempty"`
	StartedAt       time.Time `json:"started_at,omitempty"`
	UpdatedAt       time.Time `json:"updated_at,omitempty"`
}

// UpdateInfo 记录上游与当前版本差异及查询错误。
type UpdateInfo struct {
	CheckedAt            time.Time `json:"checked_at"`
	CurrentRuntime       string    `json:"current_runtime,omitempty"`
	LatestRuntime        string    `json:"latest_runtime,omitempty"`
	HasRuntimeUpdate     bool      `json:"has_runtime_update"`
	CurrentModelRevision string    `json:"current_model_revision,omitempty"`
	LatestModelRevision  string    `json:"latest_model_revision,omitempty"`
	HasModelUpdate       bool      `json:"has_model_update"`
	Error                string    `json:"error,omitempty"`
}

// ModelStatus 提供设置页所需的完整设备视图。
type ModelStatus struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	Kind            string          `json:"kind"` // 模型用途为语音合成。
	Summary         string          `json:"summary"`
	Repo            string          `json:"repo"`
	License         string          `json:"license"`
	LicenseURL      string          `json:"license_url"`
	AccessURL       string          `json:"access_url"`
	ApproxSizeMB    float64         `json:"approx_size_mb"`
	Platform        PlatformSupport `json:"platform"`
	CanInstall      bool            `json:"can_install"`
	InstallDenied   string          `json:"install_denied,omitempty"`
	Installed       bool            `json:"installed"`
	RuntimeReady    bool            `json:"runtime_ready"`
	WeightsReady    bool            `json:"weights_ready"`
	RuntimeVersion  string          `json:"runtime_version,omitempty"`
	ModelRevision   string          `json:"model_revision,omitempty"`
	InstalledBytes  int64           `json:"installed_bytes,omitempty"`
	ModelDir        string          `json:"model_dir,omitempty"`
	RuntimeDir      string          `json:"runtime_dir,omitempty"`
	State           string          `json:"state"` // 安装任务活动时优先展示进度，其余时间展示进程状态。
	PID             int             `json:"pid,omitempty"`
	MemoryBytes     uint64          `json:"memory_bytes,omitempty"`
	Compute         string          `json:"compute,omitempty"`
	LastError       string          `json:"last_error,omitempty"`
	LastUsedAt      *time.Time      `json:"last_used_at,omitempty"`
	IdleUnloadAt    *time.Time      `json:"idle_unload_at,omitempty"`
	DetectedHFCache string          `json:"detected_hf_cache,omitempty"`
	Config          ModelConfig     `json:"config"`
	Voices          []VoiceInfo     `json:"voices"`
	Task            *TaskProgress   `json:"task,omitempty"`
	Update          *UpdateInfo     `json:"update,omitempty"`
}

// TTSStatus 提供阅读器使用的精简状态，区分已安装和就绪。
type TTSStatus struct {
	ModelID         string        `json:"model_id"`
	ModelName       string        `json:"model_name"`
	Supported       bool          `json:"supported"`
	Reason          string        `json:"reason,omitempty"`
	CanInstall      bool          `json:"can_install"`
	Installed       bool          `json:"installed"`
	Enabled         bool          `json:"enabled"`
	Ready           bool          `json:"ready"` // 本机权限允许且进程可用或允许按需启动
	State           string        `json:"state"`
	Voice           string        `json:"voice"`
	VoiceName       string        `json:"voice_name"`
	Voices          []VoiceInfo   `json:"voices"`
	ApproxSizeMB    float64       `json:"approx_size_mb"`
	DetectedHFCache string        `json:"detected_hf_cache,omitempty"`
	AccessURL       string        `json:"access_url"`
	Task            *TaskProgress `json:"task,omitempty"`
}

// defaultModelConfig 无参数，返回首次部署的本机默认策略，无错误；默认不下载、不启动。
func defaultModelConfig() ModelConfig {
	return ModelConfig{
		Enabled:           false,
		Voice:             DefaultVoice,
		IdleUnloadMinutes: DefaultIdleUnloadMinutes,
		AutoStart:         true,
	}
}

// CheckPlatform 无参数，返回操作系统、指令集和安装包匹配结果，不支持时附带用户可读的原因。
func CheckPlatform() PlatformSupport {
	ps := PlatformSupport{OS: runtime.GOOS, Arch: runtime.GOARCH}
	switch {
	case runtime.GOOS == "darwin" && runtime.GOARCH == "arm64":
		if major := macOSMajorVersion(); major > 0 && major < 13 {
			ps.Reason = "NeuTTS Mini 1 需要 macOS 13 或更高版本"
			return ps
		}
		ps.Supported = true
		ps.LibName = "libneutts.dylib"
		ps.WheelTag = "macosx_11_0_arm64"
		return ps
	case runtime.GOOS == "linux" && runtime.GOARCH == "amd64":
		if ok, reason := linuxAMD64Supported(); !ok {
			ps.Reason = reason
			return ps
		}
		ps.Supported = true
		ps.LibName = "libneutts.so"
		ps.WheelTag = "manylinux_2_27_x86_64"
		return ps
	case runtime.GOOS == "linux" && runtime.GOARCH == "arm64":
		if ok, reason := linuxARM64Supported(); !ok {
			ps.Reason = reason
			return ps
		}
		ps.Supported = true
		ps.LibName = "libneutts.so"
		ps.WheelTag = "manylinux_2_27_aarch64"
		return ps
	case runtime.GOOS == "windows" && runtime.GOARCH == "amd64":
		ps.Supported = true
		ps.LibName = "neutts.dll"
		ps.WheelTag = "win_amd64"
		return ps
	default:
		ps.Reason = "NeuTTS Mini 1 仅提供 Apple Silicon macOS 13+、Linux (x86-64/ARM64) 与 64 位 Windows 原生运行库，当前平台（" + runtime.GOOS + "/" + runtime.GOARCH + "）不支持"
		return ps
	}
}

// macOSMajorVersion 无参数，读取系统版本并返回主版本整数，无法解析时返回零。
func macOSMajorVersion() int {
	if runtime.GOOS != "darwin" {
		return 0
	}
	raw, err := os.ReadFile("/System/Library/CoreServices/SystemVersion.plist")
	if err != nil {
		return 0
	}
	s := string(raw)
	idx := strings.Index(s, "<key>ProductVersion</key>")
	if idx < 0 {
		return 0
	}
	rest := s[idx:]
	start := strings.Index(rest, "<string>")
	end := strings.Index(rest, "</string>")
	if start < 0 || end <= start+8 {
		return 0
	}
	ver := strings.TrimSpace(rest[start+8 : end])
	head, _, _ := strings.Cut(ver, ".")
	n, _ := strconv.Atoi(head)
	return n
}

// linuxAMD64Supported 无参数，返回当前处理器是否满足向量指令要求和原因，系统信息缺失时交由自检确认。
func linuxAMD64Supported() (bool, string) {
	raw, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return true, ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "flags") {
			_, val, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			flags := map[string]bool{}
			for _, f := range strings.Fields(val) {
				flags[f] = true
			}
			if !flags["avx2"] || !flags["fma"] {
				return false, "当前 x86-64 处理器缺少 AVX2/FMA 指令集，无法运行 NeuTTS Mini 1 原生推理库"
			}
			return true, ""
		}
	}
	return true, ""
}

// linuxARM64Supported 无参数，返回半精度与点积指令支持情况和原因，无法探测时由试读验证。
func linuxARM64Supported() (bool, string) {
	raw, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return true, ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "Features") {
			_, val, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			flags := map[string]bool{}
			for _, f := range strings.Fields(val) {
				flags[f] = true
			}
			if !flags["asimdhp"] || !flags["asimddp"] {
				return false, "当前 ARM64 处理器缺少 Armv8.2 FP16/DotProd 指令集，无法运行 NeuTTS Mini 1 原生推理库"
			}
			return true, ""
		}
	}
	return true, ""
}

// detectLocalHFCache 无参数，按环境变量和用户目录查找已有快照，返回完整权重目录，找不到时返回空串。
func detectLocalHFCache() string {
	candidates := []string{}
	if env := strings.TrimSpace(os.Getenv("HF_HUB_CACHE")); env != "" {
		candidates = append(candidates, env)
	}
	if env := strings.TrimSpace(os.Getenv("HF_HOME")); env != "" {
		candidates = append(candidates, filepath.Join(env, "hub"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, ".cache", "huggingface", "hub"))
	}
	for _, hub := range candidates {
		snapsDir := filepath.Join(hub, "models--neuphonic--neutts-mini-1", "snapshots")
		// 优先选择与内置摘要匹配的固定提交。
		pinned := filepath.Join(snapsDir, DefaultModelRevision)
		if hasModelWeights(pinned) {
			return pinned
		}
		entries, err := os.ReadDir(snapsDir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if !ent.IsDir() {
				continue
			}
			dir := filepath.Join(snapsDir, ent.Name())
			if hasModelWeights(dir) {
				return dir
			}
		}
	}
	return ""
}

// readLocalHFToken 无参数，按环境和本机凭据文件查找只读令牌，缺失返回空串，禁止写入模型配置或日志。
func readLocalHFToken() string {
	if tok := strings.TrimSpace(os.Getenv("HF_TOKEN")); tok != "" {
		return tok
	}
	if tok := strings.TrimSpace(os.Getenv("HUGGING_FACE_HUB_TOKEN")); tok != "" {
		return tok
	}
	candidates := []string{}
	if env := strings.TrimSpace(os.Getenv("HF_HOME")); env != "" {
		candidates = append(candidates, filepath.Join(env, "token"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, ".cache", "huggingface", "token"))
	}
	for _, p := range candidates {
		if raw, err := os.ReadFile(p); err == nil {
			if tok := strings.TrimSpace(string(raw)); tok != "" {
				return tok
			}
		}
	}
	return ""
}

// hasModelWeights 检查目录字符串 dir 中必需文件是否存在且非空，返回布尔值，访问失败返回假。此检查不替代摘要校验。
func hasModelWeights(dir string) bool {
	if dir == "" {
		return false
	}
	for _, name := range []string{backboneFile, decoderFile, configFile} {
		st, err := os.Stat(filepath.Join(dir, name))
		if err != nil || st.IsDir() || st.Size() == 0 {
			return false
		}
	}
	return true
}
