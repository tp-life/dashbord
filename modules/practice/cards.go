// 卡片文本交换与候选生成，正式批量写入由单独的预检用例管理。
package practice

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"strings"

	ai "github.com/tp-life/workbench/ai"
)

// ParsedCard 是用户确认前的问答、挖空或概念候选，不含来源凭据与历史。
type ParsedCard struct {
	Kind  string   `json:"kind"` // qa | cloze | concept
	Front string   `json:"front"`
	Back  string   `json:"back"`
	Tags  []string `json:"tags"`
}

// ParseCardsMarkdown 接收问答格式文本，返回带标签与卡型的候选列表，忽略没有正面的块，无外部错误。
func ParseCardsMarkdown(text string) []ParsedCard {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(text, "\n")
	var out []ParsedCard
	var curQ, curA []string
	var curTags []string
	var concept bool
	mode := "" // q | a

	// flush 无参数，将完整的问答块写到候选列表并清空块级属性。没有正面的残缺块直接忽略，无外部错误。
	flush := func() {
		q := strings.TrimSpace(strings.Join(curQ, "\n"))
		a := strings.TrimSpace(strings.Join(curA, "\n"))
		if q != "" {
			kind := "qa"
			if concept {
				kind = "concept"
			}
			if strings.Contains(q, "{{c") {
				kind = "cloze"
			}
			out = append(out, ParsedCard{Kind: kind, Front: q, Back: a, Tags: curTags})
		}
		concept = false
		curQ, curA, curTags, mode = nil, nil, nil, ""
	}

	for _, raw := range lines {
		t := strings.TrimSpace(raw)
		if t == "---" {
			flush()
			continue
		}
		lower := strings.ToLower(t)
		switch {
		case strings.HasPrefix(lower, "q:") || strings.HasPrefix(t, "Q：") || strings.HasPrefix(t, "问:") || strings.HasPrefix(t, "问：") || strings.HasPrefix(t, "问题:") || strings.HasPrefix(t, "问题："):
			if len(curQ) > 0 || len(curA) > 0 {
				flush()
			}
			idx := strings.IndexAny(t, ":：")
			if idx >= 0 {
				curQ = append(curQ, strings.TrimSpace(t[idx+len(":"):]))
				if strings.HasPrefix(t[idx:], "：") {
					curQ[len(curQ)-1] = strings.TrimSpace(strings.TrimPrefix(t[idx:], "："))
				}
			}
			mode = "q"
		case strings.HasPrefix(lower, "a:") || strings.HasPrefix(t, "A：") || strings.HasPrefix(t, "答:") || strings.HasPrefix(t, "答：") || strings.HasPrefix(t, "答案:") || strings.HasPrefix(t, "答案："):
			idx := strings.IndexAny(t, ":：")
			if idx >= 0 {
				rest := t[idx:]
				rest = strings.TrimPrefix(rest, ":")
				rest = strings.TrimPrefix(rest, "：")
				curA = append(curA, strings.TrimSpace(rest))
			}
			mode = "a"
		case lower == "kind: concept":
			concept = true
		case strings.HasPrefix(lower, "tags:") || strings.HasPrefix(t, "标签:") || strings.HasPrefix(t, "标签："):
			idx := strings.IndexAny(t, ":：")
			if idx >= 0 {
				rest := strings.TrimPrefix(strings.TrimPrefix(t[idx:], ":"), "：")
				for _, part := range strings.FieldsFunc(rest, func(r rune) bool { return r == ',' || r == '，' || r == ' ' || r == '#' }) {
					if p := strings.TrimSpace(part); p != "" {
						curTags = append(curTags, p)
					}
				}
			}
		default:
			if mode == "q" {
				curQ = append(curQ, raw)
			} else if mode == "a" {
				curA = append(curA, raw)
			}
		}
	}
	flush()
	return out
}

// ParseCardsAnkiTSV 接收兼容接口的文本，返回可解析的卡片。格式错误时不生成候选，正式入口逐行展示问题。
func ParseCardsAnkiTSV(text string) []ParsedCard {
	rows, _, err := parseCardTSV(text, nil)
	if err != nil {
		return nil
	}
	var out []ParsedCard
	for _, r := range rows {
		if r.Issue != "" || r.Front == "" {
			continue
		}
		kind := r.Kind
		if strings.Contains(r.Front, "{{c") {
			kind = "cloze"
		}
		out = append(out, ParsedCard{Kind: kind, Front: r.Front, Back: r.Back, Tags: r.Tags})
	}
	return out
}

