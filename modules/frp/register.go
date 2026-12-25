package frp

import (
	"context"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/host"

	deploycontract "dashbord/modules/deploy/contract"
	"dashbord/modules/hostkit/eventx"
	"dashbord/modules/hostkit/hostcaps"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
	localcontract "dashbord/modules/localsvc/contract"
)

// capLocalFrpc is the host capability allowing frpc to run on this machine.
const capLocalFrpc = "frp.local"

var _ host.Registrar = (*Module)(nil)

// Register implements host.Registrar: frp takes the event bus and the local-frpc capability from the
// host, runs and lists the local frpc unit through 本机服务 (local.* capabilities unless a LocalServices was
// given), and reaches deploy's Caddy installer and Cloudflare DNS writer through the broker
// (deploy.ensure_caddy.v1 / deploy.upsert_wildcard_dns.v1, see hostkit/hostcaps).
func (m *Module) Register(h host.Context) error {
	m.Bus = h.Bus()
	// A deleted deploy host takes its frp server / client records with it.
	eventx.Subscribe(h.Bus(), deploycontract.EventHostDeleted, m.ID(), func(_ context.Context, p deploycontract.HostDeletedEvent) (string, error) {
		m.st.DeleteFrpByHost(p.HostID)
		return "", nil
	})
	if caps := h.Capabilities(); caps != nil {
		m.LocalAllowed = func() error { return caps.Check(capLocalFrpc) }
	}
	b := h.Broker()
	if m.st.HostName == nil {
		// Host names come from deploy (deploy.host_lookup.v1); empty when deploy is off.
		m.st.HostName = func(hostID string) string {
			if hostID == "" {
				return ""
			}
			res, err := deploycontract.HostLookupV1.Invoke(context.Background(), b, m.ID(), deploycontract.HostLookupReq{ID: hostID})
			if err != nil || !res.Found {
				return ""
			}
			return res.Name
		}
	}
	if _, none := m.local.(noLocal); none || m.local == nil {
		m.local = brokerLocal{b: b, caller: m.ID()}
	}
	m.EnsureCaddy = func(ctx context.Context, client *sshkit.Client, emit func(string)) error {
		return hostcaps.EnsureCaddy(ctx, b, m.ID(), hostcaps.EnsureCaddyArg{Client: client, Emit: emit})
	}
	m.UpsertWildcardDNS = func(ctx context.Context, hm *model.Host, client *sshkit.Client, name, override string, emit func(string)) error {
		return hostcaps.UpsertWildcardDNS(ctx, b, m.ID(), hostcaps.UpsertWildcardDNSArg{Host: hm, Client: client, Name: name, Override: override, Emit: emit})
	}
	return nil
}

// brokerLocal is LocalServices over localsvc's capabilities.
type brokerLocal struct {
	b      *broker.Broker
	caller string
}

func (l brokerLocal) StatusOfRef(ctx context.Context, kind, scope, ref string) localcontract.RefStatus {
	st, err := localcontract.RefStatusV1.Invoke(ctx, l.b, l.caller, localcontract.ServiceRef{Kind: kind, Scope: scope, Ref: ref})
	if err != nil {
		return localcontract.RefStatus{State: localcontract.StateUnknown, Message: err.Error()}
	}
	return st
}

func (l brokerLocal) ControlRef(ctx context.Context, kind, scope, ref, action string) (localcontract.RefStatus, error) {
	return localcontract.ControlRefV1.Invoke(ctx, l.b, l.caller, localcontract.ControlReq{
		ServiceRef: localcontract.ServiceRef{Kind: kind, Scope: scope, Ref: ref}, Action: action,
	})
}

func (l brokerLocal) EnsureListed(ctx context.Context, reg localcontract.Registration) error {
	_, err := localcontract.RegisterV1.Invoke(ctx, l.b, l.caller, reg)
	return err
}

func (l brokerLocal) Unlist(ctx context.Context, ref localcontract.ServiceRef) error {
	_, err := localcontract.UnregisterV1.Invoke(ctx, l.b, l.caller, ref)
	return err
}

// noLocal is LocalServices before Register (or without 本机服务): nothing runs locally.
type noLocal struct{}

func (noLocal) StatusOfRef(context.Context, string, string, string) localcontract.RefStatus {
	return localcontract.RefStatus{State: localcontract.StateUnknown}
}

func (noLocal) ControlRef(context.Context, string, string, string, string) (localcontract.RefStatus, error) {
	return localcontract.RefStatus{}, broker.ErrCapabilityUnavailable
}

func (noLocal) EnsureListed(context.Context, localcontract.Registration) error { return nil }

func (noLocal) Unlist(context.Context, localcontract.ServiceRef) error { return nil }
