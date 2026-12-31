package connector

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	wbconnector "github.com/tp-life/workbench/connector"

	"dashbord/internal/events"
	"dashbord/internal/httpx"
	"dashbord/modules/hostkit/cmdkit"
)

// TypeConnectorService is published after a declared service was started/stopped from the panel.
const TypeConnectorService = "connector.service"

// ServiceController starts, stops or restarts a local service (provided by the local services
// module, wired in main). The manager only ever passes services an integration declares.
type ServiceController = wbconnector.ServiceController

// SetServiceController installs the controller; without one, the service endpoint is unavailable.
func (m *Manager) SetServiceController(c ServiceController) {
	m.mu.Lock()
	m.control = c
	m.mu.Unlock()
}

var serviceActions = map[string]string{"start": "启动", "stop": "停止", "restart": "重启"}

const serviceControlTimeout = 90 * time.Second

// ControlService runs action on the declared service ref of integration id. It is independent of
// whether the integration is enabled: disabling never stops the tool, this is the explicit way to.
func (m *Manager) ControlService(ctx context.Context, id, ref, action string) (ServiceRuntime, error) {
	in, ok := m.byID[id]
	if !ok {
		return ServiceRuntime{}, errUnknownIntegration
	}
	label, ok := serviceActions[action]
	if !ok {
		return ServiceRuntime{}, errors.New("action 必须是 start / stop / restart")
	}
	var target *ServiceRef
	for _, s := range in.Spec().Services {
		if s.Ref == ref {
			s := s
			target = &s
			break
		}
	}
	if target == nil {
		return ServiceRuntime{}, errUndeclaredService
	}
	m.mu.RLock()
	ctl := m.control
	m.mu.RUnlock()
	if ctl == nil {
		return ServiceRuntime{}, errors.New("本机服务模块不可用，无法控制服务")
	}

	cctx, cancel := context.WithTimeout(ctx, serviceControlTimeout)
	defer cancel()
	res, err := ctl(cctx, *target, action)
	res.ServiceRef = *target
	m.invalidateRuntime(id)

	title := in.Spec().Title
	ev := events.Event{Type: TypeConnectorService, Source: id, Link: &events.Link{Module: id}}
	if err != nil {
		ev.Severity, ev.Summary, ev.Detail = events.SeverityError, label+" "+target.Ref+" 失败（"+title+"）", err.Error()
	} else {
		ev.Severity, ev.Summary = events.SeverityOK, "已"+label+" "+target.Ref+"（"+title+"）"
	}
	m.bus.Publish(ev)
	return res, err
}

var (
	errUnknownIntegration = errors.New("未知的外部工具")
	errUndeclaredService  = errors.New("该服务不属于这个外部工具，不能从这里控制")
)

func (m *Manager) handleService(w http.ResponseWriter, r *http.Request) {
	in := m.integration(w, r)
	if in == nil {
		return
	}
	var body struct {
		Ref    string `json:"ref"`
		Action string `json:"action"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
		httpx.WriteJSON(w, http.StatusBadRequest, map[string]any{"error": "请求格式不正确"})
		return
	}
	res, err := m.ControlService(r.Context(), in.ID(), body.Ref, body.Action)
	if err != nil {
		code := http.StatusBadRequest
		switch {
		case errors.Is(err, cmdkit.ErrSudoRequired):
			code = http.StatusForbidden
		case errors.Is(err, errUndeclaredService):
			code = http.StatusForbidden
		}
		httpx.WriteJSON(w, code, map[string]any{"error": err.Error(), "sudo_required": errors.Is(err, cmdkit.ErrSudoRequired)})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"service": res, "runtime": m.Runtime(r.Context(), in.ID())})
}

// StopRisker is optionally implemented by integrations whose service, when stopped, can disrupt
// the machine (for example cut its network). StopRisk returns "" when no risk is known; it is only
// called while one of the declared services is running, right before the user confirms a stop.
type StopRisker interface {
	StopRisk(ctx context.Context) string
}

const stopRiskTimeout = 3 * time.Second

// StopRisk returns the integration's stop warning ("" when unknown or none). Errors and slow tools
// yield "": the warning is advisory and must never block the dialog.
func (m *Manager) StopRisk(ctx context.Context, id string) string {
	sr, ok := m.byID[id].(StopRisker)
	if !ok {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, stopRiskTimeout)
	defer cancel()
	ch := make(chan string, 1)
	go func() {
		defer func() {
			if recover() != nil {
				ch <- ""
			}
		}()
		ch <- sr.StopRisk(ctx)
	}()
	select {
	case s := <-ch:
		if ctx.Err() != nil {
			return "" // answered only because the deadline passed
		}
		return s
	case <-ctx.Done():
		return ""
	}
}

// handleRuntime reports one integration's runtime state, plus its stop warning while running
// (used by the disable / enable confirmation).
func (m *Manager) handleRuntime(w http.ResponseWriter, r *http.Request) {
	in := m.integration(w, r)
	if in == nil {
		return
	}
	rt := m.Runtime(r.Context(), in.ID())
	risk := ""
	if rt.State == RuntimeRunning {
		risk = m.StopRisk(r.Context(), in.ID())
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"runtime": rt, "stop_risk": risk})
}

// handleStates lists every integration with attach and runtime state (for the settings dialog).
func (m *Manager) handleStates(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"states": m.States(r.Context())})
}
