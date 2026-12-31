// 项目提供名称、检出目录和关联资格三个只读协议。各自只接受指定内置调用者的进程内消息。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/projects/contract"
)

const projectNamesV1 = "projects.names.v1"

// provideLocalRefs 接收已就绪的内核总线 b（*broker.Broker），注册本机只读投影，无返回值。
// 通用 HTTP 调用允许面板指定 caller_id，因此不能仅用 Internal 鉴别进程内模块。这些能力都不提供 HTTP 处理器。
// 能力标识取自模块声明，声明遗漏由 MustCapability 在注册阶段报告。
func (m *Module) provideLocalRefs(b *broker.Broker) {
	man := m.Manifest()
	_ = b.ProvideWithLocal(m.ID(), man.MustCapability(localBindingV1), nil, m.localBinding)
	_ = b.ProvideWithLocal(m.ID(), man.MustCapability(contract.LocalRefsV1.ID), nil, m.localCheckouts)
	_ = b.ProvideWithLocal(m.ID(), man.MustCapability(projectNamesV1), nil, m.projectNames)
}

// localCheckouts 接收 ctx（context.Context）、caller（broker.Caller）与 arg（any，JSON 消息）。
// 只允许内置源码阅读模块获取本机目录。按标识查询未命中时返回空列表，错误或取消时不发部分结果。
// 只读查询仅读取目录与展示所需字段，不解密部署凭据或脚本，也不在游标持锁期间调用外部模块。
func (m *Module) localCheckouts(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	if !caller.Internal || caller.Kind != module.KindBuiltin || caller.ID != "codelab" || !m.sourceAllowed(false) {
		return nil, broker.ErrCapabilityDenied
	}
	raw, ok := arg.(json.RawMessage)
	var req *contract.LocalRefsReq
	if !ok || json.Unmarshal(raw, &req) != nil || req == nil || req.ID != strings.TrimSpace(req.ID) {
		return nil, errors.New("本机项目查询参数无效")
	}
	query := "SELECT id,name,local_dir FROM projects_live_items"
	var args []any
	if req.ChoicesOnly {
		// 选择器只需要已绑定目录的项目名称。不要把其他项目路径送给消费者，也不逐个访问磁盘。
		if req.ID != "" {
			return nil, errors.New("项目选项查询不能同时指定目录标识")
		}
		query = "SELECT id,name,'' FROM projects_live_items WHERE trim(local_dir)<>''"
	} else if req.ID != "" {
		query += " WHERE id=?"
		args = append(args, req.ID)
	}
	query += " ORDER BY created_at DESC,id"
	rows, err := m.st.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	reply := contract.LocalRefs{Projects: []contract.LocalRef{}}
	for rows.Next() {
		var item contract.LocalRef
		if err := rows.Scan(&item.ID, &item.Name, &item.LocalDir); err != nil {
			return nil, err
		}
		// 同步元数据可能保留用户目录简写，只在本机端口解析，绝对路径不会写回便携数据。
		item.LocalDir = expandHome(item.LocalDir)
		reply.Projects = append(reply.Projects, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// 授权在读取目录期间撤销时，不能把刚得到的本机路径交给调用方。
	if !m.sourceAllowed(false) || ctx.Err() != nil {
		return nil, broker.ErrCapabilityDenied
	}
	return json.Marshal(reply)
}

// projectNames 接收 ctx（context.Context）、caller（broker.Caller）与 arg（any，含 ids 的 JSON 消息）。
// 只返回素材请求范围内的稳定标识及名称。失效引用不返回，越权、空批次、超限、数据库错误均拒绝。
// 每批最多 256 项，单条只读语句按主键匹配，无需长事务和写锁，路径、账号和脚本不会离开项目模块。
func (m *Module) projectNames(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	if !caller.Internal || caller.Kind != module.KindBuiltin || caller.ID != "assets" {
		return nil, broker.ErrCapabilityDenied
	}
	raw, ok := arg.(json.RawMessage)
	var req struct {
		IDs []string `json:"ids"`
	}
	if !ok || json.Unmarshal(raw, &req) != nil || len(req.IDs) == 0 || len(req.IDs) > 256 {
		return nil, errors.New("项目名称查询需要 1 到 256 个标识")
	}
	args := make([]any, len(req.IDs))
	for i, id := range req.IDs {
		if strings.TrimSpace(id) == "" {
			return nil, errors.New("项目标识不能为空")
		}
		args[i] = id
	}
	// 仅根据数量生成占位符，业务标识全部经参数绑定，重复标识自然合并。
	query := "SELECT id,name FROM projects_live_items WHERE id IN (?" + strings.Repeat(",?", len(args)-1) + ")"
	rows, err := m.st.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := make(map[string]string, len(args))
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		names[id] = name
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return json.Marshal(map[string]map[string]string{"names": names})
}

// localBindingV1 是项目对本机服务公开的单标识核对能力，不提供仓库路径、命令或授权材料。
const localBindingV1 = "projects.local_binding.v1"

// localBinding 接收 ctx（请求上下文）、caller（宿主认证身份）、arg（原生 JSON），返回标识与可绑定标记。
// 单条只读语句仅查询当前可见项目，无需写锁。权限、格式、查询或编码错误均不授予新关联。
func (m *Module) localBinding(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	if !caller.Internal || caller.Kind != module.KindBuiltin || caller.ID != "local" {
		return nil, broker.ErrCapabilityDenied
	}
	raw, ok := arg.(json.RawMessage)
	var req struct {
		ID string `json:"project_id"`
	}
	if !ok || json.Unmarshal(raw, &req) != nil || req.ID == "" || strings.TrimSpace(req.ID) != req.ID {
		return nil, errors.New("本机服务关联缺少有效项目标识")
	}
	var available bool
	err := m.st.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM projects_live_items WHERE id=?)", req.ID).Scan(&available)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"project_id": req.ID, "available": available})
}
