// 离线试卷是训练会话的只读投影，按开卷时固定的版本和顺序派发，不能改变训练进度或独立作答资格。
package domain

import (
	"errors"
	"slices"
)

// OfflineQuestion 仅允许渲染题目需要的字段。显式白名单可防后续新增解析、变式来源或评分字段随下载泄露。
type OfflineQuestion struct {
	Subject string   `json:"subject,omitempty"`
	ID      string   `json:"id"`
	Version int      `json:"version"`
	Kind    string   `json:"kind"`
	Prompt  string   `json:"prompt"`
	Options []string `json:"options,omitempty"`
}

// OfflinePaper 从当前未完成题起连续切片。只有首题可以附带本人此前保存的回答，后续题一律以空白开始。
type OfflinePaper struct {
	Session   string            `json:"session"`
	Head      string            `json:"head"`
	Title     string            `json:"title"`
	Position  int               `json:"position"`
	Total     int               `json:"total"`
	Questions []OfflineQuestion `json:"questions"`
	Answer    string            `json:"answer"`
	Raw       string            `json:"raw,omitempty"`
	Unsure    bool              `json:"unsure,omitempty"`
}

// DownloadPaper 接收会话头标识 head 和含当前题的数量 count，返回可独立作答的范围。过期、受限模式、缺题和越界均拒绝整批。
func (b DrillBoard) DownloadPaper(head string, count int) (OfflinePaper, error) {
	for _, s := range b.Sessions {
		if s.Head != head {
			continue
		}
		// 这些模式的出题时点、时限或随机性影响评价。即使直接调用下载接口也不能绕开正常派题。
		if s.Set == nil || s.Set.Spot || s.Deadline != 0 || !slices.Contains([]string{"strict", "read", "retest"}, s.Set.Mode) {
			return OfflinePaper{}, errors.New("考试、抽查和诊断不能下载试卷")
		}
		start := len(s.Results)
		if s.Paused || s.Current == nil || start >= len(s.Set.Items) || s.Current.ID != s.Set.Items[start] {
			return OfflinePaper{}, errors.New("请先恢复一场未完成的训练")
		}
		if count < 1 || count > len(s.Set.Items)-start {
			return OfflinePaper{}, errors.New("下载范围已变化，请核对剩余题数")
		}
		paper := OfflinePaper{Session: s.Session, Head: s.Head, Title: s.Set.Title, Position: start + 1, Total: len(s.Set.Items), Answer: s.Answer, Raw: s.Raw, Unsure: s.Unsure}
		// 题库首页只显示最新版。沿会话里的题号读取不可变修订，防止更新题目后用新题面回答旧版本。
		for _, id := range s.Set.Items[start : start+count] {
			e, ok := b.Events[id]
			if !ok || e.Exercise == nil || e.Action != "exercise" {
				return OfflinePaper{}, errors.New("试卷版本尚未同步完整，请稍后再下载")
			}
			q := e.Exercise
			paper.Questions = append(paper.Questions, OfflineQuestion{ID: id, Version: e.Seq, Subject: q.Subject, Kind: q.Kind, Prompt: q.Prompt, Options: slices.Clone(q.Options)})
		}
		return paper, nil
	}
	return OfflinePaper{}, errors.New("训练进度已经变化，请重新进入当前分支")
}
