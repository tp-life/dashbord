package practice

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"strings"

	"dashbord/internal/ai"
	"dashbord/internal/store"
)

// ParsedCard is an intermediate card parsed from Markdown, Anki TSV, or AI output.
type ParsedCard struct {
	Kind  string   `json:"kind"` // qa | cloze | concept
	Front string   `json:"front"`
	Back  string   `json:"back"`
	Tags  []string `json:"tags"`
}

// ParseCardsMarkdown parses Q:/A: blocks (also accepts 问题:/答案: and --- separators).
func ParseCardsMarkdown(text string) []ParsedCard {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	lines := strings.Split(text, "\n")
	var out []ParsedCard
	var curQ, curA []string
	var curTags []string
	mode := "" // q | a

	flush := func() {
		q := strings.TrimSpace(strings.Join(curQ, "\n"))
		a := strings.TrimSpace(strings.Join(curA, "\n"))
		if q != "" {
			kind := "qa"
			if strings.Contains(q, "{{c") {
				kind = "cloze"
			}
			out = append(out, ParsedCard{Kind: kind, Front: q, Back: a, Tags: curTags})
		}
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

// ParseCardsAnkiTSV parses Anki plain-text TSV format: Front \t Back [\t Tags].
func ParseCardsAnkiTSV(text string) []ParsedCard {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	var out []ParsedCard
	isHTML := strings.Contains(text, "#html:true")
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") && !strings.Contains(line, "\t") {
			continue // blank, or an Anki file header such as #separator:tab
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 2 {
			continue
		}
		front := strings.TrimSpace(strings.ReplaceAll(parts[0], "<br>", "\n"))
		back := strings.TrimSpace(strings.ReplaceAll(parts[1], "<br>", "\n"))
		if isHTML {
			front, back = html.UnescapeString(front), html.UnescapeString(back)
		}
		if front == "" {
			continue
		}
		var tags []string
		if len(parts) >= 3 {
			for _, t := range strings.Fields(parts[2]) {
				if t != "" {
					tags = append(tags, t)
				}
			}
		}
		kind := "qa"
		if strings.Contains(front, "{{c") {
			kind = "cloze"
		}
		out = append(out, ParsedCard{Kind: kind, Front: front, Back: back, Tags: tags})
	}
	return out
}

// ExportCardsMarkdown exports cards to Q:/A: Markdown format.
func ExportCardsMarkdown(cards []store.PracticeCard) string {
	var sb strings.Builder
	for i, c := range cards {
		if i > 0 {
			sb.WriteString("\n---\n\n")
		}
		sb.WriteString("Q: " + strings.TrimSpace(c.Front) + "\n")
		sb.WriteString("A: " + strings.TrimSpace(c.Back) + "\n")
		if len(c.Tags) > 0 {
			sb.WriteString("Tags: " + strings.Join(c.Tags, ", ") + "\n")
		}
	}
	return sb.String()
}

// ExportCardsAnkiTSV exports cards to Anki TSV format.
func ExportCardsAnkiTSV(cards []store.PracticeCard) string {
	var sb strings.Builder
	// Fields are HTML, or Anki would show the <br> of a line break as text.
	sb.WriteString("#separator:tab\n#html:true\n#tags column:3\n")
	field := func(s string) string {
		s = html.EscapeString(strings.TrimSpace(s))
		return strings.ReplaceAll(strings.ReplaceAll(s, "\n", "<br>"), "\t", "    ")
	}
	for _, c := range cards {
		tags := make([]string, 0, len(c.Tags))
		for _, t := range c.Tags {
			tags = append(tags, strings.Join(strings.Fields(t), "_")) // Anki separates tags by spaces
		}
		sb.WriteString(field(c.Front) + "\t" + field(c.Back) + "\t" + strings.Join(tags, " ") + "\n")
	}
	return sb.String()
}

// GenerateCandidateCards uses AI to propose 2-5 flashcards from arbitrary source text.
func GenerateCandidateCards(ctx context.Context, aiSvc *ai.Service, title, text string, maxCards int) ([]ParsedCard, error) {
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
