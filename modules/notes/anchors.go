// 段落身份属于笔记正文。解析结果只在读取时生成，不写入额外同步实体。
package notes

import (
	"errors"
	"regexp"
	"strings"

	"github.com/google/uuid"
)

// 仅接收独占一行、顶层缩进不超过三格的标记。行内示例、列表内代码与缩进代码均不生效。
var noteRefID = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
var controlledAnchorRe = regexp.MustCompile(`^ {0,3}<!--[ \t]*notes-(anchor|end):v1:([A-Za-z0-9_-]{8,64})[ \t]*-->[ \t]*$`)
var fenceLine = regexp.MustCompile("^(?: {0,3})(\x60{3,}|~{3,})(.*)$")

// AnchorSpan 描述锚定的内容和完整标记的字节区间，原位替换不应改变其他段落的空白或换行符。
type AnchorSpan struct {
	AnchorID       string
	ParagraphIndex int
	Text           string
	start, end     int
}

// NewAnchorID 无参数，返回新段落的随机字符串标识。随机源异常由 UUID 库报告。
func NewAnchorID() string {
	return "anc_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
}

// FormatAnchorMarker 将字符串标识转成受控开始标记，调用方须提供合法标识，无错误返回。
func FormatAnchorMarker(anchorID string) string {
	return "<!-- notes-anchor:v1:" + strings.TrimSpace(anchorID) + " -->"
}

// anchoredBody 接收锚点和正文字符串，返回完整 Markdown。配对结束标记保留模板中的空行和多个段落。
func anchoredBody(id, text string) string {
	return FormatAnchorMarker(id) + "\n\n" + strings.Trim(text, "\r\n") + "\n\n<!-- notes-end:v1:" + id + " -->"
}

// anchorLine 仅记录有意义的分隔行，避免按全文字符数为普通正文分配位置数组。
type anchorLine struct {
	kind, id                 string
	start, end, after, index int
}

// anchorLines 逐行读取 Markdown 字符串，返回代码围栏外的锚点和空行。非法标记保留为正文，不抛错。
func anchorLines(md string) []anchorLine {
	var lines []anchorLine
	var fence string
	index, blank := 0, true
	for start := 0; start < len(md); {
		line, _, _ := strings.Cut(md[start:], "\n")
		after := min(start+len(line)+1, len(md))
		line = strings.TrimSuffix(line, "\r")
		pos := anchorLine{start: start, end: start + len(line), after: after, index: index}
		start = after
		// 更短的同形围栏不能提前关闭四反引号代码示例，否则示例中的标记会被当成真实身份。
		match := fenceLine.FindStringSubmatch(line)
		if fence != "" {
			if match != nil && strings.HasPrefix(match[1], fence) && strings.TrimSpace(match[2]) == "" {
				fence = ""
			}
			continue
		}
		if match != nil {
			fence = match[1]
		}
		if strings.TrimSpace(line) == "" {
			if !blank {
				index++
			}
			blank = true
			lines = append(lines, pos)
			continue
		}
		blank = false
		if m := controlledAnchorRe.FindStringSubmatch(line); m != nil {
			pos.kind, pos.id = m[1], m[2]
			lines = append(lines, pos)
		}
	}
	return lines
}

// ParseAnchors 接收 Markdown 字符串，返回全部真实锚点。兼容历史单标记段落，损坏的配对不跨过下一锚点。
func ParseAnchors(md string) []AnchorSpan {
	if !strings.Contains(md, "notes-anchor:v1:") {
		return nil
	}
	lines := anchorLines(md)
	var out []AnchorSpan
	for i, l := range lines {
		if l.kind != "anchor" {
			continue
		}
		end, contentEnd := len(md), len(md)
		for _, next := range lines[i+1:] {
			if next.kind == "end" && next.id == l.id {
				end, contentEnd = next.end, next.start
				break
			}
			if next.kind != "" || (contentEnd == len(md) && next.start > l.after) {
				contentEnd = min(contentEnd, next.start)
				end = len(strings.TrimRight(md[:contentEnd], "\r\n"))
			}
			if next.kind != "" {
				break
			}
		}
		text := strings.Trim(md[l.after:contentEnd], "\r\n")
		if strings.TrimSpace(text) != "" {
			out = append(out, AnchorSpan{AnchorID: l.id, ParagraphIndex: l.index, Text: text, start: l.start, end: end})
		}
	}
	return out
}

