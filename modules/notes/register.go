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
	m.blobOpen = h.BlobChannel
	// 工作台由单一所有者使用。以宿主设备的稳定标识区分同域名下的不同数据目录，
	// 只返回笔记域派生标识，避免把设备名称、密码或会话材料发送给浏览器。
	if id, _ := h.DeviceInfo(); id != "" {
		m.offlineWorkspace = SyncDeterministicUUID5("notes-offline-workspace", id)
	}
	if bus := h.Bus(); bus != nil && m.st.publish == nil {
		m.st.SetPublisher(bus.Publish)
	}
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
	if b != nil {
		m.workbench = brokerEvidenceSearch{b}
	}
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
	if m.st.hooks.ValidateHost == nil && m.st.hooks.HostName == nil {
		// Publish targets reference deploy hosts weakly: validate new ones and show their names
		// through deploy.host_lookup.v1 (unknown when deploy is off).
		lookup := m.HostLookup
		m.st.hooks.ValidateHost = func(hostID string) error {
			_, err := lookup(hostID)
			return err
		}
		m.st.hooks.HostName = func(hostID string) string {
			name, _ := lookup(hostID)
			return name
		}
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
