// Package ai is the panel's shared language-model client: Claude through the Anthropic API, or
// any OpenAI-compatible chat completions endpoint. Settings live encrypted in app_settings; the
// API key never leaves the server. Responses are streamed to the browser as server-sent events.
package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"dashbord/internal/httpx"
	"github.com/tp-life/workbench/module"
	"dashbord/internal/store"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/go-chi/chi/v5"
)

// ErrNotConfigured means no API key has been saved yet.
var ErrNotConfigured = errors.New("还没有配置 AI 模型：请在「面板设置 → AI 模型」里填写模型服务和 API Key")

// ImagePart attaches a base64-encoded image to a user message for multimodal vision models.
type ImagePart struct {
	MediaType  string `json:"media_type"`  // image/jpeg | image/png | image/webp | image/gif
	Base64Data string `json:"base64_data"` // raw standard base64 (without data: prefix)
}

// Message is one turn of a conversation.
type Message struct {
	Role    string      `json:"role"` // user | assistant
	Content string      `json:"content"`
	Images  []ImagePart `json:"images,omitempty"`
}

// Request is one generation.
type Request struct {
	System    string
	Messages  []Message
	MaxTokens int
}

// Result describes a finished generation.
type Result struct {
	Text  string
	Model string
}

// Service implements module.Module (settings routes) and generation for other modules.
type Service struct {
	st     *store.Store
	client *http.Client
	// ProxyResolver returns proxyd's mixed HTTP/SOCKS5 address ("host:port") when enabled.
	ProxyResolver func(ctx context.Context) (string, error)

	speechOnce sync.Once
	speech     *lru // synthesized 听书 clips (tts.go)
}

func (s *Service) httpClientFor(ctx context.Context, viaProxy bool) (*http.Client, error) {
	if !viaProxy {
		return s.client, nil
	}
	if s.ProxyResolver == nil {
		return nil, errors.New("未配置本机代理（proxyd）：请在「扩展中心」启用 proxyd，或在 AI 设置中关闭「经 proxyd 代理请求」")
	}
	addr, err := s.ProxyResolver(ctx)
	if err != nil {
		return nil, fmt.Errorf("无法获取本机代理地址：%w", err)
	}
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return nil, errors.New("proxyd 代理地址为空，请检查 proxyd 状态或关闭「经 proxyd 代理请求」")
	}
	rawURL := addr
	if !strings.Contains(rawURL, "://") {
		rawURL = "http://" + rawURL
	}
	pu, err := url.Parse(rawURL)
	if err != nil || pu.Host == "" {
		return nil, fmt.Errorf("无效的代理地址：%s", addr)
	}
	tr := &http.Transport{Proxy: http.ProxyURL(pu)}
	if baseTr, ok := s.client.Transport.(*http.Transport); ok && baseTr != nil {
		tr = baseTr.Clone()
		tr.Proxy = http.ProxyURL(pu)
	}
	timeout := s.client.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	return &http.Client{Timeout: timeout, Transport: tr}, nil
}

// New creates the service.
func New(st *store.Store) *Service {
	return &Service{st: st, client: &http.Client{Timeout: 10 * time.Minute}}
}

func (s *Service) ID() string   { return "ai" }
func (s *Service) Close() error { return nil }

func (s *Service) Manifest() module.Manifest {
	return module.Manifest{ID: s.ID(), Title: "AI", Kind: module.KindSystem, Enabled: true, State: "ok"}
}

func (s *Service) Mount(r chi.Router) {
	r.Get("/ai/settings", s.handleGet)
	r.Put("/ai/settings", s.handleSave)
	r.Post("/ai/test", s.handleTest)
	r.Post("/ai/speech", s.handleSpeech)
}

// Configured reports whether generation can run.
func (s *Service) Configured() bool {
	cfg, err := s.st.GetAISettings()
	return err == nil && cfg.APIKey != ""
}

// Stream runs req and calls onDelta (when non-nil) with each piece of text as it arrives.
func (s *Service) Stream(ctx context.Context, req Request, onDelta func(string)) (Result, error) {
	cfg, err := s.st.GetAISettings()
	if err != nil {
		return Result{}, err
	}
	if cfg.APIKey == "" {
		return Result{}, ErrNotConfigured
	}
	if req.MaxTokens <= 0 {
		req.MaxTokens = 32000
	}
	if onDelta == nil {
		onDelta = func(string) {}
	}
	if cfg.Provider == store.AIProviderOpenAI {
		return s.streamOpenAI(ctx, cfg, req, onDelta)
	}
	return s.streamAnthropic(ctx, cfg, req, onDelta)
}

// ---------------------------------------------------------------- Anthropic

// fallbackModels are the models whose refusals can be re-served by a fallback model
// (server-side, "default" routing) on the Anthropic API.
var fallbackModels = map[string]bool{"claude-fable-5-2": true, "claude-fable-5-1": true, "claude-opus-5-5": true, "claude-opus-5": true, "claude-sonnet-5-5": true}

