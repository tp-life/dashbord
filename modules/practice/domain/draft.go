// 代码草稿逐行合并。只处理能定位到同一基线的文本差异，不转移运行结果或通过状态。
package domain

import (
	"slices"
	"sort"
	"strings"
)

// draftEdit 用基线半开区间表示一次替换。左右相等表示插入，空内容表示删除。
type draftEdit struct {
	start, end int
	lines      []string
}

// draftEdits 接收基线和修改后的行切片，返回按位置排序的差异和可否安全定位的标记。
// 公共前后缀不参与矩阵运算。过大的中段交由用户核对，避免占用长写事务。
func draftEdits(base, next []string) ([]draftEdit, bool) {
	offset := 0
	for len(base) > 0 && len(next) > 0 && base[0] == next[0] {
		offset++
		base, next = base[1:], next[1:]
	}
	for len(base) > 0 && len(next) > 0 && base[len(base)-1] == next[len(next)-1] {
		base, next = base[:len(base)-1], next[:len(next)-1]
	}
	n, m := len(base), len(next)
	if n == 0 || m == 0 {
		return []draftEdit{{offset, offset + n, next}}, true
	}
	if (n + 1) > 1000000/(m+1) {
		return nil, false
	}
	// 最长公共子序列给出各修改区间的锚点，保留空白、缩进、行尾和末尾换行。
	width := m + 1
	table := make([]int, (n+1)*width)
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			pos := i*width + j
			if base[i] == next[j] {
				table[pos] = 1 + table[pos+width+1]
			} else {
				table[pos] = max(table[pos+width], table[pos+1])
			}
		}
	}
	var edits []draftEdit
	for i, j := 0, 0; i < n || j < m; {
		if i < n && j < m && base[i] == next[j] {
			i++
			j++
			continue
		}
		start, from := i, j
		for i < n || j < m {
			if i == n {
				j = m
				break
			}
			if j == m {
				i = n
				break
			}
			if base[i] == next[j] {
				break
			}
			pos := i*width + j
			if table[pos+width] >= table[pos+1] {
				i++
			} else {
				j++
			}
		}
		edits = append(edits, draftEdit{offset + start, offset + i, next[from:j]})
	}
	return edits, true
}

// MergeDraft 接收共同基线和两端代码字符串，返回合并代码及成功标志，无外部错误。
// 同位置同内容只采纳一次。同一行的不同改写、删除范围内的插入和同位置不同插入均保留分支，绝不拼接冲突标记到代码中。
func MergeDraft(base, local, remote string) (string, bool) {
	if local == remote || base == remote {
		return local, true
	}
	if base == local {
		return remote, true
	}
	if max(len(base), len(local), len(remote)) > 1<<20 || max(strings.Count(base, "\n"), strings.Count(local, "\n"), strings.Count(remote, "\n")) > 20000 {
		return "", false
	}
	lines := strings.SplitAfter(base, "\n")
	left, ok := draftEdits(lines, strings.SplitAfter(local, "\n"))
	if !ok {
		return "", false
	}
	right, ok := draftEdits(lines, strings.SplitAfter(remote, "\n"))
	if !ok {
		return "", false
	}
	edits := append(left, right...)
	// 先比较起点，再让边界插入排在同起点的替换之前。调换设备顺序仍生成完全相同的文本。
	sort.Slice(edits, func(i, j int) bool {
		if edits[i].start == edits[j].start {
			return edits[i].end < edits[j].end
		}
		return edits[i].start < edits[j].start
	})
	var result strings.Builder
	cursor := 0
	for i, edit := range edits {
		if i > 0 && edits[i-1].start == edit.start && edits[i-1].end == edit.end {
			if !slices.Equal(edits[i-1].lines, edit.lines) {
				return "", false
			}
			continue
		}
		if edit.start < cursor {
			return "", false
		}
		result.WriteString(strings.Join(lines[cursor:edit.start], ""))
		result.WriteString(strings.Join(edit.lines, ""))
		cursor = edit.end
	}
	result.WriteString(strings.Join(lines[cursor:], ""))
	return result.String(), true
}
