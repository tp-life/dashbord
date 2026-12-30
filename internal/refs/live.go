// 项目周边关联按次向所有者读取。来源、目标和标题都只在当前查询中有效，不跨用户缓存授权。
package refs

import (
	"context"
	"encoding/json"
	"slices"
	"sort"
	"strings"

	"dashbord/internal/search"
	"github.com/tp-life/workbench/broker"
)

// ownerLookup 是索引侧读取端口，接收上下文、版本化能力名与查询目标，返回 JSON 摘要数组或能力错误。
type ownerLookup func(context.Context, string, search.EntityRef) (json.RawMessage, error)

// localOwnerLookup 接收 b（*broker.Broker），返回仅限内置索引使用的读取器，构造时不访问提供者，无错误。
func localOwnerLookup(b *broker.Broker) ownerLookup {
	// 接收 ctx（context.Context）、能力名（string）和目标（search.EntityRef），返回序列化结果或调用、编码错误。
	// 使用本地入口避免面板直接提交调用方名称。只发送目标类型和稳定标识，不转发查询上下文中的其他用户数据。
	return func(ctx context.Context, capability string, target search.EntityRef) (json.RawMessage, error) {
		raw, err := json.Marshal(map[string]string{"kind": target.Type, "id": target.ID})
		if err != nil {
			return nil, err
		}
		v, err := b.CallLocal(ctx, broker.BuiltinCaller("refs"), capability, json.RawMessage(raw))
		if err != nil {
			return nil, err
		}
		return json.Marshal(v)
	}
}

// ownerRow 是索引侧允许的消息投影。不能接受提供者自报的模块名、链接、权限或任意关系类型。
type ownerRow struct {
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	Title     string `json:"title"`
	Subtitle  string `json:"subtitle"`
	ProjectID string `json:"project_id"`
	NoteID    string `json:"note_id"`
	ServiceID string `json:"service_id"`
}

// ownerRows 接收 ctx（context.Context）、owner（string，固定来源）及 target（search.EntityRef，查询目标）。
// 返回类型和身份已校验的摘要，缺席、停用、无权、重复标识或异常响应时只省略当前来源。
func (idx *Index) ownerRows(ctx context.Context, owner string, target search.EntityRef) []ownerRow {
	if idx.lookup == nil || ctx.Err() != nil || !search.ModuleVisible(ctx, owner) || !search.ModuleVisible(ctx, target.Module) {
		return nil
	}
	var kind, subtitle string
	switch owner {
	case "schedule":
	case "assets":
		kind, subtitle = "collection", "素材合集"
	case "deploy":
		kind, subtitle = "deployment", "部署实例"
	case "local":
		kind, subtitle = "service", "本机服务"
	default:
		return nil
	}
	data, err := idx.lookup(ctx, owner+".references.v1", target)
	var rows []ownerRow
	if err != nil || json.Unmarshal(data, &rows) != nil || len(rows) > 100 {
		return nil
	}
	seen := make(map[search.EntityRef]bool, len(rows))
	for i := range rows {
		r := &rows[i]
		if owner == "schedule" {
			if r.Kind != "event" && r.Kind != "todo" {
				return nil
			}
		} else {
			r.Kind, r.Subtitle = kind, subtitle
		}
		ref := search.EntityRef{Module: owner, Type: r.Kind, ID: r.ID}
		if strings.TrimSpace(r.ID) == "" || seen[ref] {
			return nil
		}
		seen[ref] = true
		// 查单条必须精确匹配。反查要求提供者回显本次目标，避免将其他项目的结果拼进当前列表。
		if owner == target.Module {
			if ref != target {
				return nil
			}
		} else {
			switch target.Module + ":" + target.Type {
			case "projects:project":
				if r.ProjectID != target.ID {
					return nil
				}
			case "notes:note":
				if owner != "schedule" || r.NoteID != target.ID {
					return nil
				}
			case "local:service":
				if owner != "deploy" || r.ServiceID != target.ID {
					return nil
				}
			default:
				return nil
			}
		}
	}
	return rows
}