func (s *Service) streamAnthropic(ctx context.Context, cfg store.AISettings, req Request, onDelta func(string)) (Result, error) {
	hc, err := s.httpClientFor(ctx, cfg.ViaProxy)
	if err != nil {
		return Result{}, err
	}
	opts := []option.RequestOption{option.WithAPIKey(cfg.APIKey), option.WithHTTPClient(hc)}
	official := cfg.BaseURL == "" || strings.Contains(cfg.BaseURL, "api.anthropic.com")
	if cfg.BaseURL != "" {
		opts = append(opts, option.WithBaseURL(cfg.BaseURL))
	}
	client := anthropic.NewClient(opts...)

	msgs := make([]anthropic.BetaMessageParam, 0, len(req.Messages))
	for _, m := range req.Messages {
		blocks := make([]anthropic.BetaContentBlockParamUnion, 0, len(m.Images)+1)
		for _, img := range m.Images {
			if img.Base64Data == "" {
				continue
			}
			mt := img.MediaType
			if mt == "" {
				mt = "image/jpeg"
			}
			blocks = append(blocks, anthropic.NewBetaImageBlock(anthropic.BetaBase64ImageSourceParam{
				Data:      img.Base64Data,
				MediaType: anthropic.BetaBase64ImageSourceMediaType(mt),
			}))
		}
		if m.Content != "" || len(blocks) == 0 {
			blocks = append(blocks, anthropic.NewBetaTextBlock(m.Content))
		}
		if m.Role == "assistant" {
			msgs = append(msgs, anthropic.BetaMessageParam{OfAssistant: &anthropic.BetaAssistantMessageParam{Content: blocks}})
		} else {
			msgs = append(msgs, anthropic.NewBetaUserMessage(blocks...))
		}
	}
	params := anthropic.BetaMessageNewParams{
		Model:        cfg.Model,
		MaxTokens:    int64(req.MaxTokens),
		Messages:     msgs,
		OutputConfig: anthropic.BetaOutputConfigParam{Effort: anthropic.BetaOutputConfigEffort(cfg.Effort)},
	}
	if req.System != "" {
		params.System = []anthropic.BetaTextBlockParam{{Text: req.System}}
	}
	if official && fallbackModels[cfg.Model] {
		params.Betas = []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01}
		params.Fallbacks = anthropic.BetaFallbacksParamOfDefault()
	}

	stream := client.Beta.Messages.NewStreaming(ctx, params)
	defer stream.Close()
	var out strings.Builder
	model := cfg.Model
	refused := false
	for stream.Next() {
		switch ev := stream.Current().AsAny().(type) {
		case anthropic.BetaRawMessageStartEvent:
			if ev.Message.Model != "" {
				model = string(ev.Message.Model)
			}
		case anthropic.BetaRawContentBlockDeltaEvent:
			if d, ok := ev.Delta.AsAny().(anthropic.BetaTextDelta); ok {
				out.WriteString(d.Text)
				if onDelta != nil {
					onDelta(d.Text)
				}
			}
		case anthropic.BetaRawMessageDeltaEvent:
			if ev.Delta.StopReason == anthropic.BetaStopReasonRefusal {
				refused = true
			}
		}
	}
	if err := stream.Err(); err != nil {
		return Result{Text: out.String(), Model: model}, anthropicErr(err)
	}
	if refused {
		return Result{Text: out.String(), Model: model}, errors.New("模型拒绝回答这个请求")
	}
	return Result{Text: out.String(), Model: model}, nil
}

func anthropicErr(err error) error {
	var apiErr *anthropic.Error
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return errors.New("API Key 无效或没有权限")
		case http.StatusNotFound:
			return errors.New("模型不存在或接口地址不对")
		case http.StatusTooManyRequests:
			return errors.New("请求太频繁或额度不足，请稍后再试")
		}
		if apiErr.StatusCode >= 500 {
			return fmt.Errorf("模型服务暂时不可用（HTTP %d）", apiErr.StatusCode)
		}
		return fmt.Errorf("模型服务返回错误（HTTP %d）: %s", apiErr.StatusCode, clip(apiErr.Error(), 300))
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	return fmt.Errorf("连接模型服务失败: %w", err)
}

// ---------------------------------------------------------------- OpenAI-compatible

