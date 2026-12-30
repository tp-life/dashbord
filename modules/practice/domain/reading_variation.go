// 资料变式是训练题库的一种来源。正式题只保存资料号、所见版本和输入行号或媒体片段，不保存原文、设备路径或导师许可。
package domain

import (
	"errors"
	"slices"
	"time"
)

// ReadingLines 沿用资料变式定位协议。文本使用相对全文的闭区间行号，音视频使用独立片段，两种定位互斥。
type ReadingLines struct {
	From int       `json:"from,omitempty"`
	To   int       `json:"to,omitempty"`
	Clip MediaClip `json:"clip,omitzero"`
}

// valid 无参数，返回行号或媒体区间是否有效，不产生错误。512 KiB 文本至多包含 524289 行，服务端没有原件，不能核实内容。
func (r ReadingLines) valid() bool {
	if r.Clip != (MediaClip{}) {
		return r.From == 0 && r.To == 0 && r.Clip.valid()
	}
	return r.From >= 1 && r.To >= r.From && r.To <= 524289
}

// ReadingSource 无参数，返回发布时应核对的资料标识与全部并发分支，普通错题变式返回 nil，无异常。
func (v Variation) ReadingSource() *TutorSource {
	if v.Reading == nil {
		return nil
	}
	return &TutorSource{Kind: "reading", ID: v.Origin, Heads: append([]string{v.Head}, v.MergeHeads...), Reading: v.Reading}
}

// validReading 无参数，返回本次来源是否有唯一、排序后的版本集合及合法定位，无异常。缺项时不能退回到普通作答来源。
func (src TutorSource) validReading() bool {
	return src.Kind == "reading" && src.Reading != nil && src.Reading.valid() && len(src.ID) == 36 &&
		len(src.Heads) > 0 && len(src.Heads) <= 128 && slices.IsSorted(src.Heads) && validParents("", src.Heads)
}

// CheckReading 接收训练投影 board、时间 now 及单份资料历史 rows。返回考试、版本或范围错误。
// 仅在本机新建及导师请求时核对当前版本。远端先到题目、后到资料或原件被移除时，题目和历史成绩依然独立可用。
func (src TutorSource) CheckReading(board DrillBoard, now time.Time, rows []MaterialRevision) error {
	if !src.validReading() {
		return errors.New("请核对所选资料的位置和版本")
	}
	if err := board.CheckTopicAccess(now); err != nil {
		return err
	}
	items, err := MaterialHistory(rows)
	if err != nil || len(items) != 1 || items[0].Status != "active" || items[0].Material != src.ID || !slices.Equal(items[0].Heads, src.Heads) {
		return errors.New("资料已更新、移除或待核对，请重新选择原文")
	}
	// 本机发布时按实际资料范围核对。恢复、跨端作答不再要求持有原件或原工作区的浏览器许可。
	if clip := src.Reading.Clip; clip != (MediaClip{}) && !clip.matches(items[0].Value) {
		return errors.New("片段超出课程范围或媒体版本已变化，请重新选取")
	}
	return nil
}

// ReadingReference 用于训练列表回看题目出处。标题只在当前资料可用时显示，不携带正文、完整路径和其他目标的关联。
type ReadingReference struct {
	Title   string `json:"title,omitempty"`
	Edition string `json:"edition,omitempty"`
	Status  string `json:"status"`
}

// Reference 接收可能缺失的资料投影 item，返回本题的定位状态，无错误。即使同名资料存在，也只认发布时记录的稳定编号。
// 行号无法证明原文没有变动，版本不一致时保留旧定位并提示核对，不能擅自宣布新位置等价。
func (src TutorSource) Reference(item *MaterialState) ReadingReference {
	if item == nil || item.Material != src.ID || item.Status != "active" {
		return ReadingReference{Status: "unavailable"}
	}
	ref := ReadingReference{Title: item.Value.Title, Edition: item.Value.Source.Edition, Status: "current"}
	if !slices.Equal(item.Heads, src.Heads) {
		ref.Status = "changed"
	}
	return ref
}

// ReadingSources 无参数，返回按题目版本索引的书目来源，无错误。修订后旧版本不在目录中，仍须解析交卷反馈的旧版定位。
func (b DrillBoard) ReadingSources() map[string]*TutorSource {
	sources := map[string]*TutorSource{}
	// collect 接收一版题目 q，无返回值和异常。多次作答引用相同版本时只收集一次。
	collect := func(q ExerciseVersion) {
		if q.Variation != nil && q.Variation.Reading != nil && sources[q.ID] == nil {
			sources[q.ID] = q.Variation.ReadingSource()
		}
	}
	for _, q := range b.Catalog {
		collect(q)
	}
	for _, a := range b.Attempts {
		collect(a.Question)
	}
	return sources
}
