// 聚合工具的入口授权只覆盖查询操作，结果中的每个实体仍按其所属模块校验。
package toolregistry

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"dashbord/internal/refs"
	"dashbord/internal/search"
	"dashbord/modules/hostkit/safetext"
	"github.com/tp-life/workbench/broker"
)

// publicCaller 接收已通过注册表授权的能力 ID（string），返回仅有该能力授权的外部调用者，无异常。
// system 和 builtin 身份都会被视为受信任调用者，仅清空 Internal 不足以收回权限。
func publicCaller(id string) broker.Caller {
	return broker.Caller{ID: "toolregistry", Kind: "connector", Grants: []string{"cap:" + id}}
}

// aggregate 接收上下文、能力总线、调用身份、能力标识与 JSON 参数，返回经过授权过滤的聚合值。
// 权限不足、参数错误、提供方异常或返回类型变化时拒绝返回原始内容。
func (r *Registry) aggregate(ctx context.Context, b *broker.Broker, call CallContext, id string, raw json.RawMessage) (any, error) {
	var disabled map[string]bool
	if call.Channel == "mcp" {
		disabled = r.disabledModulesSet()
	}
	// allowed 根据模块标识（string）返回当前调用能否读取实体，无异常。禁用项优先于全局授权。
	allowed := func(mod string) bool {
		mod = strings.TrimSpace(mod)
		return mod != "" && r.isModuleAvailable(mod, disabled) && (call.Channel != "mcp" || MCPAllowed(call.Scopes, ToolSpec{Module: mod, Risk: RiskRead, MCPExposed: true}))
	}
	if id == refs.BacklinksV1.ID {
		var req refs.CapabilityReq
		if json.Unmarshal(raw, &req) != nil || !allowed(req.Module) {
			return nil, &CodedError{Code: ErrCodePermission, Message: "无权查看该模块的关联"}
		}
	}
	v, err := b.Call(search.WithVisibility(ctx, allowed), publicCaller(id), id, raw)
	if err != nil {
		return nil, err
	}
	switch res := v.(type) {
	case search.SearchResponse:
		hits := make([]search.SearchHit, 0, len(res.Hits))
		for _, h := range res.Hits {
			if h.Locked || !allowed(h.Entity.Module) {
				continue
			}
			if h.Entity.Module == "projects" {
				// 搜索摘要可能已截断，不能对不完整的凭据行做二次判断。详情走项目工具。
				h.Title = safetext.Clean(h.Title)
				h.Subtitle = ""
				h.Tags = nil
			}
			hits = append(hits, h)
		}
		res.Hits = hits
		return res, nil
	case refs.RelatedResponse:
		// filter 输入关联项列表，返回已授权的副本，无异常。边上的上下文可能来自任一端，不能直接外发。
		filter := func(items []refs.RelatedItem) []refs.RelatedItem {
			out := make([]refs.RelatedItem, 0, len(items))
			for _, item := range items {
				if item.Locked || item.Missing || !allowed(item.Entity.Module) {
					continue
				}
				if res.Entity.Module == "projects" || item.Entity.Module == "projects" {
					item.Title = safetext.Clean(item.Title)
					item.Context = ""
					item.Subtitle = ""
				}
				out = append(out, item)
			}
			return out
		}
		res.Inbound = filter(res.Inbound)
		res.Outbound = filter(res.Outbound)
		return res, nil
	default:
		return nil, errors.New("无法核对聚合结果权限")
	}
}
