// 阅读只通过已声明的公开能力与可选来源协作，能力不可用时保留本模块操作。
package rss

import (
	"context"
	"errors"
	"strings"

	"github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/apitokens"
	"github.com/tp-life/workbench/host"
)

// capPrivateNet is the host capability allowing outbound requests to private addresses.
const capPrivateNet = "net.private"

var _ host.Registrar = (*Module)(nil)

// Register 接收宿主上下文，装配可选能力并返回注册错误。后台清理须区分未安装收藏与暂时读取失败。
func (m *Module) Register(h host.Context) error {
	m.Events = h.Bus()
	m.Broker = h.Broker()
	if svc := h.AI(); svc != nil {
		m.AI = kernelLLM{svc: svc}
	}
	if svc := h.Tokens(); svc != nil {
		m.Tokens = kernelTokens{svc: svc}
	}
	m.ProxyResolver = h.ProxyResolver()
	if caps := h.Capabilities(); caps != nil {
		m.PublicOnly = func() bool { return !caps.Available(capPrivateNet) }
	}
	if b := h.Broker(); b != nil && m.st.CollectedSources == nil {
		m.st.CollectedSources = func() (map[string]bool, error) {
			res, err := savedRSSSourcesV1.Invoke(context.Background(), b, m.ID(), savedRSSSourcesReq{})
			if err != nil {
				if _, _, _, registered := b.LookupCapability(savedRSSSourcesV1.ID); !registered {
					return nil, nil // 仅当宿主未注册该能力时，才按没有收藏来源处理。
				}
				return nil, err
			}
			out := make(map[string]bool, len(res.Sources))
			for _, src := range res.Sources {
				out[src] = true
			}
			return out, nil
		}
	}
	m.RegisterCapabilities(h.Broker())
	return nil
}

// kernelTokens verifies inbound push tokens with the kernel's API token service.
type kernelTokens struct{ svc *apitokens.Service }

func (t kernelTokens) VerifyAPIToken(rawToken, scope string) error {
	_, err := t.svc.Verify(strings.TrimSpace(rawToken), scope)
	if errors.Is(err, apitokens.ErrScope) {
		return ErrTokenScope
	}
	return err
}

// kernelLLM is LLMStreamer over the kernel's shared AI service (chat and speech-to-text).
type kernelLLM struct{ svc *ai.Service }

func (a kernelLLM) Configured() bool { return a.svc != nil && a.svc.Configured() }

func (a kernelLLM) Stream(ctx context.Context, req LLMRequest, onDelta func(string)) (LLMResult, error) {
	if a.svc == nil {
		return LLMResult{}, ErrAINotConfigured
	}
	msgs := make([]ai.Message, len(req.Messages))
	for i, msg := range req.Messages {
		msgs[i] = ai.Message{Role: msg.Role, Content: msg.Content}
	}
	res, err := a.svc.Stream(ctx, ai.Request{System: req.System, MaxTokens: req.MaxTokens, Messages: msgs}, onDelta)
	if err != nil {
		return LLMResult{}, err
	}
	return LLMResult{Text: res.Text, Model: res.Model}, nil
}

func (a kernelLLM) ASRConfigured() bool { return a.svc != nil && a.svc.ASRConfigured() }

func (a kernelLLM) TranscribeFile(ctx context.Context, path, lang string) ([]ASRSegment, string, error) {
	if a.svc == nil {
		return nil, "", ErrASRNotConfigured
	}
	segs, outLang, err := a.svc.TranscribeFile(ctx, path, lang)
	if err != nil {
		if errors.Is(err, ai.ErrASRNotConfigured) {
			return nil, "", ErrASRNotConfigured
		}
		return nil, "", err
	}
	out := make([]ASRSegment, len(segs))
	for i, s := range segs {
		out[i] = ASRSegment{Start: s.Start, End: s.End, Text: s.Text}
	}
	return out, outLang, nil
}
