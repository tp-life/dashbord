// 局部暂存只接受服务端读取的单文件统一差异。用户按版本内的行号选择，不接收浏览器传回的补丁正文。
package repository

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// PatchLine 是差异中的一行。只有加减行才有选择编号，行尾缺换行的标记与原行不可分割。
type PatchLine struct {
	ID   int    `json:"id,omitempty"`
	Kind string `json:"kind"`
	Text string `json:"text"`
	Old  int    `json:"old,omitempty"`
	New  int    `json:"new,omitempty"`
	NoLF bool   `json:"no_lf,omitempty"`
}

// PatchBlock 记录统一差异的原始双侧坐标。行选择后不能直接沿用原始增删数量。
type PatchBlock struct {
	Header             string      `json:"header"`
	Lines              []PatchLine `json:"lines"`
	oldStart, newStart int
}

// FilePatch 保留 Git 自己生成的路径引用和已核对的差异块，路径不能由外部选择重新拼接。
type FilePatch struct {
	Blocks []PatchBlock `json:"blocks"`
	header string
}

var patchRange = regexp.MustCompile(`^@@ -([0-9]+)(?:,([0-9]+))? \+([0-9]+)(?:,([0-9]+))? @@`)
var regularIndex = regexp.MustCompile(`^index [0-9a-f]+\.\.[0-9a-f]+ 100(644|755)$`)
var errUnsupportedPatch = errors.New("仅支持完整的已跟踪文本修改，新增、删除、重命名、模式变更和二进制文件请按文件操作")

const missingLF = "\\ No newline at end of file"

// patchCoordinate 接收 raw（坐标或长度的十进制文本），返回非负整数或格式错误。省略长度在统一差异中表示一行。
func patchCoordinate(raw string) (int, error) {
	if raw == "" {
		return 1, nil
	}
	n, err := strconv.ParseUint(raw, 10, 31)
	if err != nil {
		return 0, errUnsupportedPatch
	}
	return int(n), nil
}

// ParseFilePatch 接收 raw（由 Git 生成的未截断文本），返回分块和可选行或不支持错误。
// 对每块检查实际消耗的双侧行数，不能把第二个文件的头部、模式变化或截断片段当作普通增删。
func ParseFilePatch(raw string) (FilePatch, error) {
	var result FilePatch
	if !strings.HasSuffix(raw, "\n") || !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) {
		return result, errUnsupportedPatch
	}
	lines := strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
	if len(lines) < 6 || !strings.HasPrefix(lines[0], "diff --git ") || !regularIndex.MatchString(lines[1]) || !strings.HasPrefix(lines[2], "--- ") || !strings.HasPrefix(lines[3], "+++ ") {
		return result, errUnsupportedPatch
	}
	// 单文件且源、目标同名。省略原 index 行，部分选择不会产生完整差异所指向的新对象。
	result.header = lines[0] + "\n" + lines[2] + "\n" + lines[3] + "\n"
	return parsePatchBlocks(result, lines[4:])
}

// parsePatchBlocks 接收 result（已核对的文件头）和 lines（差异块文本），返回分块坐标或格式错误。
// 平台差异没有索引头，只能读取行位置。局部暂存仍须先由 ParseFilePatch 严格核验文件头。
func parsePatchBlocks(result FilePatch, lines []string) (FilePatch, error) {
	seq := 0
	for i := 0; i < len(lines); {
		match := patchRange.FindStringSubmatch(lines[i])
		if match == nil {
			return FilePatch{}, errUnsupportedPatch
		}
		var coords [4]int
		for k, raw := range match[1:] {
			n, err := patchCoordinate(raw)
			if err != nil {
				return FilePatch{}, err
			}
			coords[k] = n
		}
		block := PatchBlock{Header: lines[i], oldStart: coords[0], newStart: coords[2]}
		old, next := block.oldStart, block.newStart
		i++
		for i < len(lines) && !strings.HasPrefix(lines[i], "@@ ") {
			raw := lines[i]
			i++
			if raw == missingLF {
				n := len(block.Lines)
				if n == 0 || block.Lines[n-1].NoLF {
					return FilePatch{}, errUnsupportedPatch
				}
				block.Lines[n-1].NoLF = true
				continue
			}
			if raw == "" || !strings.ContainsAny(raw[:1], " +-") {
				return FilePatch{}, errUnsupportedPatch
			}
			line := PatchLine{Kind: raw[:1], Text: raw[1:]}
			if line.Kind != "+" {
				line.Old = old
				old++
			}
			if line.Kind != "-" {
				line.New = next
				next++
			}
			if line.Kind != " " {
				seq++
				line.ID = seq
			}
			block.Lines = append(block.Lines, line)
		}
		if old-block.oldStart != coords[1] || next-block.newStart != coords[3] {
			return FilePatch{}, errUnsupportedPatch
		}
		result.Blocks = append(result.Blocks, block)
	}
	if seq == 0 {
		return FilePatch{}, errUnsupportedPatch
	}
	return result, nil
}

// Select 接收 ids（选中行的整数编号）及 staged（是否撤销暂存），返回实际应施加到索引的补丁或错误。
// 无论方向，源始终是当前索引。未选中的源行转为上下文，未选中的目标行被忽略，以保留之前已暂存的独立修改。
func (p FilePatch) Select(ids []int, staged bool) (string, error) {
	pending := map[int]bool{}
	for _, id := range ids {
		if id <= 0 || pending[id] {
			return "", errors.New("选择了重复或无效的差异行")
		}
		pending[id] = true
	}
	if len(pending) == 0 {
		return "", errors.New("请至少选择一行改动")
	}
	var result strings.Builder
	result.WriteString(p.header)
	delta := 0
	for _, block := range p.Blocks {
		var body strings.Builder
		active := false
		// 保留下来的末行如果没有换行，再紧跟新增行会把两行静默拼接。此类选择必须连同原末行处理。
		targetEnded := false
		from, to := 0, 0
		for _, line := range block.Lines {
			sign := line.Kind
			if staged {
				if sign == "+" {
					sign = "-"
				} else if sign == "-" {
					sign = "+"
				}
			}
			if pending[line.ID] {
				active = true
				delete(pending, line.ID)
			} else if sign == "+" {
				continue
			} else {
				sign = " "
			}
			if sign != "+" {
				from++
			}
			if sign != "-" {
				if targetEnded {
					return "", errors.New("文件末尾没有换行，请同时选择被替换的末行")
				}
				targetEnded = line.NoLF
				to++
			}
			body.WriteString(sign + line.Text + "\n")
			if line.NoLF {
				body.WriteString(missingLF + "\n")
			}
		}
		if !active {
			continue
		}
		// 只累积已选择的净增量，跳过前一块后仍能定位后面的选择。空区间使用相邻行坐标。
		start := block.oldStart
		if staged {
			start = block.newStart
		}
		end := start + delta
		if from == 0 {
			end++
		}
		if to == 0 {
			end--
		}
		fmt.Fprintf(&result, "@@ -%d,%d +%d,%d @@\n", start, from, end, to)
		result.WriteString(body.String())
		delta += to - from
	}
	if len(pending) > 0 {
		return "", errors.New("差异行已失效，请重新选择")
	}
	return result.String(), nil
}
