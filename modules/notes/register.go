package notes

import (
	"context"
	"errors"

	"github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/host"
	"github.com/tp-life/workbench/objstore"

	"dashbord/modules/notes/contract"
)

// capPrivateNet is the host capability allowing outbound requests to private addresses.
const capPrivateNet = "net.private"

var _ host.Registrar = (*Module)(nil)

// Register implements host.Registrar: notes takes its platform services (event bus, capability
// broker, AI, object storage, feature and capability state) from the host and publishes its
// capabilities. Cross-module bridges a host still injects (calendar, market, warnings …) are left
// untouched.
func (m *Module) Register(h host.Context) error {
	m.Events = h.Bus()
	if svc := h.AI(); svc != nil {
		m.AI = kernelLLM{svc: svc}
	}
	m.ObjectStoreFactory = func(cfg ObjectStoreConfig) (ObjectStoreClient, error) {
		c, err := h.ObjectStore(objstore.Config{
			Endpoint: cfg.Endpoint, Region: cfg.Region, Bucket: cfg.Bucket,
			AccessKey: cfg.AccessKey, SecretKey: cfg.SecretKey,
			PathStyle: cfg.PathStyle, PublicACL: cfg.PublicACL, PublicBase: cfg.PublicBase,
		})
		if err != nil {
			return nil, err
		}
		return c, nil
	}
	m.IsEnabled = func() bool { return h.ModuleEnabled(contract.ModuleID) }
	if caps := h.Capabilities(); caps != nil {
		m.PublicOnly = func() bool { return !caps.Available(capPrivateNet) }
	}
	m.RegisterCapabilities(h.Broker())
	return nil
}

// kernelLLM is DiagramLLM over the kernel's shared AI service.
type kernelLLM struct{ svc *ai.Service }

func (a kernelLLM) Configured() bool { return a.svc != nil && a.svc.Configured() }

func (a kernelLLM) Complete(ctx context.Context, systemPrompt, userPrompt string) (string, string, error) {
	if a.svc == nil {
		return "", "", errors.New("未配置 AI 服务")
	}
	res, err := a.svc.Stream(ctx, ai.Request{System: systemPrompt, Messages: []ai.Message{{Role: "user", Content: userPrompt}}, MaxTokens: 4096}, nil)
	if err != nil {
		return "", "", err
	}
	return res.Text, res.Model, nil
}
