// 主机面板只发出组件意图，平台脚本、卸载保护及配置清理由穿透模块决定。
package frp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	frpkit "dashbord/modules/frp/kit"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
)

// componentRequest 是穿透模块接受的主机操作。只有查询展示信息时信任调用方的平台提示。
type componentRequest struct {
	Op      string `json:"op"`
	Name    string `json:"name"`
	Action  string `json:"action"`
	Confirm bool   `json:"confirm"`
	Darwin  bool   `json:"darwin"`
}

// hostComponent 在 ctx（请求上下文）内校验 caller（宿主身份）与 arg（JSON 意图和原生连接）。
// 返回展示信息或命令输出的 JSON 字节。身份、操作、运行或清理失败时返回错误，不接受任意脚本。
func (m *Module) hostComponent(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	if !caller.Internal || caller.ID != "deploy" || caller.Kind != module.KindBuiltin {
		return nil, broker.ErrCapabilityDenied
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a, ok := arg.(struct {
		Data   json.RawMessage
		Client *sshkit.Client
	})
	var q componentRequest
	if !ok || json.Unmarshal(a.Data, &q) != nil {
		return nil, errors.New("穿透组件请求无效")
	}
	if q.Op == "describe" {
		service := "frpc.service"
		if q.Darwin {
			service = frpkit.LaunchdLabel("frpc")
		}
		return json.Marshal(map[string]string{"frps_config": frpkit.FrpsConfig, "frpc_config": frpkit.FrpcConfig, "frpc_service": service})
	}
	if q.Op != "control" || a.Client == nil || a.Client.Host() == nil {
		return nil, errors.New("缺少远端主机连接")
	}
	hostID := a.Client.Host().ID
	if strings.TrimSpace(hostID) == "" || model.IsLocalHostID(hostID) {
		return nil, errors.New("本机不能作为远端穿透组件目标")
	}
	script, err := q.script(sshkit.IsDarwinHost(a.Client))
	if err != nil {
		return nil, err
	}
	// 与穿透管理页使用相同的卸载限制。先拒绝仍在使用的服务和仅接管的实例，防止先停机再发现依赖。
	if q.Action == "uninstall" && q.Name == "frps" {
		if err := m.st.checkServerUninstall(hostID); err != nil {
			return nil, err
		}
	}
	out, err := a.Client.RunSudoStream(ctx, script, nil)
	if err != nil {
		return nil, fmt.Errorf("执行组件 %s %s 失败: %w %s", q.Name, q.Action, err, strings.TrimSpace(out))
	}
	if q.Action == "uninstall" {
		// 仅在远端确认卸载后清理本模块记录。保留仍有客户端的服务端，避免删除本机隧道依赖。
		if err := m.st.forgetComponent(hostID, q.Name); err != nil {
			return nil, fmt.Errorf("远端已卸载，本地记录清理失败: %w", err)
		}
	}
	m.emitChanged("远端穿透组件已变更")
	return json.Marshal(map[string]string{"output": out})
}

// script 按 darwin（实际主机平台）和已解析的组件意图返回平台命令。未知动作、未确认卸载和不支持的平台返回错误。
func (q componentRequest) script(darwin bool) (string, error) {
	if q.Name != "frpc" && q.Name != "frps" {
		return "", errors.New("未知穿透组件")
	}
	if q.Name == "frps" && darwin {
		return "", errors.New("macOS 暂不支持 frps")
	}
	switch q.Action {
	case "uninstall":
		if !q.Confirm {
			return "", errors.New("卸载组件需要明确确认 (confirm=true)")
		}
		return frpkit.RenderUninstallScript(q.Name, darwin), nil
	case "start", "stop", "restart":
		if q.Name == "frpc" {
			return frpkit.ClientControlScript(q.Action, darwin)
		}
		return fmt.Sprintf("systemctl %s frps", q.Action), nil
	default:
		return "", errors.New("不支持的穿透操作")
	}
}

// checkServerUninstall 接收 hostID（远端主机标识），返回接管保护、客户端引用或查询错误。
// 无登记时允许清理巡检发现的残留组件。只读预检不跨 SSH 持有事务，实际删除时再次检查引用。
func (s *Store) checkServerUninstall(hostID string) error {
	srv, err := s.queryGetFrpServerByHost(hostID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !srv.Managed {
		return errors.New("接管的服务端只能解除登记，不能远端卸载")
	}
	n, err := s.CountFrpClients(srv.ID)
	if err != nil {
		return err
	}
	if n > 0 {
		return fmt.Errorf("还有 %d 个客户端连接到该服务端，请先删除这些客户端", n)
	}
	return nil
}

// forgetComponent 按 hostID（远端主机标识）与 name（组件名）解除已卸载组件的记录，返回数据库错误。
// 客户端和隧道由仓储事务一起删除。服务端只在没有客户端时原子删除，重复调用不产生额外墓碑。
func (s *Store) forgetComponent(hostID, name string) error {
	switch name {
	case "frpc":
		cli, err := s.queryGetFrpClientByHost(hostID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return s.DeleteFrpClient(cli.ID)
	case "frps":
		return s.deleteUnusedServer(hostID)
	default:
		return errors.New("未知穿透组件")
	}
}
