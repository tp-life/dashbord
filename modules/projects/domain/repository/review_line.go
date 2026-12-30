// 行内审查只从平台返回的完整统一差异中选行。文件、左右侧、行号与上下文一起标识用户实际看到的内容。
package repository

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"unicode/utf8"
)

// ReviewAnchor 固定一次差异里的行坐标。Context 不含绝对行号，仅供寻找移动后的候选，不能独自授权。
type ReviewAnchor struct {
	Head    string `json:"head"`
	Base    string `json:"base"`
	Version string `json:"version"`
	Page    int    `json:"page"`
	Path    string `json:"path"`
	OldPath string `json:"old_path"`
	Side    string `json:"side"`
	Line    int    `json:"line"`
	Context string `json:"context"`
}

// ReviewLine 将平台差异行与可选位置分离。普通上下文仅显示，不接受行内写入。
type ReviewLine struct {
	PatchLine
	Anchor *ReviewAnchor `json:"anchor,omitempty"`
}

// ReviewLines 接收 file（版本及新旧文件名）和 raw（单文件的统一差异块），返回显示行或格式错误。
// 解析前限制大小和行数，避免单个文件占满窗口。差异截断、二进制、无效坐标均不推断行号。
func ReviewLines(file ReviewAnchor, raw string) ([]ReviewLine, error) {
	if file.Path == "" || file.OldPath == "" || len(file.Path) > 4096 || len(file.OldPath) > 4096 || strings.ContainsRune(file.Path+file.OldPath, 0) ||
		len(raw) > 256<<10 || strings.Count(raw, "\n") > 4000 || !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) {
		return nil, errUnsupportedPatch
	}
	patch, err := parsePatchBlocks(FilePatch{}, strings.Split(strings.TrimSuffix(raw, "\n"), "\n"))
	if err != nil {
		return nil, err
	}
	var rows []ReviewLine
	var oldEnd, newEnd int
	for _, block := range patch.Blocks {
		if block.oldStart < oldEnd || block.newStart < newEnd {
			return nil, errUnsupportedPatch
		}
		for i, line := range block.Lines {
			if line.Kind != "+" && line.Old < 1 || line.Kind != "-" && line.New < 1 {
				return nil, errUnsupportedPatch
			}
			if line.Old > 0 {
				oldEnd = line.Old
			}
			if line.New > 0 {
				newEnd = line.New
			}
			row := ReviewLine{PatchLine: line}
			if line.Kind != " " {
				a := file
				a.Side, a.Line = "RIGHT", line.New
				if line.Kind == "-" {
					a.Side, a.Line = "LEFT", line.Old
				}
				// 保留前后各两行及中心位置。即使相邻几行内容相同，仍须用户重新点选，禁止自动迁移旧结论。
				h := sha256.New()
				for offset := -2; offset <= 2; offset++ {
					j := i + offset
					if j >= 0 && j < len(block.Lines) {
						l := block.Lines[j]
						h.Write([]byte(l.Kind + l.Text))
						if l.NoLF {
							h.Write([]byte{0})
						}
					}
					h.Write([]byte{0})
				}
				a.Context = hex.EncodeToString(h.Sum(nil))
				row.Anchor = &a
			}
			rows = append(rows, row)
		}
	}
	return rows, nil
}

// FindReviewLine 在 rows（当前版本的差异行）中核实 want（用户确认的位置），返回唯一匹配行或过期错误。
// 版本变化即便上下文未改变也拒绝，重复坐标不能依赖平台返回的先后顺序决定。
func FindReviewLine(rows []ReviewLine, want ReviewAnchor) (ReviewLine, error) {
	var found ReviewLine
	count := 0
	for _, row := range rows {
		if row.Anchor != nil && *row.Anchor == want {
			found = row
			count++
		}
	}
	if count != 1 {
		return ReviewLine{}, errors.New("行号、版本或上下文已变化，请重新定位评论")
	}
	return found, nil
}
