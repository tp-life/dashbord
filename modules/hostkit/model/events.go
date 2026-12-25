package model

// Event payloads published by the deploy module and consumed by flagship integrations
// (internal/events aliases them so subscribers' type assertions keep working).

const (
	TypeHeadscaleInstalled = "headscale.installed"
	TypeNodeDeployed       = "node.deployed"
)

// HeadscaleInstalled is published by the deploy module after a successful Headscale install.
type HeadscaleInstalled struct {
	HostID         string `json:"host_id"`
	HostName       string `json:"host_name"`
	Domain         string `json:"domain"`
	ServerURL      string `json:"server_url"`
	MagicDNSSuffix string `json:"magic_dns_suffix,omitempty"`
	User           string `json:"user,omitempty"` // initial user created by the install, if any
}

// NodeDeployed is published after a self-hosted proxy node was installed on a host.
type NodeDeployed struct {
	HostID    string `json:"host_id"`
	HostName  string `json:"host_name"`
	Name      string `json:"name"`
	Protocol  string `json:"protocol"`
	ShareLink string `json:"-"` // contains credentials; never logged or serialized
}
