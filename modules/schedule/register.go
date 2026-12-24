package schedule

import "github.com/tp-life/workbench/host"

var _ host.Registrar = (*Module)(nil)

// Register implements host.Registrar: schedule takes its event bus, broker, AI service and the
// per-device module switches (which sibling sources the planner reads) from the host and publishes
// its capabilities. A module built with New(wb, bus, brk) has already registered them.
func (m *Module) Register(h host.Context) error {
	m.Events = h.Bus()
	m.subscribeWeakRefs(h.Bus())
	if svc := h.AI(); svc != nil {
		m.AI = svc
	}
	m.FeatureEnabled = h.ModuleEnabled
	if m.Broker == nil {
		m.Broker = h.Broker()
		m.RegisterCapabilities(h.Broker())
	}
	return nil
}
