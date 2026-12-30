// 宿主反向引用索引只保留稳定标识。查询时按所有者当前返回的元数据解析标题，绝不缓存正文或授权。
package refs

import (
	"context"
	"encoding/json"
	"strings"

	"dashbord/internal/search"
	"github.com/tp-life/workbench/broker"
)

// referenceReader 是消费侧能力端口。接收上下文与能力名，返回 JSON 快照，失败则视作不可用。
type referenceReader func(context.Context, string) (json.RawMessage, error)

// brokerReader 接收宿主能力总线，返回只请求无正文元数据的读取器，无异常。
func brokerReader(b *broker.Broker) referenceReader {
	// 以宿主声明的能力调用，失败和编码错误交给消费侧降级，不能直接访问业务表兜底。
	return func(ctx context.Context, id string) (json.RawMessage, error) {
		v, err := b.Call(ctx, broker.BuiltinCaller("refs"), id, json.RawMessage(`{}`))
		if err != nil {
			return nil, err
		}
		return json.Marshal(v)
	}
}

// projectMeta 是 projects.references.v1 的本地消息投影，关系索引只读标识与名称。
type projectMeta struct {
	Knowledge []string `json:"knowledge,omitempty"`
	AIAllowed bool     `json:"ai_allowed"`
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	NoteID    string   `json:"note_id"`
}

// noteMeta 对应 notes.list.v1 继承父级保护后的元数据，忽略未使用字段。
type noteMeta struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Locked   *bool  `json:"locked"`
	Excluded *bool  `json:"ai_exclude"`
}

// projects 接受查询上下文与工具用途（bool），返回本次项目元数据映射。模块缺失、未授权或协议无效时返回空映射。
func (idx *Index) projects(ctx context.Context, forAI bool) map[string]projectMeta {
	if idx.read == nil || !search.ModuleVisible(ctx, "projects") {
		return nil
	}
	data, err := idx.read(ctx, "projects.references.v1")
	var items []projectMeta
	if err != nil || json.Unmarshal(data, &items) != nil {
		return nil
	}
	out := make(map[string]projectMeta, len(items))
	for _, p := range items {
		// 缓存仅证明曾经存在关系。旧提供者没有明确声明许可时，模型不得沿正向或反向关系取得名称。
		if p.ID != "" && (!forAI || p.AIAllowed) {
			out[p.ID] = p
		}
	}
	return out
}

// notes 接受查询上下文和工具标志，返回允许解析的笔记。缺失、停用或协议异常时不返回任何受限数据。
func (idx *Index) notes(ctx context.Context, forAI bool) map[string]noteMeta {
	if idx.read == nil || !search.ModuleVisible(ctx, "notes") {
		return nil
	}
	data, err := idx.read(ctx, "notes.list.v1")
	var res struct {
		Notes []noteMeta `json:"notes"`
	}
	if err != nil || json.Unmarshal(data, &res) != nil {
		return nil
	}
	out := make(map[string]noteMeta, len(res.Notes))
	for _, n := range res.Notes {
		// 缺失保护字段意味着无法判断授权。仅在工具查询中要求两个字段均明确允许。
		if n.ID == "" || forAI && (n.Locked == nil || n.Excluded == nil || *n.Locked || *n.Excluded) {
			continue
		}
		out[n.ID] = n
	}
	return out
}

