// 导师沿用宿主 AI 服务的加密设置、模型和本机代理。普通流式入口会重新选路，不能绑定预览，
// 因而一次性调用使用冻结配置的非流式接口，禁用重定向、自动回退和供应商 SDK 的隐式重试。
package infrastructure

import (
	"bytes"
	"context"
	"crypto/sha256"
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"encoding/json"
	"errors"
	"github.com/tp-life/workbench/ai"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// HostTutor 只读宿主配置，不保存密钥或生成结果，也不更改其他功能共享的客户端。
type HostTutor struct{ Service *ai.Service }

// configuration 无参数，返回当前请求所需的配置快照、可展示路由及校验错误。预览只显示站点，路径可能含私密租户标识。
func (h HostTutor) configuration() (ai.Settings, application.TutorRoute, error) {
	var route application.TutorRoute
	if h.Service == nil {
		return ai.Settings{}, route, ai.ErrNotConfigured
	}
	cfg, err := h.Service.Settings()
	if err != nil || cfg.APIKey == "" || cfg.Model == "" || cfg.Provider != ai.ProviderOpenAI && cfg.Provider != ai.ProviderAnthropic {
		return ai.Settings{}, route, ai.ErrNotConfigured
	}
	if cfg.Provider == ai.ProviderAnthropic && cfg.BaseURL == "" {
		cfg.BaseURL = "https://api.anthropic.com"
	}
	u, err := url.Parse(cfg.BaseURL)
	if err != nil || u.Hostname() == "" || u.Scheme != "https" && u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return ai.Settings{}, route, errors.New("请检查宿主模型服务地址，导师不接受带登录信息、查询参数或片段的地址")
	}
	// 仅比较服务器内存摘要。更换密钥、代理开关、服务路径或模型都需重新预览，不将摘要暴露到浏览器或调用历史。
	raw, err := json.Marshal([]any{cfg.Provider, cfg.BaseURL, cfg.Model, cfg.APIKey, cfg.ViaProxy, cfg.Effort})
	if err != nil {
		return ai.Settings{}, route, err
	}
	route = application.TutorRoute{Provider: cfg.Provider, Site: u.Scheme + "://" + u.Host, Model: cfg.Model, Proxy: cfg.ViaProxy, Fingerprint: sha256.Sum256(raw)}
	return cfg, route, nil
}

// Destination 无参数，返回当前目的地和配置错误。此步骤不连接模型或触发代理网络访问。
func (h HostTutor) Destination() (application.TutorRoute, error) {
	_, r, err := h.configuration()
	return r, err
}

// Generate 接收取消上下文、已核验路由及提示，只向同一目的地提交一次，返回文本与用量。响应异常交由用例统一转为待核对状态。
func (h HostTutor) Generate(ctx context.Context, route application.TutorRoute, p domain.TutorPrompt) (application.TutorCompletion, error) {
	var zero application.TutorCompletion
	cfg, current, err := h.configuration()
	if err != nil || route.HostRoute() != current {
		return zero, errors.New("模型配置已更改")
	}
	if p.Speech {
		return zero, errors.New("语音不能使用对话接口")
	}
	client, err := tutorClient(ctx, h.Service, cfg.ViaProxy)
	if err != nil {
		return zero, err
	}
	endpoint := strings.TrimRight(cfg.BaseURL, "/")
	messages := []ai.Message{{Role: "user", Content: p.User}}
	// 用途模型已经过本轮预览和额度核对。即使服务端拒绝该名称，也不能改用宿主默认模型重试。
	body := map[string]any{"model": route.Model, "max_tokens": p.Limit, "stream": false}
	if cfg.Provider == ai.ProviderAnthropic {
		endpoint = strings.TrimSuffix(endpoint, "/v1") + "/v1/messages"
		body["system"] = p.System
	} else {
		endpoint += "/chat/completions"
		messages = append([]ai.Message{{Role: "system", Content: p.System}}, messages...)
	}
	body["messages"] = messages
	buf, err := json.Marshal(body)
	if err != nil {
		return zero, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(buf))
	if err != nil {
		return zero, errors.New("模型地址不可用")
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.Provider == ai.ProviderAnthropic {
		req.Header.Set("x-api-key", cfg.APIKey)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else {
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}
	// 代理解析可能等待，发出请求前最后检查一次路由。之后只使用冻结的同一份配置，禁止跨模型尝试。
	if final, err := h.Destination(); err != nil || final != route.HostRoute() {
		return zero, errors.New("预览路由已失效")
	}
	if err := application.CheckTutorSend(ctx); err != nil {
		return zero, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return zero, errors.New("未取得服务回执")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return zero, errors.New("服务未返回成功状态")
	}
	// 限制供应商响应大小，避免异常大包占满内存。只接收纯文字，不执行工具调用或解析远程资源。
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	if err != nil || len(data) > 1<<20 {
		return zero, errors.New("模型响应不完整")
	}
	var response struct {
		Choices []struct {
			Message ai.Message `json:"message"`
			Finish  string     `json:"finish_reason"`
		} `json:"choices"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Stop  string `json:"stop_reason"`
		Usage struct {
			Prompt     int `json:"prompt_tokens"`
			Completion int `json:"completion_tokens"`
			Input      int `json:"input_tokens"`
			Output     int `json:"output_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(data, &response) != nil {
		return zero, errors.New("模型回执不可识别")
	}
	if cfg.Provider == ai.ProviderAnthropic {
		if response.Stop != "end_turn" && response.Stop != "stop_sequence" {
			return zero, errors.New("模型未正常结束")
		}
		var text strings.Builder
		for _, c := range response.Content {
			if c.Type == "text" {
				text.WriteString(c.Text)
			}
		}
		return application.TutorCompletion{Text: text.String(), Input: response.Usage.Input, Output: response.Usage.Output}, nil
	}
	if len(response.Choices) != 1 || response.Choices[0].Finish != "stop" {
		return zero, errors.New("模型未正常结束")
	}
	return application.TutorCompletion{Text: response.Choices[0].Message.Content, Input: response.Usage.Prompt, Output: response.Usage.Completion}, nil
}

// tutorClient 接收取消上下文、宿主服务与预览时的代理开关，返回一次性客户端或代理不可用错误。
// 禁用连接复用以避免闲置连接触发重试，重定向回调只返回首个响应，确保数据只发送一次。
func tutorClient(ctx context.Context, service *ai.Service, viaProxy bool) (*http.Client, error) {
	tr := &http.Transport{DisableKeepAlives: true}
	if viaProxy {
		if service.ProxyResolver == nil {
			return nil, errors.New("缺少本机代理")
		}
		address, err := service.ProxyResolver(ctx)
		if err != nil || strings.TrimSpace(address) == "" {
			return nil, errors.New("本机代理不可用")
		}
		if !strings.Contains(address, "://") {
			address = "http://" + address
		}
		u, err := url.Parse(address)
		if err != nil || u.Host == "" {
			return nil, errors.New("代理地址无效")
		}
		tr.Proxy = http.ProxyURL(u)
	}
	// 不能让 307、308 将原文和授权头发往预览以外的站点。超时由应用层统一控制，代理故障也不尝试直连。
	return &http.Client{Transport: tr, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}, nil
}