// ExportCardsMarkdown 接收已授权卡片，返回问答格式的文本。仅导出卡面，忽略面试和已收回卡，无外部错误。
func ExportCardsMarkdown(cards []PracticeCard) string {
	var sb strings.Builder
	for _, c := range cards {
		if c.SourceKind == "interview" || c.Status == "withdrawn" {
			continue
		}
		if sb.Len() > 0 {
			sb.WriteString("\n---\n\n")
		}
		sb.WriteString("Q: " + strings.TrimSpace(c.Front) + "\n")
		sb.WriteString("A: " + strings.TrimSpace(c.Back) + "\n")
		if c.Kind == "concept" {
			sb.WriteString("Kind: concept\n")
		}
		if len(c.Tags) > 0 {
			sb.WriteString("Tags: " + strings.Join(c.Tags, ", ") + "\n")
		}
	}
	return sb.String()
}

// ExportCardsAnkiTSV 接收已选卡片，返回带 Anki 表头的公开文本。面试和已收回卡不导出，个人评分不写入，纯字符串操作无错误。
func ExportCardsAnkiTSV(cards []PracticeCard) string {
	var sb strings.Builder
	sb.WriteString("#separator:tab\n#html:true\n#tags column:3\n#notetype column:4\n#practice-tags:escaped-v1\n")
	// 标签可能含双引号。统一由标准编码器包裹字段，写入内存字符串不会触发外部错误。
	writer := csv.NewWriter(&sb)
	writer.Comma = '\t'
	for _, c := range cards {
		if c.SourceKind == "interview" || c.Status == "withdrawn" {
			continue
		}
		// 使用 Anki 内置名称区分问答及挖空，概念卡沿用本模块卡包的固定模型名。
		model := "Basic"
		if c.Kind == "cloze" {
			model = "Cloze"
		} else if c.Kind == "concept" {
			model = "Practice Concept"
		}
		_ = writer.Write([]string{ankiField(c.Front), ankiField(c.Back), protectCell(ankiTags(c.Tags)), model})
	}
	writer.Flush()
	return sb.String()
}

// GenerateCandidateCards uses AI to propose 2-5 flashcards from arbitrary source text.
func GenerateCandidateCards(ctx context.Context, aiSvc LLMStreamer, title, text string, maxCards int) ([]ParsedCard, error) {
	if aiSvc == nil {
		return nil, fmt.Errorf("未配置 AI 服务")
	}
	if maxCards <= 0 || maxCards > 8 {
		maxCards = 4
	}
	text = truncateRunes(strings.TrimSpace(text), 12000)
	prompt := fmt.Sprintf(`请从以下技术内容中提炼 %d 张高质量间隔重复知识卡片（中文），仅返回 JSON 数组，不要包含其他文字或代码块围栏以外的说明。
每张卡片对象格式：
{"kind":"qa"|"cloze"|"concept", "front":"正面（问题/术语/带{{c1::关键词}}挖空的句子）", "back":"背面（清晰精炼的答案/解释+例子）", "tags":["标签1","标签2"]}

原则：
- 一张卡片只考一个核心知识点，避免大段照抄；
- 适合后端/架构/算法工程师长期记忆；
- 问答为主，关键定义可用 cloze（{{c1::...}}）。

来源标题：%s
内容：
%s`, maxCards, title, text)

	res, err := aiSvc.Stream(ctx, ai.Request{
		System:   "你是严谨的间隔重复学习卡片专家。严格输出合法 JSON 数组。",
		Messages: []ai.Message{{Role: "user", Content: prompt}},
	}, nil)
	if err != nil {
		return nil, err
	}
	return parseJSONCards(res.Text)
}

func parseJSONCards(raw string) ([]ParsedCard, error) {
	s := strings.TrimSpace(raw)
	// Strip markdown fence if present
	if idx := strings.Index(s, "["); idx >= 0 {
		if end := strings.LastIndex(s, "]"); end > idx {
			s = s[idx : end+1]
		}
	}
	var cards []ParsedCard
	if err := json.Unmarshal([]byte(s), &cards); err != nil {
		return nil, fmt.Errorf("AI 返回格式解析失败: %w", err)
	}
	var clean []ParsedCard
	for _, c := range cards {
		c.Front = strings.TrimSpace(c.Front)
		c.Back = strings.TrimSpace(c.Back)
		if c.Front == "" {
			continue
		}
		if c.Kind != "cloze" && c.Kind != "concept" {
			c.Kind = "qa"
		}
		if c.Tags == nil {
			c.Tags = []string{}
		}
		clean = append(clean, c)
	}
	return clean, nil
}
