// Package broker embeds the standalone Workbench Host Kernel CapabilityBroker
// (github.com/tp-life/dashbord/pkg/workbench/broker) and attaches Dashbord-specific
// typed domain adapters (adapters.go / adapters_extended.go).
package broker

import (
	"net/http"

	wbbroker "github.com/tp-life/dashbord/pkg/workbench/broker"
)

const (
	MaxCallDepth   = wbbroker.MaxCallDepth
	DefaultTimeout = wbbroker.DefaultTimeout
	MaxTimeout     = wbbroker.MaxTimeout
)

var (
	ErrCapabilityUnavailable = wbbroker.ErrCapabilityUnavailable
	ErrCapabilityDenied      = wbbroker.ErrCapabilityDenied
	ErrCapabilityCycle       = wbbroker.ErrCapabilityCycle
	ErrCapabilityTimeout     = wbbroker.ErrCapabilityTimeout

	CapIDPattern = wbbroker.CapIDPattern
)

type (
	Caller             = wbbroker.Caller
	HandlerFunc        = wbbroker.HandlerFunc
	LocalHandlerFunc   = wbbroker.LocalHandlerFunc
	RegisteredSlot     = wbbroker.RegisteredSlot
	RegisteredSlotItem = wbbroker.RegisteredSlotItem
	CapabilityStatus   = wbbroker.CapabilityStatus
	SlotTopologyItem   = wbbroker.SlotTopologyItem
)

// ValidCapabilityID reports whether id matches <module>.<domain_action>.v<N>.
func ValidCapabilityID(id string) bool {
	return wbbroker.ValidCapabilityID(id)
}

// WriteBrokerError maps Broker sentinel errors to standard HTTP status codes.
func WriteBrokerError(w http.ResponseWriter, err error) {
	wbbroker.WriteBrokerError(w, err)
}

// Broker embeds the standalone Workbench Host Kernel *wbbroker.Broker so all kernel methods
// (Provide, ProvideWithLocal, Call, CallLocal, DeclareConsumer, RegisterSlot, ContributeSlot,
// LookupCapability, ListCapabilities, ListSlotTopology, ListSlots, Mount) are promoted directly,
// while allowing Dashbord-specific adapter factory methods to be defined in this package.
type Broker struct {
	*wbbroker.Broker
}

func New(
	moduleEnabled func(id string) bool,
	allowPrivExec func() bool,
	hostCapCheck ...func(hostCap string) error,
) *Broker {
	return &Broker{
		Broker: wbbroker.New(moduleEnabled, allowPrivExec, hostCapCheck...),
	}
}