// resolveEdges 接收上下文、双向关系结果指针和工具标志。原地填充可见项，无返回值；不可解析项直接略过。
// 先核对根对象权限，再请求其他来源。根对象不可见时不能泄露是否存在关联。
func (idx *Index) resolveEdges(ctx context.Context, res *RelatedResponse, forAI bool) {
	root := res.Entity
	var projects map[string]projectMeta
	var notes map[string]noteMeta
	if root.Module == "projects" {
		projects = idx.projects(ctx, forAI)
	}
	if root.Module == "notes" {
		notes = idx.notes(ctx, forAI)
	}
	if (root.Module == "projects" && (root.Type != "project" || projects[root.ID].ID == "")) ||
		(root.Module == "notes" && (root.Type != "note" || notes[root.ID].ID == "")) {
		res.Inbound, res.Outbound = []RelatedItem{}, []RelatedItem{}
		return
	}
	live, ok := idx.ownerLinks(ctx, res)
	if !ok {
		res.Inbound, res.Outbound = []RelatedItem{}, []RelatedItem{}
		return
	}
	idx.marketLinks(ctx, res)
	needsProjects, needsNotes := root.Module == "notes", root.Module == "projects" && (projects[root.ID].NoteID != "" || len(projects[root.ID].Knowledge) > 0)
	for _, items := range [][]RelatedItem{res.Inbound, res.Outbound} {
		for _, item := range items {
			needsProjects = needsProjects || item.Entity.Module == "projects"
			needsNotes = needsNotes || item.Entity.Module == "notes"
		}
	}
	if needsProjects && root.Module != "projects" {
		projects = idx.projects(ctx, forAI)
	}
	if needsNotes && root.Module != "notes" {
		notes = idx.notes(ctx, forAI)
	}
	projectNoteLinks(res, projects)
	// fill 接受单方向缓存项，返回经当前授权解析的列表，无异常。其他类型保留宿主已有的元数据解析逻辑。
	fill := func(items []RelatedItem) []RelatedItem {
		out := items[:0]
		for _, item := range items {
			if len(out) >= 100 {
				break
			}
			ref := item.Entity
			if !search.ModuleVisible(ctx, ref.Module) {
				continue
			}
			item.Link = defaultLink(ref)
			switch ref.Module {
			case "schedule", "deploy", "local", "assets":
				// 笔记可能嵌入日程，部署也可引用服务。缓存只有标识，缺少反查摘要时须单独验证目标。
				if ref.Module == "assets" && ref.Type != "collection" {
					item = idx.resolve(ctx, ref, item.Relation, item.Context)
					break
				}
				row, found := live[ref]
				if !found {
					rows := idx.ownerRows(ctx, ref.Module, ref)
					if len(rows) != 1 {
						continue
					}
					row = rows[0]
					live[ref] = row
				}
				item.Title, item.Subtitle = firstNonEmpty(row.Title, ref.ID), row.Subtitle
			case "projects":
				p, ok := projects[ref.ID]
				if !ok || ref.Type != "project" || item.Relation == "linked_note" && !p.linksNote(root.ID) {
					continue
				}
				item.Title, item.Subtitle = p.Name, "项目"
			case "notes":
				n, ok := notes[ref.ID]
				if !ok || ref.Type != "note" || item.Relation == "linked_note" && root.Module == "projects" && !projects[root.ID].linksNote(ref.ID) {
					continue
				}
				item.Title, item.Subtitle, item.Locked = strings.TrimSpace(n.Title), "笔记", n.Locked == nil || *n.Locked
				if item.Title == "" {
					item.Title = "无标题"
				}
				if item.Locked {
					item.Subtitle = "🔒 已加密笔记"
					item.Context = ""
				}
			default:
				item = idx.resolve(ctx, ref, item.Relation, item.Context)
			}
			out = append(out, item)
		}
		return out
	}
	res.Inbound = fill(res.Inbound)
	res.Outbound = fill(res.Outbound)
}

// marketLinks 输入查询上下文和双向结果，原地替换历史弱引用，无返回值。
// 清理旧缓存后再读在线关联，授权失败或连接器停用时不能显示过时的关系。笔记可见性仍由后续统一校验。
func (idx *Index) marketLinks(ctx context.Context, res *RelatedResponse) {
	root := res.Entity
	if root.Module != "notes" && root.Module != "market" {
		return
	}
	// 接受缓存切片和对端类型，返回移除旧行情关系的切片，无外部错误。
	clean := func(rows []RelatedItem, other string) []RelatedItem {
		out := rows[:0]
		for _, r := range rows {
			if r.Entity.Module != other || r.Relation != "linked_note" {
				out = append(out, r)
			}
		}
		return out
	}
	if root.Module == "market" {
		res.Outbound = clean(res.Outbound, "notes")
	} else {
		res.Inbound = clean(res.Inbound, "market")
	}
	if idx.read == nil || !search.ModuleVisible(ctx, "market") || !search.ModuleVisible(ctx, "notes") {
		return
	}
	data, err := idx.read(ctx, "market-v2.references.v1")
	var links struct {
		Links []struct {
			Ref  string `json:"ref"`
			Note string `json:"note_id"`
		}
	}
	if err != nil || json.Unmarshal(data, &links) != nil {
		return
	}
	for _, l := range links.Links {
		if l.Ref == "" || l.Note == "" {
			continue
		}
		if root.Module == "market" && root.Type == "symbol" && l.Ref == root.ID && len(res.Outbound) < 100 {
			res.Outbound = append(res.Outbound, RelatedItem{Entity: search.EntityRef{Module: "notes", Type: "note", ID: l.Note}, Relation: "linked_note"})
		}
		if root.Module == "notes" && root.Type == "note" && l.Note == root.ID && len(res.Inbound) < 100 {
			res.Inbound = append(res.Inbound, RelatedItem{Entity: search.EntityRef{Module: "market", Type: "symbol", ID: l.Ref}, Relation: "linked_note"})
		}
	}
}
