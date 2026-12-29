// 部署主机通过独立的进程内能力对外协作，避免节点匹配拿到可拨号凭据。
package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/hostkit/model"
)

const (
	connectorTargetV1 = "deploy.connector_target.v1"
	sshTargetV1       = "deploy.ssh_target.v1"
	hostLinksV1       = "deploy.host_links.v1"
)

// sshTarget 接收 ctx（请求上下文）、caller（总线身份）及 arg（原生主机引用和仅检查标记）。
// 仅远程访问可以取得临时拨号参数。检查模式只返回布尔值，权限、引用或仓储异常均返回错误。
// 单次解析沿用主机仓储的只读路径，不持有跨模块事务，凭据不会通过 JSON 或事件发送。
func (s *Server) sshTarget(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	if !caller.Internal || caller.Kind != module.KindBuiltin || caller.ID != "remote_access" {
		return nil, broker.ErrCapabilityDenied
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	q, ok := arg.(struct {
		HostID    string
		CheckOnly bool
	})
	id := strings.TrimSpace(q.HostID)
	if !ok || id == "" || model.IsLocalHostID(id) {
		return nil, errors.New("请选择远端主机")
	}
	h, err := s.Store.GetHost(id)
	if err != nil {
		return nil, err
	}
	if q.CheckOnly {
		return true, nil
	}
	return h.Connection(), nil
}

// hostLinks 接收 ctx（请求上下文）、caller（组网连接器身份）和 arg（空请求）。
// 返回只含匹配字段的 JSON 字节。只读列表容忍并发编辑，下一次刷新重新匹配，无需加锁或开启写事务。
// 非授权请求、取消、查询和编码失败均返回错误，不返回部分主机档案。
func (s *Server) hostLinks(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	if !caller.Internal || caller.Kind != module.KindBuiltin || caller.ID != "connectors" {
		return nil, broker.ErrCapabilityDenied
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if arg != nil {
		return nil, errors.New("主机关联查询不接受参数")
	}
	hosts, err := s.Store.ListHosts()
	if err != nil {
		return nil, err
	}
	type link struct {
		ID           string   `json:"id"`
		Name         string   `json:"name"`
		Host         string   `json:"host"`
		TailscaleIPs []string `json:"tailscale_ips"`
	}
	refs := make([]link, len(hosts))
	for i, h := range hosts {
		refs[i] = link{h.ID, h.Name, h.Host, h.TailscaleIPs}
	}
	return json.Marshal(refs)
}

// connectorTarget 接收 ctx（请求上下文）、caller（内置连接器管理器身份）和 arg（原生主机标识）。
// 返回名称、地址、平台和连接版本，拒绝无权、本机、缺失或格式无效的请求。查询不持有跨网络事务。
// 版本只用于当前进程判断复用，包含沿途主机和密钥引用的变动，不包含密码、私钥或指纹回调。
func (s *Server) connectorTarget(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	if !caller.Internal || caller.Kind != module.KindBuiltin || caller.ID != "connectors" {
		return nil, broker.ErrCapabilityDenied
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	q, ok := arg.(struct{ HostID string })
	id := strings.TrimSpace(q.HostID)
	if !ok || id == "" || model.IsLocalHostID(id) {
		return nil, errors.New("请选择远端主机")
	}
	h, err := s.Store.GetHost(id)
	if err != nil {
		return nil, err
	}
	var revision strings.Builder
	target := h.Connection()
	for _, hop := range append([]*model.Host{target}, target.JumpChain...) {
		if hop != nil {
			fmt.Fprintf(&revision, "%q:%d:%q:%q:%q:%v:%q:%d|", hop.Host, hop.Port, hop.Username, hop.AuthType, hop.JumpHostID, hop.ViaProxy, hop.SSHKeyID, hop.UpdatedAt.UnixNano())
		}
	}
	return struct {
		Name, Address, Revision string
		Darwin                  bool
	}{h.Name, h.Host, revision.String(), h.IsDarwin()}, nil
}
