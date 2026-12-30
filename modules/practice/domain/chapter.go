// 资料拆解只分析用户选择的文本，不读取链接。候选是本机可重建的检查点，进入正式路线或复习队列前须由用户再次确认。
package domain

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// ChapterIssue 是服务端可安全展示的操作错误，数据库、文件和底层解码错误不透传给面板。
type ChapterIssue string

// Error 无参数，返回用户可见的核对提示，无外部错误。
func (e ChapterIssue) Error() string { return string(e) }

// ChapterTemplate 参与每个分片的复用键。提取规则升级后不能将旧算法的输出重新标为新算法结果。
const ChapterTemplate = "extract-v1"

// ChapterPart 是按原顺序排列的一段获准文本，Key 不依赖其他章节或段落序号，插入前言不会使整本书失效。
type ChapterPart struct {
	Key    string         `json:"key"`
	Title  string         `json:"title"`
	Text   string         `json:"text"`
	Bytes  int            `json:"bytes"`
	Line   int            `json:"line"`
	Reused bool           `json:"reused"`
	Result *ChapterResult `json:"result,omitempty"`
}

// ChapterResult 区分选自原材料的依据和规则生成的练习提示。找不到争议或前置信息时留空，不能推测原作者的观点。
type ChapterResult struct {
	Summary      string   `json:"summary"`
	Points       []string `json:"points"`
	Concept      string   `json:"concept,omitempty"`
	Prerequisite string   `json:"prerequisite,omitempty"`
	Exercise     string   `json:"exercise,omitempty"`
	Question     string   `json:"question,omitempty"`
	Principle    string   `json:"principle,omitempty"`
	Contrast     string   `json:"contrast,omitempty"`
	Project      string   `json:"project,omitempty"`
}

// ChapterJob 属于本机执行者。Source 保留确认时的完整来源位置，个人停点与标签不参与原件版本判定。
type ChapterJob struct {
	ID       string         `json:"id"`
	Material string         `json:"material"`
	Title    string         `json:"title"`
	Source   MaterialSource `json:"source"`
	Mode     string         `json:"mode"`
	Template string         `json:"template"`
	Scope    string         `json:"scope"`
	Digest   string         `json:"digest"`
	State    string         `json:"state"`
	Reason   string         `json:"reason,omitempty"`
	Priority bool           `json:"priority"`
	Control  int            `json:"control"`
	Total    int            `json:"total"`
	Done     int            `json:"done"`
	Reused   int            `json:"reused"`
	Bytes    int            `json:"bytes"`
	Expires  int64          `json:"expires"`
	Parts    []ChapterPart  `json:"parts,omitempty"`
}

var chapterHeading = regexp.MustCompile(`^(?:#{1,6}[ \t]+(.+)|第[零〇一二三四五六七八九十百千万两0-9０-９]+[章篇节讲课部].*|(?i:chapter)[ \t]+[0-9]+.*)$`)

// shortChapter 接收原句和最大字符数，返回不会切断汉字的摘要，无错误。截断号提示原文仍有后续内容。
func shortChapter(text string, limit int) string {
	text = strings.TrimSpace(text)
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	return string([]rune(text)[:limit-1]) + "…"
}

