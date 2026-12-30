// 项目只提交本页已经持有的稳定标识。标题授权归笔记所有者，项目只检查消息完整性和关联是否仍在。
package projects

import (
	"context"
	"encoding/json"

	"github.com/tp-life/workbench/broker"
)

// knowledgeHeaders 接收 ctx（当前请求）与 ids（本页已关联的互异标识），返回按标识索引的只读标题和整批可用性。
// 旧协议、未装配、超时或错项时整批不显示标题。有效响应允许缺项，不能由缺项推断页面已删除。
func (m *Module) knowledgeHeaders(ctx context.Context, ids []string) (map[string]*ProjectNoteNode, bool) {
	if len(ids) == 0 {
		return nil, true
	}
	if m.Broker == nil || len(ids) > 25 {
		return nil, false
	}
	raw, err := json.Marshal(map[string][]string{"headers": ids})
	if err != nil {
		return nil, false
	}
	// 本地能力总线不自动限制耗时。仅约束标题读取，超时后仍需核对项目，允许用户解除失效引用。
	readCtx, cancel := context.WithTimeout(ctx, broker.DefaultTimeout)
	defer cancel()
	result, err := m.Broker.CallLocal(readCtx, broker.BuiltinCaller(m.ID()), capNotesSubtreeV1, json.RawMessage(raw))
	data, ok := result.([]byte)
	var reply struct {
		Headers []ProjectNoteNode `json:"headers"`
	}
	if err != nil || readCtx.Err() != nil || !ok || !decodeProjectMessage(data, &reply) || reply.Headers == nil || len(reply.Headers) > len(ids) {
		return nil, false
	}
	allowed := make(map[string]bool, len(ids))
	for _, id := range ids {
		allowed[id] = true
	}
	out := make(map[string]*ProjectNoteNode, len(reply.Headers))
	for i := range reply.Headers {
		item := &reply.Headers[i]
		// 标题只能属于本页，不能捎带父级或展开子目录。顺序以项目的关联游标为准，不采用对方的返回次序。
		if !allowed[item.ID] || out[item.ID] != nil || item.Depth != 0 || item.ParentID != "" || item.UpdatedAt.IsZero() {
			return nil, false
		}
		out[item.ID] = item
	}
	return out, true
}
