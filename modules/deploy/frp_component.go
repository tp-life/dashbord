// 主机组件面板保留巡检事实，通过当前宿主的穿透能力查询可用操作与执行结果。
package deploy

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/tp-life/workbench/broker"

	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/hostkit/sshkit"
)

// componentReply 只包含组件展示所需路径、服务名和当前命令输出，不含穿透配置或凭据。
type componentReply struct {
	ClientService string `json:"frpc_service"`
	ClientConfig  string `json:"frpc_config"`
	ServerConfig  string `json:"frps_config"`
	Output        string `json:"output"`
}

// frpComponent 用 ctx（调用上下文）、client（仅控制时提供的连接）、q（按版本约定的意图）调用本机原生能力。
// 返回组件摘要或缺席、权限、执行及格式错误。连接由主机面板借用归还，提供者不得长期保存。
func (s *Server) frpComponent(ctx context.Context, client *sshkit.Client, q map[string]any) (componentReply, error) {
	var reply componentReply
	if s.bus == nil {
		return reply, broker.ErrCapabilityUnavailable
	}
	raw, err := json.Marshal(q)
	if err != nil {
		return reply, err
	}
	arg := struct {
		Data   json.RawMessage
		Client *sshkit.Client
	}{raw, client}
	res, err := s.bus.CallLocal(ctx, broker.BuiltinCaller(s.ID()), frpComponentV1, arg)
	if err != nil {
		return reply, err
	}
	data, ok := res.([]byte)
	if !ok || json.Unmarshal(data, &reply) != nil {
		return reply, errors.New("穿透组件回执无效")
	}
	return reply, nil
}

const frpProbeV1 = "frp.host_probe.v1"

// probeFRP 接收 ctx（巡检上下文）和 client（借用的远程连接），返回服务端、客户端状态及能力错误。
// 两个状态都必须明确标记是否安装，防止空对象、超大回执或不兼容的新版本误清除已知状态。
func (s *Server) probeFRP(ctx context.Context, client *sshkit.Client) (deploymodel.ComponentStatus, deploymodel.ComponentStatus, error) {
	var empty deploymodel.ComponentStatus
	if s.bus == nil {
		return empty, empty, broker.ErrCapabilityUnavailable
	}
	raw, err := s.bus.CallLocal(ctx, broker.BuiltinCaller(s.ID()), frpProbeV1, client)
	if err != nil {
		return empty, empty, err
	}
	data, ok := raw.([]byte)
	type status struct {
		Installed *bool  `json:"installed"`
		Running   *bool  `json:"running"`
		Managed   *bool  `json:"managed"`
		Version   string `json:"version"`
		Summary   string `json:"summary"`
	}
	var reply struct {
		Server status `json:"frps"`
		Client status `json:"frpc"`
	}
	if !ok || len(data) > 16384 || json.Unmarshal(data, &reply) != nil {
		return empty, empty, errors.New("穿透巡检回执无效")
	}
	for _, v := range []status{reply.Server, reply.Client} {
		if v.Installed == nil || v.Running == nil || v.Managed == nil {
			return empty, empty, errors.New("穿透巡检状态缺失")
		}
	}
	// 接收已校验的组件状态，转换为本模块的只读展示值，无错误。
	convert := func(v status) deploymodel.ComponentStatus {
		return deploymodel.ComponentStatus{Installed: *v.Installed, Running: *v.Running, Managed: *v.Managed, Version: v.Version, Summary: v.Summary}
	}
	return convert(reply.Server), convert(reply.Client), nil
}