// splitChapters 接收纯文本与书名，返回有内容的章节或范围错误。围栏代码中的井号不作标题，保留真实行号供用户核对。
func splitChapters(text, title string) ([]ChapterPart, error) {
	if len(text) > 512<<10 || strings.ContainsRune(text, 0) || !utf8.ValidString(text) {
		return nil, ChapterIssue("仅支持 512 KiB 以内的 UTF-8 纯文本")
	}
	lines := strings.Split(strings.ReplaceAll(strings.TrimPrefix(text, "\ufeff"), "\r\n", "\n"), "\n")
	parts := []ChapterPart{}
	start, line := 0, 1
	name := title
	// flush 接收下个标题的行下标，将非空范围追加到目录，无返回值。纯目录标题不制造空题，前言仍可单独选择。
	flush := func(end int) {
		content := strings.TrimSpace(strings.Join(lines[start:end], "\n"))
		if content != "" {
			parts = append(parts, ChapterPart{Title: shortChapter(name, 120), Line: line, Text: content, Bytes: len(content)})
		}
	}
	fence := ""
	for i, raw := range lines {
		l := strings.TrimSpace(raw)
		if fence != "" {
			if strings.HasPrefix(l, fence) && strings.Trim(l, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(l, "```") || strings.HasPrefix(l, "~~~") {
			fence = l[:len(l)-len(strings.TrimLeft(l, l[:1]))]
			continue
		}
		match := chapterHeading.FindStringSubmatch(l)
		if match == nil {
			continue
		}
		flush(i)
		start, line, name = i+1, i+1, l
		if match[1] != "" {
			name = strings.TrimSpace(match[1])
		}
		if len(parts) > 100 {
			break
		}
	}
	flush(len(lines))
	if len(parts) == 0 || len(parts) > 100 {
		return nil, ChapterIssue("请提供含正文的 1 至 100 章，可分批处理长文")
	}
	return parts, nil
}

// PlanChapters 接收当前资料、档位、正文与可选目录下标，返回本次本地执行计划或预览错误。仅已登记且有效的来源可以生成任务。
func PlanChapters(m MaterialState, mode, text string, picks []int) (ChapterJob, error) {
	var j ChapterJob
	if m.Status != "active" || mode != "quick" && mode != "study" && mode != "deep" {
		return j, ChapterIssue("请核对资料状态和拆解档位")
	}
	parts, err := splitChapters(text, m.Value.Title)
	if err != nil {
		return j, err
	}
	if len(picks) > len(parts) || !slices.IsSorted(picks) {
		return j, ChapterIssue("请按原目录选择章节")
	}
	src, err := json.Marshal(m.Value.Source)
	if err != nil {
		return j, err
	}
	j = ChapterJob{Material: m.Material, Title: m.Value.Title, Source: m.Value.Source, Mode: mode, Template: ChapterTemplate, Scope: "local-text", State: "queued", Control: 1}
	base := stableKey(j.Material, string(src), mode, j.Template, j.Scope)
	// 预览承诺覆盖原始行号与完整输入。单章复用仍只看实际内容，移动相同章节时重新取新行号。
	keys := []string{base, stableKey(text)}
	previous := -1
	for _, i := range picks {
		if i < 0 || i >= len(parts) || i == previous {
			return j, ChapterIssue("章节重复或目录已变化")
		}
		previous = i
	}
	for i, p := range parts {
		p.Key = stableKey(base, p.Title, p.Text)
		keys = append(keys, p.Key)
		if len(picks) != 0 && !slices.Contains(picks, i) {
			continue
		}
		j.Bytes += p.Bytes
		j.Parts = append(j.Parts, p)
	}
	j.Total = len(j.Parts)
	j.Digest = stableKey(keys...)
	return j, nil
}

// chapterSentences 接收单章授权文本，返回按来源顺序的非空语句，无错误。保留句末标点，缩写和小数点不作为中文分句依据。
func chapterSentences(text string) []string {
	var out []string
	start := 0
	for pos, r := range text {
		if !strings.ContainsRune("。！？；\n!?;", r) && !(r == '.' && pos+1 < len(text) && text[pos+1] == ' ') {
			continue
		}
		end := pos + utf8.RuneLen(r)
		if s := strings.TrimSpace(text[start:end]); s != "" {
			out = append(out, s)
		}
		start = end
	}
	if s := strings.TrimSpace(text[start:]); s != "" {
		out = append(out, s)
	}
	return out
}

// extract 接收拆解档位，返回摘录及自测建议，无外部错误。主句优先采用定义或结论，缺失时保留首句；不同档位均不生成成绩。
func (p ChapterPart) extract(mode string) *ChapterResult {
	lines := chapterSentences(p.Text)
	// find 接收一组原文线索，返回第一条匹配的句子或空串，不把缺失的信息补写成来源观点。
	find := func(cues ...string) string {
		for _, l := range lines {
			lower := strings.ToLower(l)
			for _, cue := range cues {
				if strings.Contains(lower, cue) {
					return shortChapter(l, 220)
				}
			}
		}
		return ""
	}
	r := &ChapterResult{Summary: find("是指", "定义", "总之", "因此", "关键", "核心", " means ", " is ", " in summary")}
	if r.Summary == "" {
		r.Summary = shortChapter(lines[0], 220)
	}
	for _, l := range lines {
		point := shortChapter(l, 160)
		if strings.HasPrefix(r.Summary, strings.TrimSuffix(point, "…")) || slices.Contains(r.Points, point) {
			continue
		}
		r.Points = append(r.Points, point)
		if len(r.Points) == 3 {
			break
		}
	}
	if mode == "quick" {
		return r
	}
	r.Concept = shortChapter(p.Title, 80)
	for _, marker := range []string{"是指", "指的是", "定义为", " is ", " means "} {
		if word, _, ok := strings.Cut(r.Summary, marker); ok && strings.TrimSpace(word) != "" && utf8.RuneCountInString(word) <= 32 {
			r.Concept = strings.TrimSpace(word)
			break
		}
	}
	r.Prerequisite = find("前提", "先了解", "需要掌握", "依赖于", "prerequisite", "requires ")
	r.Question = "如何用自己的话解释「" + r.Concept + "」？"
	r.Exercise = "脱离原文解释「" + r.Concept + "」，举一个符合定义的例子和一个反例。"
	if mode == "deep" {
		r.Principle = find("原因", "因为", "原理", "通过", "由于", "because ", "mechanism")
		r.Contrast = find("但是", "然而", "相反", "争议", "代价", "局限", "反例", "但", "however", "trade-off", "whereas")
		r.Project = "设计一个用到「" + r.Concept + "」的最小案例，改变一个前提，记录结果并说明适用边界。"
	}
	return r
}
