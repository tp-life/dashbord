package notes

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/google/uuid"
)

// 受控段落锚点格式：<!-- notes-anchor:v1:<anchor_id> -->
// 仅在独立段落边界生效，代码围栏（``` / ~~~）内的同形文本绝不被识别为锚点。
var controlledAnchorRe = regexp.MustCompile(`<!--\s*notes-anchor:v1:([A-Za-z0-9_-]{8,64})\s*-->`)

// AnchorSpan 描述解析出的一处受控段落锚点及其正文片段。
type AnchorSpan struct {
	AnchorID       string
	ParagraphIndex int
	Text           string
}

// NewAnchorID 生成全库唯一的稳定段落锚点标识。
func NewAnchorID() string {
	return "anc_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
}

// FormatAnchorMarker 序列化受控锚点 HTML 注释标记。
func FormatAnchorMarker(anchorID string) string {
	return fmt.Sprintf("<!-- notes-anchor:v1:%s -->", strings.TrimSpace(anchorID))
}

// splitBlocksOutsideFences 将 Markdown 切分为顶层段落块，同时保持代码围栏（``` / ~~~）完整不被错误拆开。
func splitBlocksOutsideFences(md string) []string {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	var blocks []string
	var cur []string
	inFence := false
	fenceChar := byte(0)

	flush := func() {
		if len(cur) > 0 {
			blocks = append(blocks, strings.Join(cur, "\n"))
			cur = nil
		}
	}

	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if !inFence {
			if strings.HasPrefix(trim, "```") {
				inFence = true
				fenceChar = '`'
				cur = append(cur, line)
				continue
			}
			if strings.HasPrefix(trim, "~~~") {
				inFence = true
				fenceChar = '~'
				cur = append(cur, line)
				continue
			}
			if trim == "" {
				flush()
				continue
			}
			cur = append(cur, line)
		} else {
			cur = append(cur, line)
			if (fenceChar == '`' && strings.HasPrefix(trim, "```")) ||
				(fenceChar == '~' && strings.HasPrefix(trim, "~~~")) {
				inFence = false
				fenceChar = 0
			}
		}
	}
	flush()
	return blocks
}

func isCodeFenceBlock(block string) bool {
	trim := strings.TrimSpace(block)
	return strings.HasPrefix(trim, "```") || strings.HasPrefix(trim, "~~~")
}

// ParseAnchors 解析 Markdown 中所有有效的受控段落锚点，忽略代码围栏内的同形文本。
func ParseAnchors(md string) []AnchorSpan {
	blocks := splitBlocksOutsideFences(md)
	var out []AnchorSpan
	for idx, blk := range blocks {
		if isCodeFenceBlock(blk) {
			continue
		}
		m := controlledAnchorRe.FindStringSubmatch(blk)
		if len(m) < 2 {
			continue
		}
		clean := strings.TrimSpace(controlledAnchorRe.ReplaceAllString(blk, ""))
		out = append(out, AnchorSpan{
			AnchorID:       m[1],
			ParagraphIndex: idx,
			Text:           clean,
		})
	}
	return out
}

// ExtractAnchoredBlock 按 anchorID 提取对应段落正文（不含锚点注释本身）。
func ExtractAnchoredBlock(md, anchorID string) (AnchorSpan, bool) {
	anchorID = strings.TrimSpace(anchorID)
	if anchorID == "" {
		return AnchorSpan{}, false
	}
	for _, sp := range ParseAnchors(md) {
		if sp.AnchorID == anchorID {
			return sp, true
		}
	}
	return AnchorSpan{}, false
}

// ReplaceAnchoredBlock 将 Markdown 中指定锚点所在段落替换为 replacement，返回新正文与是否命中。
func ReplaceAnchoredBlock(md, anchorID, replacement string) (string, bool) {
	anchorID = strings.TrimSpace(anchorID)
	if anchorID == "" {
		return md, false
	}
	blocks := splitBlocksOutsideFences(md)
	found := false
	for i, blk := range blocks {
		if isCodeFenceBlock(blk) {
			continue
		}
		m := controlledAnchorRe.FindStringSubmatch(blk)
		if len(m) >= 2 && m[1] == anchorID {
			blocks[i] = strings.TrimSpace(replacement)
			found = true
			break
		}
	}
	if !found {
		return md, false
	}
	var kept []string
	for _, b := range blocks {
		if strings.TrimSpace(b) != "" {
			kept = append(kept, b)
		}
	}
	return strings.Join(kept, "\n\n") + "\n", true
}

// StripAnchors 移除正文中的所有受控锚点注释（用于普通导出或复制生成独立副本）。
func StripAnchors(md string) string {
	blocks := splitBlocksOutsideFences(md)
	for i, blk := range blocks {
		if isCodeFenceBlock(blk) {
			continue
		}
		blocks[i] = strings.TrimSpace(controlledAnchorRe.ReplaceAllString(blk, ""))
	}
	return strings.Join(blocks, "\n\n")
}
