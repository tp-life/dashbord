// 音视频目录是学习资料聚合内由用户核对的有序章节集合。一个目录绑定同一文件版本，原件和自动识别草稿只保留在浏览器内。
package domain

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// MediaChapter 的稳定编号在改名和校时后不变。时间为相对原文件的绝对毫秒，前后章节可以相接，也可以留空。
type MediaChapter struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	StartMS int64  `json:"start_ms"`
	EndMS   int64  `json:"end_ms"`
}

// MediaOutline 是用户确认的目录快照。无目录使用 nil，旧资料不新增字段，避免改变原有同步编码。
type MediaOutline struct {
	Version  string         `json:"version"`
	Chapters []MediaChapter `json:"chapters"`
}

// 仅接受短标识，避免把原件地址、文件名或任意文本作为章节定位传给其他设备。
var chapterIdentity = regexp.MustCompile("^[a-z0-9_-]{1,64}$")

// same 接收另一份可空目录，返回文件与有序章节是否逐项相等。忽略内存地址，避免同一请求重放时误判为新内容。
func (o *MediaOutline) same(other *MediaOutline) bool {
	if o == nil || other == nil {
		return o == other
	}
	return o.Version == other.Version && slices.Equal(o.Chapters, other.Chapters)
}

// validFor 接收资料快照，返回目录能否用于该资料。拒绝错版、重号、倒序、交叉或越界，防止播放时出现两个章末提示。
// 目录随每份资料修订序列化，限制单份为 200 章、每章 120 字，避免长课程占满普通资料命令的载荷空间。
func (o *MediaOutline) validFor(v MaterialValue) bool {
	if o == nil {
		return true
	}
	if !mediaVersion(o.Version) || len(o.Chapters) == 0 || len(o.Chapters) > 200 ||
		(v.Progress.Point.Version != "" && v.Progress.Point.Version != o.Version) {
		return false
	}
	seen := map[string]bool{}
	last := v.Source.StartMS
	for _, c := range o.Chapters {
		if seen[c.ID] || !chapterIdentity.MatchString(c.ID) || c.Title == "" || strings.TrimSpace(c.Title) != c.Title ||
			utf8.RuneCountInString(c.Title) > 120 || strings.ContainsAny(c.Title, "\x00\r\n") || c.StartMS < last ||
			c.EndMS <= c.StartMS || !v.Source.containsTime(c.StartMS, c.EndMS) {
			return false
		}
		seen[c.ID] = true
		last = c.EndMS
	}
	return true
}

// index 接收空参数，返回按稳定编号建好的独立映射，无目录返回空映射。只复制值对象，不修改任何历史切片。
func (o *MediaOutline) index() map[string]MediaChapter {
	rows := map[string]MediaChapter{}
	if o != nil {
		for _, c := range o.Chapters {
			rows[c.ID] = c
		}
	}
	return rows
}

// mergeOutline 接收共同基线、已合并目录、下一分支和冲突标记指针，返回合并结果。冲突时保留全部原始分支交由用户选择。
// 不同章可独立修订，单章的标题与时间区间也可分别修改。删除与修改同一章、换版与修改目录均不能自动裁决。
func mergeOutline(base, current, branch *MediaOutline, conflict *bool) *MediaOutline {
	if branch.same(base) || current.same(branch) {
		return current
	}
	if current.same(base) {
		return branch
	}
	if current == nil || branch == nil || current.Version != branch.Version || base != nil && base.Version != branch.Version {
		*conflict = true
		return current
	}
	original, merged, incoming := base.index(), current.index(), branch.index()
	for id, old := range original {
		left, right := merged[id], incoming[id]
		// 删除相当于缺失的零值。未改动的一方不应复活另一端已删除的章。
		if left.ID == "" || right.ID == "" {
			if left.ID != "" && left != old || right.ID != "" && right != old {
				*conflict = true
			}
			delete(merged, id)
			continue
		}
		mergeValue(&left.Title, old.Title, right.Title, conflict)
		// 起止时间共同定义学习范围，分开拼接两端校时可能制造从未核对过的选区。
		window := [2]int64{left.StartMS, left.EndMS}
		mergeValue(&window, [2]int64{old.StartMS, old.EndMS}, [2]int64{right.StartMS, right.EndMS}, conflict)
		left.StartMS, left.EndMS = window[0], window[1]
		merged[id] = left
	}
	for id, c := range incoming {
		if _, exists := original[id]; exists {
			continue
		}
		if prior, exists := merged[id]; exists && prior != c {
			*conflict = true
			continue
		}
		merged[id] = c
	}
	if len(merged) == 0 {
		return nil
	}
	out := &MediaOutline{Version: current.Version}
	for _, c := range merged {
		out.Chapters = append(out.Chapters, c)
	}
	// 排序比较器接收两章并返回时间、编号的升序关系。最终回放还要统一核对跨章重叠与合并后停点的文件版本。
	slices.SortFunc(out.Chapters, func(a, b MediaChapter) int {
		return cmp.Or(cmp.Compare(a.StartMS, b.StartMS), strings.Compare(a.ID, b.ID))
	})
	return out
}