// ownerLinks 接收 ctx（context.Context）与 res（*RelatedResponse），补充实时关联及其标题。
// 返回本次可复用的摘要和根对象可见性。根对象不可验证时隐藏两侧关联，单个反查来源失败不影响其他来源。
func (idx *Index) ownerLinks(ctx context.Context, res *RelatedResponse) (map[search.EntityRef]ownerRow, bool) {
	root := res.Entity
	current := map[search.EntityRef]ownerRow{}
	// inbound 接收来源与关系名（string），将已核对的摘要放入当次结果，无返回值或额外错误。
	inbound := func(owner, relation string) {
		for _, row := range idx.ownerRows(ctx, owner, root) {
			ref := search.EntityRef{Module: owner, Type: row.Kind, ID: row.ID}
			current[ref] = row
			res.Inbound = append(res.Inbound, RelatedItem{Entity: ref, Relation: relation})
		}
	}
	switch root.Module + ":" + root.Type {
	case "projects:project":
		for _, owner := range []string{"schedule", "assets", "deploy", "local"} {
			inbound(owner, "belongs_project")
		}
	case "notes:note":
		inbound("schedule", "linked_note")
	case "schedule:event", "schedule:todo", "assets:collection", "deploy:deployment", "local:service":
		rows := idx.ownerRows(ctx, root.Module, root)
		if len(rows) != 1 {
			return nil, false
		}
		row := rows[0]
		// 只能从当前实体自身关系推导出站目标。目标仍须通过其所有者授权，不能用已有标识替代。
		if row.ProjectID != "" {
			res.Outbound = append(res.Outbound, RelatedItem{Entity: search.EntityRef{Module: "projects", Type: "project", ID: row.ProjectID}, Relation: "belongs_project"})
		}
		if root.Module == "schedule" && row.NoteID != "" {
			res.Outbound = append(res.Outbound, RelatedItem{Entity: search.EntityRef{Module: "notes", Type: "note", ID: row.NoteID}, Relation: "linked_note"})
		}
		if root.Module == "deploy" && row.ServiceID != "" {
			res.Outbound = append(res.Outbound, RelatedItem{Entity: search.EntityRef{Module: "local", Type: "service", ID: row.ServiceID}, Relation: "host_service"})
		}
		if root.Module == "local" {
			inbound("deploy", "host_service")
		}
	}
	return current, true
}

// projectNoteLinks 接收 res（*RelatedResponse）及 projects（以项目标识为键的元数据映射），原地补充关联，无返回值或错误。
// 按标识排序再截取上限，避免映射随机顺序导致同一笔记每次出现不同项目。
func projectNoteLinks(res *RelatedResponse, projects map[string]projectMeta) {
	root := res.Entity
	switch root.Module + ":" + root.Type {
	case "projects:project":
		p := projects[root.ID]
		// 同一篇可能同时成为主笔记和独立资料。合并导航项，避免双向引用计数随主树切换重复。
		seen := map[string]bool{}
		for _, id := range append([]string{p.NoteID}, p.Knowledge...) {
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			res.Outbound = append(res.Outbound, RelatedItem{Entity: search.EntityRef{Module: "notes", Type: "note", ID: id}, Relation: "linked_note"})
		}
	case "notes:note":
		var ids []string
		for _, p := range projects {
			if p.linksNote(root.ID) {
				ids = append(ids, p.ID)
			}
		}
		sort.Strings(ids)
		for _, id := range ids {
			if len(res.Inbound) >= 100 {
				break
			}
			res.Inbound = append(res.Inbound, RelatedItem{Entity: search.EntityRef{Module: "projects", Type: "project", ID: id}, Relation: "linked_note"})
		}
	}
}

// linksNote 接收笔记稳定标识（string），返回是否属于主笔记或当前有效资料，无错误。只使用所有者本次返回的可见关系。
func (p projectMeta) linksNote(id string) bool {
	return id != "" && (p.NoteID == id || slices.Contains(p.Knowledge, id))
}
