package localmodels

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"
)

// Module 为宿主提供本地模型管理与语音接口。
type Module struct {
	mgr *Manager
}

// New 使用配置端口 st、数据目录字符串 dataDir 和可选事件总线 bus 构建模块。返回模块，配置错误由状态页展示。
func New(st modelSettings, dataDir string, bus *events.Bus) *Module {
	return &Module{mgr: NewManager(st, dataDir, bus)}
}

// Manager 返回本模块持有的唯一管理器，无参数或错误。
func (m *Module) Manager() *Manager { return m.mgr }

// ID 返回宿主注册所需的稳定系统模块标识，无参数或错误。
func (m *Module) ID() string { return "local_models" }

// Manifest 返回模块展示和启用声明，无参数或错误，启用模块不会自动安装模型。
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "本地模型托管",
		Description:     "统一托管本机 AI 模型（如 NeuTTS Mini 1）的下载校验、离线导入、隔离进程启停、空闲释放与更新",
		Version:         "1.0.0",
		Kind:            module.KindSystem,
		Enabled:         true,
		State:           "ok",
	}
}

// Start 接收生命周期上下文 ctx，启动空闲监控，返回启动错误。模型仍按需加载。
func (m *Module) Start(ctx context.Context) error { return m.mgr.Start(ctx) }

// Close 无参数，取消任务并等待推理进程退出，返回清理错误。
func (m *Module) Close() error { return m.mgr.Close() }

// Mount 接收宿主路由 r，登记模型管理和语音接口，无返回值，权限由宿主和管理器共同检查。
func (m *Module) Mount(r chi.Router) {
	r.Get("/local-models", m.handleList)
	r.Get("/local-models/tts/status", m.handleTTSStatus)
	r.Post("/local-models/tts/speech", m.handleTTSSpeech)
	r.Post("/local-models/tts/preview", m.handleTTSPreview)

	r.Get("/local-models/{id}", m.handleGet)
	r.Put("/local-models/{id}/config", m.handlePutConfig)
	r.Post("/local-models/{id}/install", m.handleInstall)
	r.Post("/local-models/{id}/import", m.handleImport)
	r.Post("/local-models/{id}/cancel", m.handleCancel)
	r.Post("/local-models/{id}/start", m.handleStart)
	r.Post("/local-models/{id}/stop", m.handleStop)
	r.Get("/local-models/{id}/check-update", m.handleCheckUpdate)
	r.Post("/local-models/{id}/update", m.handleUpdate)
	r.Delete("/local-models/{id}", m.handleUninstall)
}

// checkModelID 校验请求 r 的模型标识，返回是否支持，未知模型通过响应 w 返回 404。
func checkModelID(w http.ResponseWriter, r *http.Request) bool {
	if chi.URLParam(r, "id") != ModelIDNeuTTSMini1 {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未知的本地模型"))
		return false
	}
	return true
}

// handleList 列出托管模型。接收响应写入器 w 和请求 r，无返回值，结果或错误通过 HTTP 状态与响应体传递。
func (m *Module) handleList(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"models": []ModelStatus{m.mgr.Status()},
	})
}

// handleGet 查询模型。接收响应写入器 w 和请求 r，无返回值，结果或错误通过 HTTP 状态与响应体传递。
func (m *Module) handleGet(w http.ResponseWriter, r *http.Request) {
	if !checkModelID(w, r) {
		return
	}
	httpx.WriteJSON(w, http.StatusOK, m.mgr.Status())
}

// handleTTSStatus 查询朗读状态。接收响应写入器 w 和请求 r，无返回值，结果或错误通过 HTTP 状态与响应体传递。
func (m *Module) handleTTSStatus(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, m.mgr.TTSStatus())
}

// handlePutConfig 变更本机设置。接收响应写入器 w 和请求 r，无返回值，结果或错误通过 HTTP 状态与响应体传递。
func (m *Module) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	if !checkModelID(w, r) {
		return
	}
	var in configPatch
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("配置格式错误: %w", err))
		return
	}
	st, err := m.mgr.patchConfig(in)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, st)
}

// handleInstall 开始安装。接收响应写入器 w 和请求 r，无返回值，结果或错误通过 HTTP 状态与响应体传递。
func (m *Module) handleInstall(w http.ResponseWriter, r *http.Request) {
	if !checkModelID(w, r) {
		return
	}
	var req InstallRequest
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
	}
	if err := m.mgr.StartInstall(req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, m.mgr.Status())
}

