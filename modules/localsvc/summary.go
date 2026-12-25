package localsvc

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/module"

	projectscontract "dashbord/modules/projects/contract"
)

// RefStatus is the state of a service addressed by kind/scope/ref rather than by local service ID.
type RefStatus struct {
	State     string // normalised State* constant
	Managed   bool
	ServiceID string
	Message   string
}

func normScope(s string) string {
	if s == "" {
		return "system"
	}
	return s
}

// StatusOfRef reports the state of a service whether or not it is in the local services list:
// managed services use the sampler snapshot, others are probed read-only through their provider.
func (m *Module) StatusOfRef(ctx context.Context, kind, scope, ref string) RefStatus {
	list, err := m.st.ListLocalServices()
	if err == nil {
		for i := range list {
			svc := &list[i]
			if svc.Kind != kind || svc.Ref != ref || normScope(svc.Scope) != normScope(scope) {
				continue
			}
			m.mu.RLock()
			snap, ok := m.snaps[svc.ID]
			m.mu.RUnlock()
			if ok {
				return RefStatus{State: snap.Status.State, Managed: true, ServiceID: svc.ID, Message: snap.Status.Error}
			}
			rs := m.probeRef(ctx, svc)
			rs.Managed, rs.ServiceID = true, svc.ID
			return rs
		}
	}
	return m.probeRef(ctx, &LocalService{Kind: kind, Scope: scope, Ref: ref, Name: ref})
}

func (m *Module) probeRef(ctx context.Context, svc *LocalService) RefStatus {
	p, ok := m.provider(svc.Kind)
	if !ok {
		return RefStatus{State: StateUnknown, Message: "不支持的服务类型: " + svc.Kind}
	}
	if !p.Available() {
		return RefStatus{State: StateUnknown, Message: svc.Kind + " 在本机不可用"}
	}
	st, err := p.Status(ctx, svc)
	if err != nil {
		return RefStatus{State: StateUnknown, Message: err.Error()}
	}
	return RefStatus{State: st.State, Message: st.Error}
}

const maxListedAlerts = 5

// Summary implements module.Summarizer.
func (m *Module) Summary(ctx context.Context) (module.Summary, error) {
	m.touch() // the workbench counts as UI activity: keep the sampler at its active interval
	snaps, err := m.snapshots(ctx)
	if err != nil {
		return module.Summary{}, err
	}
	var running, stopped, abnormal int
	var alerts []module.Alert
	extra := 0
	for _, s := range snaps {
		var sev module.Tone
		var what string
		switch s.Status.State {
		case StateRunning, StateStarting, StateStopping:
			running++
			continue
		case StateFailed:
			sev, what = module.ToneError, "运行失败"
		case StateNotFound:
			sev, what = module.ToneWarn, "找不到服务"
		case StateUnknown:
			sev, what = module.ToneWarn, "状态未知"
		default:
			stopped++
			continue
		}
		abnormal++
		if len(alerts) >= maxListedAlerts {
			extra++
			continue
		}
		alerts = append(alerts, module.Alert{
			ID: "local.svc." + s.ID, Severity: sev, Title: s.Name + " " + what, Detail: s.Status.Error,
			Link: &module.Link{Module: "local", Tab: "services", Ref: s.ID},
		})
	}
	if extra > 0 {
		alerts = append(alerts, module.Alert{
			ID: "local.svc.more", Severity: module.ToneWarn, Title: fmt.Sprintf("另有 %d 个服务异常", extra),
			Link: &module.Link{Module: "local", Tab: "services"},
		})
	}

	host := m.host(ctx)
	if host.DiskPct >= 90 {
		alerts = append(alerts, module.Alert{
			ID: "local.host.disk", Severity: module.ToneWarn, Title: fmt.Sprintf("本机磁盘已用 %.0f%%", host.DiskPct),
			Link: &module.Link{Module: "local", Tab: "overview"},
		})
	}

	parts := []string{fmt.Sprintf("%d 个服务", len(snaps))}
	if running > 0 {
		parts = append(parts, fmt.Sprintf("%d 运行中", running))
	}
	if abnormal > 0 {
		parts = append(parts, fmt.Sprintf("%d 异常", abnormal))
	}
	if alerts == nil {
		alerts = []module.Alert{}
	}
	return module.Summary{
		ModuleID: m.ID(),
		State:    module.StateFromAlerts(alerts),
		Headline: strings.Join(parts, " · "),
		Metrics: []module.Metric{
			{Key: "services", Label: "服务", Value: fmt.Sprintf("%d/%d", running, len(snaps)), Unit: "运行", Tone: toneIf(abnormal > 0, module.ToneWarn)},
			{Key: "cpu", Label: "CPU", Value: fmt.Sprintf("%.0f", host.CPU), Unit: "%", Tone: pctTone(host.CPU)},
			{Key: "mem", Label: "内存", Value: fmt.Sprintf("%.0f", host.MemPct), Unit: "%", Tone: pctTone(host.MemPct)},
			{Key: "disk", Label: "磁盘", Value: fmt.Sprintf("%.0f", host.DiskPct), Unit: "%", Tone: pctTone(host.DiskPct)},
		},
		Alerts:    alerts,
		UpdatedAt: time.Now(),
	}, nil
}

