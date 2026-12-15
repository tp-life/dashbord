package notes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"dashbord/internal/ai"
	"dashbord/internal/httpx"
)

type aiDiagramReq struct {
	Prompt        string `json:"prompt"`
	ContextText   string `json:"context_text"`
	Target        string `json:"target"`       // excalidraw | mermaid
	DiagramType   string `json:"diagram_type"` // auto | flowchart | architecture | swimlane | er | sequence
	CurrentSource string `json:"current_source"`
	NoteID        string `json:"note_id"`
}

type aiDiagramIRGroup struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Kind    string `json:"kind,omitempty"`    // group-box | swimlane
	Palette string `json:"palette,omitempty"` // blue | green | teal | amber | rose | purple | slate | neutral
	Dashed  bool   `json:"dashed,omitempty"`
}

type aiDiagramIRErField struct {
	Name string `json:"name"`
	Type string `json:"type,omitempty"`
	PK   bool   `json:"pk,omitempty"`
	FK   bool   `json:"fk,omitempty"`
}

type aiDiagramIRNode struct {
	ID       string               `json:"id"`
	Label    string               `json:"label"`
	Subtitle string               `json:"subtitle,omitempty"`
	Kind     string               `json:"kind,omitempty"` // flow-start | flow-process | flow-decision | flow-io | flow-doc | flow-note | arch-node | er-table
	Icon     string               `json:"icon,omitempty"` // user | browser | mobile | gateway | lb | service | worker | ai | db | cache | mq | oss | cdn | cloud | firewall | monitor
	Palette  string               `json:"palette,omitempty"`
	GroupID  string               `json:"groupId,omitempty"`
	Fields   []aiDiagramIRErField `json:"fields,omitempty"`
}

type aiDiagramIREdge struct {
	Source string `json:"source"`
	Target string `json:"target"`
	Label  string `json:"label,omitempty"`
	Dashed bool   `json:"dashed,omitempty"`
}

type aiDiagramIR struct {
	Title     string             `json:"title,omitempty"`
	Direction string             `json:"direction,omitempty"` // LR | TB
	Groups    []aiDiagramIRGroup `json:"groups,omitempty"`
	Nodes     []aiDiagramIRNode  `json:"nodes"`
	Edges     []aiDiagramIREdge  `json:"edges"`
}

type aiDiagramResp struct {
	Title       string       `json:"title"`
	Target      string       `json:"target"`
	DiagramType string       `json:"diagram_type"`
	IR          *aiDiagramIR `json:"ir,omitempty"`
	Mermaid     string       `json:"mermaid,omitempty"`
	Model       string       `json:"model,omitempty"`
}

var (
	codeFenceJSONRe    = regexp.MustCompile("(?s)```(?:json)?\\s*(\\{.*?\\})\\s*```")
	codeFenceMermaidRe = regexp.MustCompile("(?s)```(?:mermaid)?\\s*(.*?)\\s*```")
)

func extractJSONObject(raw string) string {
	raw = strings.TrimSpace(raw)
	if m := codeFenceJSONRe.FindStringSubmatch(raw); len(m) > 1 {
		return strings.TrimSpace(m[1])
	}
	start := strings.IndexByte(raw, '{')
	end := strings.LastIndexByte(raw, '}')
	if start >= 0 && end > start {
		return strings.TrimSpace(raw[start : end+1])
	}
	return raw
}

func extractMermaidCode(raw string) string {
	raw = strings.TrimSpace(raw)
	if m := codeFenceMermaidRe.FindStringSubmatch(raw); len(m) > 1 {
		return strings.TrimSpace(m[1])
	}
	return raw
}

