package rss

import (
	"context"
	"errors"
	"strings"

	"github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/apitokens"
	"github.com/tp-life/workbench/host"

	collectcontract "dashbord/modules/collect/contract"
)

// capPrivateNet is the host capability allowing outbound requests to private addresses.
const capPrivateNet = "net.private"

var _ host.Registrar = (*Module)(nil)

// Register implements host.Registrar: rss takes its platform services (event bus, capability
// broker, AI with speech-to-text, API tokens, proxy routing, capability state) from the host and
// publishes its capabilities. Notes are written through notes.create.v1 on the broker.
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
			res, err := collectcontract.RSSSourcesV1.Invoke(context.Background(), b, m.ID(), collectcontract.RSSSourcesReq{})
			if err != nil {
				if _, _, _, registered := b.LookupCapability(collectcontract.RSSSourcesV1.ID); !registered {
					return nil, nil // no 收藏 in this host: nothing to keep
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
