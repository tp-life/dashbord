package integrations

import (
	"context"

	"dashbord/internal/connector"
	"github.com/tp-life/dashbord/modules/localsvc"
)

// RuntimeProbe adapts the local services module into the connector manager's runtime probe:
// integrations declare the services that run them, and their state is read through localsvc
// whether or not the user added them to the local services list.
func RuntimeProbe(local *localsvc.Module) connector.RuntimeProbe {
	return func(ctx context.Context, ref connector.ServiceRef) connector.ServiceRuntime {
		rs := local.StatusOfRef(ctx, ref.Kind, ref.Scope, ref.Ref)
		return connector.ServiceRuntime{ServiceRef: ref, State: runtimeState(rs.State), Managed: rs.Managed, ServiceID: rs.ServiceID, Message: rs.Message}
	}
}

func runtimeState(s string) string {
	switch s {
	case localsvc.StateRunning, localsvc.StateStarting:
		return connector.RuntimeRunning
	case localsvc.StateStopped, localsvc.StateStopping:
		return connector.RuntimeStopped
	case localsvc.StateFailed:
		return connector.RuntimeFailed
	case localsvc.StateNotFound:
		return connector.RuntimeNotInstalled
	}
	return connector.RuntimeUnknown
}

// ServiceController adapts the local services module into the connector manager's controller.
func ServiceController(local *localsvc.Module) connector.ServiceController {
	return func(ctx context.Context, ref connector.ServiceRef, action string) (connector.ServiceRuntime, error) {
		rs, err := local.ControlRef(ctx, ref.Kind, ref.Scope, ref.Ref, action)
		if err != nil {
			return connector.ServiceRuntime{ServiceRef: ref, State: connector.RuntimeUnknown}, err
		}
		return connector.ServiceRuntime{ServiceRef: ref, State: runtimeState(rs.State), Managed: rs.Managed, ServiceID: rs.ServiceID, Message: rs.Message}, nil
	}
}
