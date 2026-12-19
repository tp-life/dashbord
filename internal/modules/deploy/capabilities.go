package deploy

import (
	"context"
	"errors"

	"dashbord/internal/broker"
	"dashbord/internal/module"
)

// RegisterCapabilities publishes deploy's compiled-only infrastructure capabilities (`deploy.ensure_caddy.v1`,
// `deploy.upsert_wildcard_dns.v1`) so frp invokes them via CapabilityBroker with Gate 2 & Gate 4 protection.
func (s *Server) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}

	_ = b.ProvideWithLocal(
		"deploy",
		module.CapabilitySpec{
			ID:          "deploy.ensure_caddy.v1",
			Title:       "远端主机自动检测与安装 Caddy",
			Description: "通过托管 SSH 会话在目标主机检测并按需初始化 Caddy 反向代理（仅限编译期受信任模块）",
			Effect:      "privileged",
			Visibility:  "compiled_only",
		},
		nil,
		func(ctx context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(broker.EnsureCaddyLocalArg)
			if !ok {
				return nil, errors.New("invalid EnsureCaddyLocalArg")
			}
			return nil, s.EnsureCaddy(ctx, req.Client, req.Emit)
		},
	)

	_ = b.ProvideWithLocal(
		"deploy",
		module.CapabilitySpec{
			ID:          "deploy.upsert_wildcard_dns.v1",
			Title:       "自动配置 Cloudflare 泛解析记录",
			Description: "为部署主机或 FRP 穿透节点写入 Cloudflare DNS 解析记录（仅限编译期受信任模块）",
			Effect:      "write",
			Visibility:  "compiled_only",
		},
		nil,
		func(ctx context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(broker.UpsertWildcardDNSLocalArg)
			if !ok {
				return nil, errors.New("invalid UpsertWildcardDNSLocalArg")
			}
			return nil, s.UpsertWildcardDNS(ctx, req.Host, req.Client, req.Name, req.Override, req.Emit)
		},
	)
}
