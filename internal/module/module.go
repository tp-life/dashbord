// Package module re-exports the unified Workbench Host Kernel module contract
// (github.com/tp-life/dashbord/pkg/workbench/module) for Dashbord's built-in modules,
// while retaining Dashbord-specific PanelSettingsListener.
package module

import (
	"dashbord/internal/store"

	wbmodule "github.com/tp-life/dashbord/pkg/workbench/module"
)

// ErrModuleDisabled is returned by cross-module sinks or Broker Gate 1 when the target
// module has been disabled on this device via the feature switch.
var ErrModuleDisabled = wbmodule.ErrModuleDisabled

const (
	KindBuiltin   = wbmodule.KindBuiltin
	KindConnector = wbmodule.KindConnector
	KindPlugin    = wbmodule.KindPlugin
	KindSystem    = wbmodule.KindSystem
)

type (
	Lifecycle          = wbmodule.Lifecycle
	Module             = wbmodule.Module
	Migration          = wbmodule.Migration
	Migrator           = wbmodule.Migrator
	HomeBlockSpec      = wbmodule.HomeBlockSpec
	HomeContributor    = wbmodule.HomeContributor
	CapabilitySpec     = wbmodule.CapabilitySpec
	SlotSpec           = wbmodule.SlotSpec
	ConsumedCapability = wbmodule.ConsumedCapability
	SettingField       = wbmodule.SettingField
	SettingOption      = wbmodule.SettingOption
	SlotContribution   = wbmodule.SlotContribution
	PageSpec           = wbmodule.PageSpec
	Manifest           = wbmodule.Manifest
	Describer          = wbmodule.Describer
	ManifestProvider   = wbmodule.ManifestProvider
	RootMounter        = wbmodule.RootMounter
	UngatedMounter     = wbmodule.UngatedMounter
	APIHandlerAware    = wbmodule.APIHandlerAware
)

// PanelSettingsListener is optionally implemented by Dashbord modules that react to panel settings changes.
type PanelSettingsListener interface {
	OnPanelSettings(ps *store.PanelSettings)
}

// AutoInspectListener is optionally implemented by compiled modules (no access to the flagship
// store types) that follow the panel's auto-inspect interval (minutes, 0 = disabled).
type AutoInspectListener interface {
	OnAutoInspectMinutes(minutes int)
}

// Describe returns m's manifest, falling back to a builtin default and populating HomeBlocks
// automatically when m implements HomeContributor.
func Describe(m Module) Manifest {
	man := Manifest{ID: m.ID(), Title: m.ID(), Kind: KindBuiltin, Enabled: true, State: "ok"}
	if d, ok := m.(Describer); ok {
		man = d.Manifest()
		if man.ID == "" {
			man.ID = m.ID()
		}
	}
	if hc, ok := m.(HomeContributor); ok && len(man.HomeBlocks) == 0 {
		man.HomeBlocks = hc.HomeBlocks()
	}
	return man
}
