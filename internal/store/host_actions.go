package store

import (
	hostmodel "github.com/tp-life/dashbord/modules/hostkit/model"
)

// GetHostActionsSettings returns prefs along with current connector enabled states and effective visibility.
func (s *Store) GetHostActionsSettings() (*HostActionsSettings, error) {
	prefs, err := s.DeployStore().GetHostActionsPrefs()
	if err != nil {
		return nil, err
	}
	connStates := make(map[string]bool, 2)
	for _, id := range []string{"tailscale", "proxyd"} {
		if c, err := s.GetConnector(id); err == nil && c != nil {
			connStates[id] = c.Enabled
		}
	}
	return &HostActionsSettings{
		Prefs:               prefs,
		ConnectorStates:     connStates,
		EffectiveExtensions: ResolveHostExtensionVisibility(prefs, connStates),
	}, nil
}

// Host quick-action preference types live in modules/hostkit/model; the preferences themselves are
// stored and synced by the deploy module (modules/deploy/store).
type (
	HostActionsPrefs    = hostmodel.HostActionsPrefs
	HostActionsSettings = hostmodel.HostActionsSettings
)

var (
	HostExtensionKeys       = hostmodel.HostExtensionKeys
	HostExtensionConnectors = hostmodel.HostExtensionConnectors
	KnownHostBuiltinActions = hostmodel.KnownHostBuiltinActions
)

func DefaultHostActionsPrefs() HostActionsPrefs { return hostmodel.DefaultHostActionsPrefs() }
func NormalizeHostActionsPrefs(in HostActionsPrefs) HostActionsPrefs {
	return hostmodel.NormalizeHostActionsPrefs(in)
}
func ResolveHostExtensionVisibility(prefs HostActionsPrefs, connectorStates map[string]bool) map[string]bool {
	return hostmodel.ResolveHostExtensionVisibility(prefs, connectorStates)
}
