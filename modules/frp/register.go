package frp

import (
	"context"

	"github.com/tp-life/workbench/host"

	"dashbord/modules/hostkit/hostcaps"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
)

// capLocalFrpc is the host capability allowing frpc to run on this machine.
const capLocalFrpc = "frp.local"

var _ host.Registrar = (*Module)(nil)

// Register implements host.Registrar: frp takes the event bus and the local-frpc capability from the
// host, and reaches deploy's Caddy installer and Cloudflare DNS writer through the broker
// (deploy.ensure_caddy.v1 / deploy.upsert_wildcard_dns.v1, see hostkit/hostcaps).
func (m *Module) Register(h host.Context) error {
	m.Bus = h.Bus()
	if caps := h.Capabilities(); caps != nil {
		m.LocalAllowed = func() error { return caps.Check(capLocalFrpc) }
	}
	b := h.Broker()
	m.EnsureCaddy = func(ctx context.Context, client *sshkit.Client, emit func(string)) error {
		return hostcaps.EnsureCaddy(ctx, b, m.ID(), hostcaps.EnsureCaddyArg{Client: client, Emit: emit})
	}
	m.UpsertWildcardDNS = func(ctx context.Context, hm *model.Host, client *sshkit.Client, name, override string, emit func(string)) error {
		return hostcaps.UpsertWildcardDNS(ctx, b, m.ID(), hostcaps.UpsertWildcardDNSArg{Host: hm, Client: client, Name: name, Override: override, Emit: emit})
	}
	return nil
}