func (s *Service) streamOpenAI(ctx context.Context, cfg store.AISettings, req Request, onDelta func(string)) (Result, error) {
	type msg struct {
		Role    string `json:"role"`
		Content any    `json:"content"`
	}
	msgs := []msg{}
	if req.System != "" {
		msgs = append(msgs, msg{"system", req.System})
	}
	for _, m := range req.Messages {
		role := "user"
		if m.Role == "assistant" {
			role = "assistant"
		}
		if len(m.Images) > 0 && role == "user" {
			parts := make([]map[string]any, 0, len(m.Images)+1)
			for _, img := range m.Images {
				if img.Base64Data == "" {
					continue
				}
				mt := img.MediaType
				if mt == "" {
					mt = "image/jpeg"
				}
				parts = append(parts, map[string]any{
					"type": "image_url",
					"image_url": map[string]string{
						"url": fmt.Sprintf("data:%s;base64,%s", mt, img.Base64Data),
					},
				})
			}
			if m.Content != "" {
				parts = append(parts, map[string]any{"type": "text", "text": m.Content})
			}
			msgs = append(msgs, msg{role, parts})
		} else {
			msgs = append(msgs, msg{role, m.Content})
		}
	}
	body, _ := json.Marshal(map[string]any{"model": cfg.Model, "messages": msgs, "stream": true, "max_tokens": min(req.MaxTokens, 8192)})
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return Result{}, err
	}
	hr.Header.Set("Content-Type", "application/json")
	hr.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	hr.Header.Set("Accept", "text/event-stream")
	hc, err := s.httpClientFor(ctx, cfg.ViaProxy)
	if err != nil {
		return Result{}, err
	}
	resp, err := hc.Do(hr)
	if err != nil {
		return Result{}, fmt.Errorf("连接模型服务失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return Result{}, errors.New("API Key 无效或没有权限")
		case http.StatusNotFound:
			return Result{}, errors.New("模型不存在或接口地址不对（地址应以 /v1 之类的版本路径结尾）")
		}
		return Result{}, fmt.Errorf("模型服务返回错误（HTTP %d）: %s", resp.StatusCode, clip(string(raw), 300))
	}
	var out strings.Builder
	model := cfg.Model
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		var chunk struct {
			Model   string `json:"model"`
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(data), &chunk) != nil {
			continue
		}
		if chunk.Error != nil {
			return Result{Text: out.String(), Model: model}, errors.New("模型服务返回错误: " + chunk.Error.Message)
		}
		if chunk.Model != "" {
			model = chunk.Model
		}
		for _, c := range chunk.Choices {
			if c.Delta.Content != "" {
				out.WriteString(c.Delta.Content)
				if onDelta != nil {
					onDelta(c.Delta.Content)
				}
			}
		}
	}
	if err := sc.Err(); err != nil && ctx.Err() == nil {
		return Result{Text: out.String(), Model: model}, fmt.Errorf("读取模型输出失败: %w", err)
	}
	return Result{Text: out.String(), Model: model}, ctx.Err()
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// ---------------------------------------------------------------- SSE to the browser

// SSE writes a generation to the browser as server-sent events:
// {"delta": "..."} pieces, then {"done": true, "model": "..."} or {"error": "..."}.
type SSE struct {
	w http.ResponseWriter
	f http.Flusher
}

// StartSSE prepares w for streaming; it returns nil (after writing an error) when w cannot flush.
func StartSSE(w http.ResponseWriter) *SSE {
	f, ok := w.(http.Flusher)
	if !ok {
		httpx.WriteErr(w, http.StatusInternalServerError, errors.New("streaming unsupported"))
		return nil
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	f.Flush()
	return &SSE{w: w, f: f}
}

// Send writes one event.
func (e *SSE) Send(v any) {
	b, _ := json.Marshal(v)
	_, _ = fmt.Fprintf(e.w, "data: %s\n\n", b)
	e.f.Flush()
}

// Delta sends a piece of text.
func (e *SSE) Delta(s string) { e.Send(map[string]string{"delta": s}) }

// Finish sends the final event for a generation result.
func (e *SSE) Finish(res Result, err error) {
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		e.Send(map[string]string{"error": err.Error()})
		return
	}
	e.Send(map[string]any{"done": true, "model": res.Model})
}

// ---------------------------------------------------------------- HTTP

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.st.GetAISettings()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	cfg.APIKey, cfg.ASRAPIKey, cfg.TTSAPIKey = "", "", ""
	httpx.WriteJSON(w, http.StatusOK, cfg)
}

func (s *Service) handleSave(w http.ResponseWriter, r *http.Request) {
	var in struct {
		store.AISettings
		ClearKey bool `json:"clear_key"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, fmt.Errorf("请求格式错误: %w", err))
		return
	}
	cfg, err := s.st.SaveAISettings(in.AISettings, in.ClearKey)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	cfg.APIKey, cfg.ASRAPIKey, cfg.TTSAPIKey = "", "", ""
	httpx.WriteJSON(w, http.StatusOK, cfg)
}

// handleTest sends a tiny prompt with the saved settings.
func (s *Service) handleTest(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	start := time.Now()
	res, err := s.Stream(ctx, Request{Messages: []Message{{Role: "user", Content: "用一句话回复：连接正常。"}}, MaxTokens: 2000}, func(string) {})
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"reply": strings.TrimSpace(res.Text), "model": res.Model, "ms": time.Since(start).Milliseconds()})
}
