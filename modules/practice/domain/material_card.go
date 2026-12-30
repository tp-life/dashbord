// 从学习资料手写问答卡。制卡只引用已核对的一个版本，不生成原文、不推断答案，不会把其他卡或历史评分复制到新卡。
package domain

import (
	"errors"
	"slices"
	"strings"
	"unicode/utf8"
)

// MaterialCardDraft 是用户明确确认的一张问答卡。每次提交只允许一个来源，之后可在卡片管理中逐个增加其他出处。
type MaterialCardDraft struct {
	Clip     MediaClip `json:"clip,omitzero"`
	Section  string    `json:"section,omitempty"`
	ID       string    `json:"id"`
	Material string    `json:"material"`
	Parents  []string  `json:"parents"`
	Front    string    `json:"front"`
	Back     string    `json:"back"`
	Deck     string    `json:"deck"`
	Tags     []string  `json:"tags"`
}

// Prepare 接收无额外参数，返回清理边缘空白的副本、幂等摘要及字段错误。卡面只由卡片保存，资料历史仅保留请求摘要和卡号。
func (d MaterialCardDraft) Prepare() (MaterialCardDraft, string, error) {
	d.Front = strings.TrimSpace(d.Front)
	d.Back = strings.TrimSpace(d.Back)
	if d.Front == "" || d.Back == "" || utf8.RuneCountInString(d.Front) > 4000 || utf8.RuneCountInString(d.Back) > 16000 {
		return d, "", errors.New("请填写问题和答案，分别限 4000、16000 字")
	}
	if len(d.ID) != 36 || len(d.Material) != 36 || len(d.Parents) == 0 || len(d.Parents) > 1024 || d.Deck == "" || len(d.Deck) > 128 {
		return d, "", errors.New("请重新核对资料版本与牌组")
	}
	if len(d.Tags) > 32 {
		return d, "", errors.New("最多可添加 32 个标签")
	}
	seen := map[string]bool{}
	for _, t := range d.Tags {
		if t == "" || strings.TrimSpace(t) != t || utf8.RuneCountInString(t) > 40 || strings.ContainsAny(t, ",，\n") || seen[t] {
			return d, "", errors.New("标签不能重复，每个标签限 40 字")
		}
		seen[t] = true
	}
	key := stableKey("practice-material-card-v1", d.Material, stableKey(d.Parents...), d.Deck, d.Front, d.Back, stableKey(d.Tags...))
	// 旧版手写制卡的回执保持原样。带章节位置时把定位纳入请求身份，防止重试错绑同名章节。
	if d.Section != "" {
		key = stableKey(key, d.Section)
	}
	if d.Clip != (MediaClip{}) && (d.Section != "" || !d.Clip.valid()) {
		return d, "", errors.New("请重新选择有效的媒体片段，不能混用文本章节")
	}
	return d, d.Clip.requestKey(key), nil
}

// PlanCitation 接收本份资料历史、请求摘要、服务端分配的卡号与当前秒数。返回引用修订、是否已提交及冲突错误。
// 先核对回执，再验证当前资料，避免丢失响应后重试覆盖已经编辑或删除的卡片。来源只取自原资料，媒体片段必须落在该版本登记的范围内。
func (d MaterialCardDraft) PlanCitation(rows []MaterialRevision, key, card string, at int64) (MaterialRevision, bool, error) {
	var zero MaterialRevision
	for _, r := range rows {
		if r.ID != d.ID {
			continue
		}
		if r.Citation != nil && r.Citation.CreationKey == key && !r.Citation.Detach {
			return r, true, nil
		}
		return zero, false, errors.New("此操作号已用于其他内容，请重新核对")
	}
	states, err := MaterialHistory(rows)
	if err != nil {
		return zero, false, err
	}
	if len(states) != 1 || states[0].Material != d.Material || states[0].Status != "active" || !slices.Equal(states[0].Heads, d.Parents) {
		return zero, false, errors.New("资料已变化，请核对当前位置后再制卡")
	}
	cmd := MaterialCommand{ID: d.ID, Material: d.Material, Parents: d.Parents, Value: states[0].Value, Citation: &CardCitation{Card: card, CreationKey: key, Section: d.Section, Clip: d.Clip}}
	r, err := NextMaterial(rows, nil, cmd, at)
	return r, false, err
}