// POST /notes/diagrams/ai-generate
func (m *Module) handleAIDiagramGenerate(w http.ResponseWriter, r *http.Request) {
	if m.AI == nil || !m.AI.Configured() {
		httpx.WriteErr(w, http.StatusBadRequest, ai.ErrNotConfigured)
		return
	}
	var in aiDiagramReq
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	in.Prompt = strings.TrimSpace(in.Prompt)
	in.ContextText = strings.TrimSpace(in.ContextText)
	if in.Prompt == "" && in.ContextText == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请提供绘图描述或选中一段笔记内容"))
		return
	}
	if len(in.ContextText) > 12000 {
		in.ContextText = in.ContextText[:12000]
	}

	// Respect per-note AI privacy exclusion when context was pulled from a note.
	if in.NoteID != "" && in.ContextText != "" {
		if n, err := m.st.GetNote(in.NoteID); err == nil && n.AIExclude {
			httpx.WriteErr(w, http.StatusForbidden, errors.New("当前笔记已开启「AI 排除」，不自动发送正文上下文"))
			return
		}
	}

	target := strings.ToLower(strings.TrimSpace(in.Target))
	if target != "mermaid" {
		target = "excalidraw"
	}
	dtype := strings.ToLower(strings.TrimSpace(in.DiagramType))
	if dtype == "" {
		dtype = "auto"
	}
	if dtype == "sequence" {
		target = "mermaid"
	}

	var sysPrompt string
	if target == "excalidraw" {
		sysPrompt = `你是精通系统架构、业务流程图、泳道图与数据库 ER 建模的技术绘图专家。
请严格仅输出一个合法的 JSON 对象（不要输出任何解释文字），格式如下：
{
  "title": "简短中文图表标题",
  "direction": "LR" 或 "TB",
  "groups": [
    {"id": "g1", "label": "分组或泳道标题", "kind": "group-box 或 swimlane", "palette": "blue|green|teal|amber|rose|purple|slate", "dashed": true}
  ],
  "nodes": [
    {
      "id": "n1",
      "label": "简短中文主标题（<=16字）",
      "subtitle": "架构卡片可选副标题",
      "kind": "flow-start | flow-process | flow-decision | flow-io | flow-doc | arch-node | er-table",
      "icon": "当 kind=arch-node 时选择: user|browser|mobile|gateway|lb|service|worker|ai|db|cache|mq|oss|cdn|cloud|firewall|monitor",
      "palette": "blue|green|teal|amber|rose|purple|slate",
      "groupId": "可选所属 group id",
      "fields": [{"name":"id","type":"bigint","pk":true},{"name":"user_id","type":"bigint","fk":true}]
    }
  ],
  "edges": [
    {"source": "n1", "target": "n2", "label": "简短关系或条件", "dashed": false}
  ]
}
要求：
1. 节点数量控制在 4~18 个，结构清晰、层次分明、配色协调；
2. 架构图优先使用 kind="arch-node" + 合适 icon + groups 分层/集群；
3. ER 关系图使用 kind="er-table" + fields 列出关键字段与 PK/FK；
4. 所有 edge 的 source 和 target 必须存在于 nodes[].id 中。`
	} else {
		sysPrompt = "你是 Mermaid 图表专家。请严格只输出合法的 Mermaid 源码（放入一个 ```mermaid 代码块内，不要额外废话）。\n" +
			"规则：\n" +
			"1. 所有含中文、括号、冒号、斜杠的节点标签必须用英文双引号包裹，例如 A[\"API 网关 (Nginx)\"]；\n" +
			"2. 保证语法完全符合 Mermaid 11/12 严格模式，不出现未闭合引号或非法标识符；\n" +
			"3. 节点简洁、结构清晰、逻辑完整。"
	}

	var userMsg strings.Builder
	if dtype != "auto" {
		fmt.Fprintf(&userMsg, "期望图表类型：%s\n", dtype)
	}
	if in.Prompt != "" {
		fmt.Fprintf(&userMsg, "需求描述：%s\n", in.Prompt)
	}
	if in.ContextText != "" {
		fmt.Fprintf(&userMsg, "\n参考笔记段落：\n%s\n", in.ContextText)
	}
	if strings.TrimSpace(in.CurrentSource) != "" {
		fmt.Fprintf(&userMsg, "\n当前已有图表源码（请在此基础上修改或修复）：\n%s\n", in.CurrentSource)
	}

	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()

	res, err := m.AI.Stream(ctx, ai.Request{
		System:    sysPrompt,
		Messages:  []ai.Message{{Role: "user", Content: userMsg.String()}},
		MaxTokens: 4096,
	}, nil)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}

	if target == "excalidraw" {
		rawJSON := extractJSONObject(res.Text)
		var ir aiDiagramIR
		if err := json.Unmarshal([]byte(rawJSON), &ir); err != nil {
			httpx.WriteErr(w, http.StatusBadGateway, fmt.Errorf("AI 返回的图表结构解析失败，请重试：%w", err))
			return
		}
		if len(ir.Nodes) == 0 {
			httpx.WriteErr(w, http.StatusBadGateway, errors.New("AI 未生成有效节点，请补充更具体的描述后重试"))
			return
		}
		if ir.Title == "" {
			ir.Title = "AI 生成图表"
		}
		httpx.WriteJSON(w, http.StatusOK, aiDiagramResp{
			Title:       ir.Title,
			Target:      "excalidraw",
			DiagramType: dtype,
			IR:          &ir,
			Model:       res.Model,
		})
		return
	}

	code := extractMermaidCode(res.Text)
	if code == "" {
		httpx.WriteErr(w, http.StatusBadGateway, errors.New("AI 未返回有效的 Mermaid 代码"))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, aiDiagramResp{
		Title:       "AI Mermaid 图表",
		Target:      "mermaid",
		DiagramType: dtype,
		Mermaid:     code,
		Model:       res.Model,
	})
}