// handleImport 导入本机文件。接收响应写入器 w 和请求 r，无返回值，结果或错误通过 HTTP 状态与响应体传递。
func (m *Module) handleImport(w http.ResponseWriter, r *http.Request) {
	if !checkModelID(w, r) {
		return
	}
	var req ImportRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("请求格式错误: %w", err))
		return
	}
	if err := m.mgr.StartImport(req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, m.mgr.Status())
}

// handleCancel 取消任务。接收响应写入器 w 和请求 r，无返回值，结果或错误通过 HTTP 状态与响应体传递。
func (m *Module) handleCancel(w http.ResponseWriter, r *http.Request) {
	if !checkModelID(w, r) {
		return
	}
	m.mgr.CancelTask()
	httpx.WriteJSON(w, http.StatusOK, m.mgr.Status())
}

// handleStart 启动进程。接收响应写入器 w 和请求 r，无返回值，结果或错误通过 HTTP 状态与响应体传递。
func (m *Module) handleStart(w http.ResponseWriter, r *http.Request) {
	if !checkModelID(w, r) {
		return
	}
	if err := m.mgr.EnsureRunning(r.Context()); err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, m.mgr.Status())
}

// handleStop 停止进程。接收响应写入器 w 和请求 r，无返回值，结果或错误通过 HTTP 状态与响应体传递。
func (m *Module) handleStop(w http.ResponseWriter, r *http.Request) {
	if !checkModelID(w, r) {
		return
	}
	if err := m.mgr.StopWorker(); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, m.mgr.Status())
}

// handleCheckUpdate 检查更新。接收响应写入器 w 和请求 r，无返回值，结果或错误通过 HTTP 状态与响应体传递。
func (m *Module) handleCheckUpdate(w http.ResponseWriter, r *http.Request) {
	if !checkModelID(w, r) {
		return
	}
	info, err := m.mgr.CheckUpdate(r.Context())
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, info)
}

// handleUpdate 提交升级。接收响应写入器 w 和请求 r，无返回值，结果或错误通过 HTTP 状态与响应体传递。
func (m *Module) handleUpdate(w http.ResponseWriter, r *http.Request) {
	if !checkModelID(w, r) {
		return
	}
	var req UpdateRequest
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
	}
	if err := m.mgr.StartUpdate(req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, m.mgr.Status())
}

// handleUninstall 卸载本机文件。接收响应写入器 w 和请求 r，无返回值，结果或错误通过 HTTP 状态与响应体传递。
func (m *Module) handleUninstall(w http.ResponseWriter, r *http.Request) {
	if !checkModelID(w, r) {
		return
	}
	if err := m.mgr.Uninstall(); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, m.mgr.Status())
}

// handleTTSSpeech 合成朗读音频。接收响应写入器 w 和请求 r，无返回值，结果或错误通过 HTTP 状态与响应体传递。
func (m *Module) handleTTSSpeech(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text     string `json:"text"`
		Voice    string `json:"voice,omitempty"`
		Priority string `json:"priority,omitempty"` // 前台请求或后台预取。
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("请求格式错误: %w", err))
		return
	}
	// 客户端只能声明前台或预取优先级，不能借普通正文请求冒充显式试听。
	if in.Priority != "prefetch" {
		in.Priority = "high"
	}
	wav, err := m.mgr.Speak(r.Context(), in.Text, strings.TrimSpace(in.Voice), in.Priority)
	if err != nil {
		if errors.Is(err, context.Canceled) && r.Context().Err() != nil {
			return
		}
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(wav)
}

// handleTTSPreview 试听当前音色。接收响应写入器 w 和请求 r，无返回值，结果或错误通过 HTTP 状态与响应体传递。
func (m *Module) handleTTSPreview(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Voice string `json:"voice,omitempty"`
		Text  string `json:"text,omitempty"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
	}
	voice := strings.TrimSpace(in.Voice)
	text := strings.TrimSpace(in.Text)
	if text == "" {
		if voice == "amelia" || voice == "oscar" {
			text = "Hello! This is NeuTTS Mini 1 speaking locally on your device, completely offline."
		} else {
			text = "傍晚，雨终于停了。她把书翻到折角的那一页，准备继续安静地听下去。"
		}
	}
	wav, err := m.mgr.Speak(r.Context(), text, voice, "preview")
	if err != nil {
		if errors.Is(err, context.Canceled) && r.Context().Err() != nil {
			return
		}
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(wav)
}
