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
// capabilities. Embedded calendar / market / warning / collect cards, 素材中心 uploads and publishing
// to deploy hosts go through those modules' capabilities (see host_bridges.go) unless a host
// injected its own bridge.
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
	b := h.Broker()
	if m.Calendar == nil {
		m.Calendar = brokerCalendar{b}
	}
	if m.Market == nil {
		m.Market = brokerMarket{b}
	}
	if m.Warnings == nil {
		m.Warnings = brokerWarnings{b}
	}
	if m.Collect == nil {
		m.Collect = brokerCollect{b}
	}
	if m.AssetSourceBridge == nil {
		m.AssetSourceBridge = brokerAssets{b}
	}
	if m.HostLookup == nil {
		m.HostLookup = hostLookup(b)
	}
	if m.HostDial == nil {
		m.HostDial = hostDial(b)
	}
	m.RegisterCapabilities(b)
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