// ExtractAnchoredBlock 按两个字符串参数读取唯一段落。不存在或重复时返回空值和 false，禁止猜测。
func ExtractAnchoredBlock(md, anchorID string) (AnchorSpan, bool) {
	var found AnchorSpan
	for _, sp := range ParseAnchors(md) {
		if sp.AnchorID == anchorID {
			if found.AnchorID != "" {
				return AnchorSpan{}, false
			}
			found = sp
		}
	}
	return found, found.AnchorID != ""
}

// ReplaceAnchoredBlock 接收正文、锚点及替换文本字符串。返回精确拼接结果，无法唯一匹配时原样返回并标记失败。
func ReplaceAnchoredBlock(md, anchorID, replacement string) (string, bool) {
	sp, ok := ExtractAnchoredBlock(md, anchorID)
	if !ok {
		return md, false
	}
	return md[:sp.start] + replacement + md[sp.end:], true
}

// StripAnchors 接收 Markdown 字符串，删除真实标记行而保留代码示例与普通段落原貌，无错误返回。
func StripAnchors(md string) string {
	if !strings.Contains(md, "notes-anchor:v1:") && !strings.Contains(md, "notes-end:v1:") {
		return md
	}
	var out strings.Builder
	last := 0
	for _, l := range anchorLines(md) {
		if l.kind == "" {
			continue
		}
		out.WriteString(md[last:l.start])
		last = l.after
	}
	out.WriteString(md[last:])
	return out.String()
}

// markSelection 接收原始 Markdown、用户选区和新标识字符串，返回正文、实际锚点和错误。
// 按完整独立段落扩展选区以保留原始 Markdown 语法。多处命中或与已有范围交叉时，要求用户重新选择。
func markSelection(md, selection, id string) (string, string, error) {
	selection = strings.TrimSpace(selection)
	if selection == "" || strings.Count(md, selection) != 1 {
		return "", "", errors.New("选区已变化或存在相同段落，请重新选择")
	}
	start := strings.Index(md, selection)
	end := start + len(selection)
	for _, sp := range ParseAnchors(md) {
		if start >= sp.start && end <= sp.end {
			return md, sp.AnchorID, nil
		}
		if start < sp.end && end > sp.start {
			return "", "", errors.New("请只选择一个已标记段落")
		}
	}
	left, right := 0, len(md)
	for _, line := range anchorLines(md) {
		if line.after <= start {
			left = line.after
		}
		if line.start >= end {
			right = line.start
			break
		}
	}
	// 仅将完整段落加上身份，避免将单词边界误当作 Markdown 分段并破坏列表或围栏。
	body := strings.TrimRight(md[left:right], "\r\n")
	if body == "" {
		return "", "", errors.New("所选段落为空")
	}
	return md[:left] + anchoredBody(id, body) + md[left+len(body):], id, nil
}

// referenceMarkerRe 只接受版本约定的独立块。正文、标签属性或代码中的同形文本不能触发解析或替换。
var referenceMarkerRe = regexp.MustCompile(`^ {0,3}<div data-note-ref="([A-Za-z0-9_-]{8,64})" data-anchor="([A-Za-z0-9_-]{8,64}|)"></div>[ \t]*$`)

// rewriteReferences 按页面或锚点 ID 替换 Markdown 中的引用，返回正文和匹配数。
// 两个标识均为空时用于普通导出，隐藏所有内部标识；静态化调用方必须检查唯一性后再写入。
func rewriteReferences(md, noteID, anchorID, replacement string) (string, int) {
	if !strings.Contains(md, "data-note-ref=") {
		return md, 0
	}
	var out strings.Builder
	fence, count := "", 0
	for _, line := range strings.SplitAfter(md, "\n") {
		body := strings.TrimRight(line, "\r\n")
		ticks := fenceLine.FindStringSubmatch(body)
		if fence != "" {
			if ticks != nil && strings.HasPrefix(ticks[1], fence) && strings.TrimSpace(ticks[2]) == "" {
				fence = ""
			}
		} else if ticks != nil {
			fence = ticks[1]
		} else if marker := referenceMarkerRe.FindStringSubmatch(body); marker != nil {
			// 跨篇移动时提示页面可能过期，锚点身份优先于提示 ID。
			if (anchorID != "" && marker[2] == anchorID) || (anchorID == "" && (noteID == "" || (marker[1] == noteID && marker[2] == ""))) {
				line = replacement + line[len(body):]
				count++
			}
		}
		out.WriteString(line)
	}
	return out.String(), count
}

// publicReferenceText 接收导出或发布的 Markdown 字符串，返回无私有标识、无源文的说明，代码示例保持原貌。
func publicReferenceText(md string) string {
	body, _ := rewriteReferences(md, "", "", "> 实时引用（请在笔记中查看来源）")
	return body
}
