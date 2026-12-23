package deploy

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/deploy/contract"
	"dashbord/modules/hostkit/hostcaps"
	"dashbord/modules/hostkit/sshkit"
)

// hostDialTimeout bounds deploy.host_dial.v1's SSH handshake.
const hostDialTimeout = 15 * time.Second

// RegisterCapabilities publishes deploy's compiled-only infrastructure capabilities
// (`deploy.ensure_caddy.v1`, `deploy.upsert_wildcard_dns.v1`, `deploy.detect_project.v1`,
// `deploy.host_dial.v1`, see hostkit/hostcaps) and `deploy.host_lookup.v1`, so sibling modules
// (frp, projects, notes) reach them through the broker instead of host wiring.
func (s *Server) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}

	_ = b.ProvideWithLocal(
		contract.ModuleID,
		module.CapabilitySpec{
			ID:          hostcaps.EnsureCaddyV1,
			Title:       "远端主机自动检测与安装 Caddy",
			Description: "通过托管 SSH 会话在目标主机检测并按需初始化 Caddy 反向代理（仅限编译期受信任模块）",
			Effect:      "privileged",
			Visibility:  "compiled_only",
		},
		nil,
		func(ctx context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(hostcaps.EnsureCaddyArg)
			if !ok {
				return nil, errors.New("invalid EnsureCaddyArg")
			}
			return nil, s.EnsureCaddy(ctx, req.Client, req.Emit)
		},
	)

	_ = b.ProvideWithLocal(
		contract.ModuleID,
		module.CapabilitySpec{
			ID:          hostcaps.UpsertWildcardDNSV1,
			Title:       "自动配置 Cloudflare 泛解析记录",
			Description: "为部署主机或 FRP 穿透节点写入 Cloudflare DNS 解析记录（仅限编译期受信任模块）",
			Effect:      "write",
			Visibility:  "compiled_only",
		},
		nil,
		func(ctx context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(hostcaps.UpsertWildcardDNSArg)
			if !ok {
				return nil, errors.New("invalid UpsertWildcardDNSArg")
			}
			return nil, s.UpsertWildcardDNS(ctx, req.Host, req.Client, req.Name, req.Override, req.Emit)
		},
	)

	_ = b.ProvideWithLocal(
		contract.ModuleID,
		module.CapabilitySpec{
			ID:          hostcaps.DetectProjectV1,
			Title:       "推断本地目录或单文件构建与部署配置",
			Description: "分析本地仓库或构建产物目录的服务类型、框架、默认构建命令与产物映射（仅限编译期项目模块调用）",
			Effect:      "read",
			Visibility:  "compiled_only",
		},
		nil,
		func(_ context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(hostcaps.DetectProjectArg)
			if !ok {
				return nil, errors.New("invalid DetectProjectArg")
			}
			var d DetectedProject
			if req.DirOnly {
				d = DetectLocalProject(req.Path)
			} else {
				var err error
				d, err = DetectLocalPath(req.Path)
				if err != nil {
					return nil, err
				}
			}
			return hostcaps.DetectedProject{
				Name:                d.Name,
				Slug:                d.Slug,
				ServiceType:         d.ServiceType,
				Framework:           d.Framework,
				BuildCommand:        d.BuildCommand,
				ArtifactMappings:    d.ArtifactMappings,
				DefaultExecStart:    d.DefaultExecStart,
				PostExtractCmd:      d.PostExtractCmd,
				DefaultRemoteDir:    d.DefaultRemoteDir,
				DefaultDockerConfig: d.DefaultDockerConfig,
			}, nil
		},
	)

	_ = contract.HostLookupV1.Provide(b, contract.ModuleID, module.CapabilitySpec{
		Title:       "按 ID 读取机器名称",
		Description: "把部署机器 ID 解析为显示名称（笔记发布到远端主机时展示目标）",
		Effect:      "read",
		Visibility:  "compiled_only",
	}, func(_ context.Context, _ broker.Caller, req contract.HostLookupReq) (contract.HostLookupRes, error) {
		h, err := s.Store.GetHost(strings.TrimSpace(req.ID))
		if err != nil || h == nil {
			return contract.HostLookupRes{}, nil
		}
		return contract.HostLookupRes{Found: true, Name: h.Name}, nil
	})

	_ = b.ProvideWithLocal(
		contract.ModuleID,
		module.CapabilitySpec{
			ID:          hostcaps.HostDialV1,
			Title:       "建立到部署机器的 SSH 会话",
			Description: "按机器 ID 打开托管 SSH 连接（凭据不出部署模块；仅限编译期受信任模块，调用方负责关闭）",
			Effect:      "write", // not "privileged": publishing notes to a host is allowed in server mode

			Visibility: "compiled_only",
		},
		nil,
		func(ctx context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(hostcaps.HostDialArg)
			if !ok {
				return nil, errors.New("invalid HostDialArg")
			}
			h, err := s.Store.GetHost(strings.TrimSpace(req.HostID))
			if err != nil {
				return nil, err
			}
			return sshkit.DialContext(ctx, h, hostDialTimeout)
		},
	)
}
