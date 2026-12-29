// 项目批次操作只核对引用状态。当前设备的服务、账号和笔记可见性均不属于便携项目批次。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/tp-life/workbench/broker"
)

const localProjectImpactV1 = "local.project_impact.v1"

// projectReferences 仅供当前操作展示。未核实和确实没有关联分开表示，不向浏览器返回账号或笔记标识。
type projectReferences struct {
	Note     string         `json:"note"`
	Account  string         `json:"account"`
	Services *serviceCounts `json:"services"`
}

// serviceCounts 是本机服务提供者的计数投影。重建和运行可重叠，不与部署实例相加。
type serviceCounts struct {
	Total    int `json:"total"`
	Running  int `json:"running"`
	Unknown  int `json:"unknown"`
	Building int `json:"building"`
}

// accountPresenceV1 是宿主账号库可提供的最小只读端口。预览和关联校验均不应加载访问令牌。
type accountPresenceV1 interface {
	// GitAccountExistsV1 按 ctx（上下文）和 id（账号标识）返回是否存在及查询错误。
	GitAccountExistsV1(ctx context.Context, id string) (bool, error)
}

// accountExists 接收 ctx（context.Context）和 id（string，非内置账号），返回存在标记或能力、查询错误。
// 旗舰只查询宿主拥有的账号，独立版只查询自己的账号。单条只读语句无需事务或写锁。
func (s *Store) accountExists(ctx context.Context, id string) (bool, error) {
	if owner := s.hooks.GitAccounts; owner != nil {
		lookup, ok := owner.(accountPresenceV1)
		if !ok {
			// 老宿主未提供最小查询能力时，不能回退到解密完整账号，也不能查错本地独立库。
			return false, broker.ErrCapabilityUnavailable
		}
		return lookup.GitAccountExistsV1(ctx, id)
	}
	var found bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM projects_git_accounts WHERE id=?)", id).Scan(&found)
	return found, err
}

// serviceSummary 按 ctx（请求上下文）和 id（项目标识）返回本机服务统计，未授权、缺席或响应无效时返回 nil。
// 不获取服务清单或调用控制端口。逐项验证计数存在，拒绝负值、越界、空字段和来自其他项目的响应。
func (m *Module) serviceSummary(ctx context.Context, id string) *serviceCounts {
	if m.Broker == nil || id == "" {
		return nil
	}
	raw, err := json.Marshal(map[string]string{"project_id": id})
	if err != nil {
		return nil
	}
	result, err := m.Broker.CallLocal(ctx, broker.BuiltinCaller(m.ID()), localProjectImpactV1, json.RawMessage(raw))
	data, ok := result.([]byte)
	var reply struct {
		ProjectID string `json:"project_id"`
		Total     *int   `json:"total"`
		Running   *int   `json:"running"`
		Unknown   *int   `json:"unknown"`
		Building  *int   `json:"building"`
	}
	if err != nil || !ok || json.Unmarshal(data, &reply) != nil || reply.ProjectID != id ||
		reply.Total == nil || reply.Running == nil || reply.Unknown == nil || reply.Building == nil {
		return nil
	}
	stats := serviceCounts{Total: *reply.Total, Running: *reply.Running, Unknown: *reply.Unknown, Building: *reply.Building}
	if stats.Total < 0 || stats.Running < 0 || stats.Running > stats.Total ||
		stats.Unknown < 0 || stats.Unknown > stats.Total-stats.Running ||
		stats.Building < 0 || stats.Building > stats.Total {
		return nil
	}
	return &stats
}

// referenceImpact 接收 ctx（请求上下文）和 scope（projectScope，已释放数据库连接的范围快照），返回引用状态。
// 所有可选查询共享两秒上限，不自动重试。失败只降级对应提示，不推断目标已删除，不阻止恢复或代为解绑。
func (m *Module) referenceImpact(ctx context.Context, scope projectScope) projectReferences {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out := projectReferences{Note: "unlinked", Account: "unlinked"}
	switch scope.AccountID {
	case "":
	case BuiltinGitHubAccountID:
		// 默认账号是本机偏好，不能把内置选择解释为该设备已登录。
		out.Account = "builtin"
	default:
		found, err := m.st.accountExists(ctx, scope.AccountID)
		switch {
		case err != nil:
			out.Account = "unavailable"
		case !found:
			out.Account = "missing"
		default:
			out.Account = "available"
		}
	}
	out.Services = m.serviceSummary(ctx, scope.ID)
	if scope.NoteID != "" {
		_, err := m.lookupNote(ctx, noteLookup{ID: scope.NoteID})
		switch {
		case err == nil:
			out.Note = "available"
		case errors.Is(err, errDraftNoteDenied):
			out.Note = "denied"
		case errors.Is(err, errDraftNoteMissing):
			out.Note = "missing"
		default:
			out.Note = "unavailable"
		}
	}
	return out
}