func toneIf(cond bool, t module.Tone) module.Tone {
	if cond {
		return t
	}
	return ""
}

func pctTone(p float64) module.Tone {
	switch {
	case p >= 90:
		return module.ToneError
	case p >= 75:
		return module.ToneWarn
	}
	return ""
}

// Manifest implements module.Describer.
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{ID: m.ID(), Title: "本机服务", Description: "本机服务与进程管理", Kind: module.KindBuiltin, Enabled: true, State: "ok",
		Subscribes: []string{projectscontract.EventDeleted}}
}

// stateClass folds transitional states so starting → running does not produce two events.
func stateClass(s string) string {
	switch s {
	case StateStarting:
		return StateRunning
	case StateStopping:
		return StateStopped
	}
	return s
}

var stateChangeText = map[string]struct{ sev, text string }{
	StateRunning:  {events.SeverityOK, "已启动"},
	StateStopped:  {events.SeverityWarn, "已停止"},
	StateFailed:   {events.SeverityError, "运行失败"},
	StateNotFound: {events.SeverityWarn, "找不到服务"},
	StateUnknown:  {events.SeverityWarn, "状态未知"},
}

// publishStateChange reports a managed service changing state between two samples.
func (m *Module) publishStateChange(svc *LocalService, from string, to Status) {
	if m.Events == nil || stateClass(from) == stateClass(to.State) {
		return
	}
	txt, ok := stateChangeText[stateClass(to.State)]
	if !ok {
		txt = stateChangeText[StateUnknown]
	}
	m.Events.Publish(events.Event{
		Type: TypeServiceState, Source: m.ID(), Severity: txt.sev,
		Summary: svc.Name + " " + txt.text, Detail: to.Error,
		Link:    &events.Link{Module: m.ID(), Tab: "services", Ref: svc.ID},
		Payload: ServiceState{ID: svc.ID, Name: svc.Name, From: from, To: to.State, Message: to.Error},
	})
}

// unitKinds are service kinds the OS knows by name, so they can be controlled without being managed.
var unitKinds = map[string]bool{"systemd": true, "launchd": true, "brew": true, "docker": true}

// refActions are the actions ControlRef accepts (no enable/disable: autostart stays the user's call).
var refActions = map[string]bool{"start": true, "stop": true, "restart": true}

// ControlRef starts, stops or restarts a service addressed by kind/scope/ref, whether or not it
// is in the local services list. Callers must restrict ref to services they are allowed to
// control (the connector manager only passes services an integration declares). Privileged
// operations use the same sudo mechanism as managed services and fail with ErrSudoRequired.
func (m *Module) ControlRef(ctx context.Context, kind, scope, ref, action string) (RefStatus, error) {
	if !refActions[action] {
		return RefStatus{}, fmt.Errorf("不支持的操作: %s", action)
	}
	svc := &LocalService{Kind: kind, Scope: scope, Ref: ref, Name: ref}
	managed := false
	if list, err := m.st.ListLocalServices(); err == nil {
		for i := range list {
			if list[i].Kind == kind && list[i].Ref == ref && normScope(list[i].Scope) == normScope(scope) {
				svc, managed = &list[i], true
				break
			}
		}
	}
	if !managed && !unitKinds[kind] {
		// Panel-run processes and attached PIDs only exist as managed services.
		return RefStatus{}, fmt.Errorf("%s 类型的服务需要先加入本机服务列表", kind)
	}
	p, ok := m.provider(kind)
	if !ok || !p.Available() {
		return RefStatus{}, fmt.Errorf("本机不支持 %s 类型的服务", kind)
	}
	if err := p.Control(ctx, svc, action); err != nil {
		return RefStatus{}, err
	}
	// Give the service a moment to transition before reporting the new state.
	select {
	case <-time.After(400 * time.Millisecond):
	case <-ctx.Done():
	}
	if managed {
		m.sampleOne(ctx, svc, nil) // refresh the snapshot (and publish the state change)
		m.kick()
	}
	return m.StatusOfRef(ctx, kind, scope, ref), nil
}
