// 卡片交换只接受题面、答案、卡型和标签。外部牌组号、媒体路径、模板与学习排期均无写权限。
package domain

import (
	"cmp"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// PortableCard 表示已按列映射的纯文本笔记。一个挖空笔记对应一张本地卡，挖空序号仍各自评分。
type PortableCard struct {
	Front string   `json:"front"`
	Back  string   `json:"back"`
	Kind  string   `json:"kind"`
	Tags  []string `json:"tags"`
}

// IncomingCard 只在本次请求中提供来源与损失预览。外部模板和媒体不能进入正式卡片。
type IncomingCard struct {
	PortableCard
	Deck      string   `json:"deck,omitempty"`
	Model     string   `json:"model,omitempty"`
	Fields    []string `json:"fields,omitempty"`
	Media     bool     `json:"media,omitempty"`
	Scheduled bool     `json:"scheduled,omitempty"`
	Siblings  int      `json:"siblings,omitempty"`
	Issue     string   `json:"issue,omitempty"`
}

// CardHead 是仓储交给交换用例的普通卡快照。Version 覆盖可编辑字段及其版本，Used 阻止收回已有作答或关联的新卡。
type CardHead struct {
	PortableCard
	ID, Deck, Status, Version string
	Used                      bool
}

// CardMatch 对同正面卡逐张展示答案差异。只有题型和答案都一致才允许追加缺失标签。
type CardMatch struct {
	ID      string   `json:"id"`
	Back    string   `json:"back"`
	Version string   `json:"version"`
	Extra   []string `json:"extra,omitempty"`
}

// CardPackRow 是导入预检结果，不接收文件内伪造的写入决定。
type CardPackRow struct {
	IncomingCard
	Key     string      `json:"key"`
	Status  string      `json:"status"`
	Matches []CardMatch `json:"matches,omitempty"`
}

// CardPreview 绑定目标牌组与当前字段映射后的全部行，避免预览后另一端修改答案造成误合并。
type CardPreview struct {
	Digest string        `json:"digest"`
	Rows   []CardPackRow `json:"rows"`
}

// CardPick 的空目标表示明确创建独立卡。有目标时只允许预检列出的同问同答卡。
type CardPick struct {
	Index  int    `json:"index"`
	Target string `json:"target,omitempty"`
}

var cardBlank = regexp.MustCompile(`\{\{c[1-9][0-9]{0,4}::[^{}]+\}\}`)

// normalize 无参数，按本地复习器可识别的语法验证并整理卡片。错误记录到行内，可跳过，绝不自动猜测无效挖空的答案。
func (c *IncomingCard) normalize() {
	c.Front = strings.TrimSpace(c.Front)
	c.Tags = append([]string{}, c.Tags...)
	slices.Sort(c.Tags)
	c.Tags = slices.Compact(c.Tags)
	if c.Issue != "" {
		return
	}
	if c.Front == "" || utf8.RuneCountInString(c.Front) > 4000 || utf8.RuneCountInString(c.Back) > 16000 {
		c.Issue = "正面不能为空，正反面分别限 4000、16000 字"
		return
	}
	if len(c.Tags) > 32 {
		c.Issue = "标签超过 32 个"
		return
	}
	for _, s := range c.Tags {
		if s == "" || strings.TrimSpace(s) != s || utf8.RuneCountInString(s) > 40 || strings.ContainsAny(s, "\n\r\t") {
			c.Issue = "标签为空、过长或含控制符"
			return
		}
	}
	if c.Kind == "" {
		c.Kind = "qa"
	}
	if strings.Contains(c.Front, "{{c") || c.Kind == "cloze" {
		blanks := cardBlank.FindAllString(c.Front, 129)
		if len(blanks) == 0 || len(blanks) > 128 || strings.Contains(cardBlank.ReplaceAllString(c.Front, ""), "{{c") {
			c.Issue = "请先整理嵌套、残缺或过多的挖空"
			return
		}
		for _, blank := range blanks {
			if strings.TrimSpace(strings.Split(blank, "::")[1]) == "" {
				c.Issue = "挖空缺少答案"
				return
			}
		}
		c.Kind = "cloze"
	}
	if c.Kind != "cloze" && c.Kind != "qa" && c.Kind != "concept" {
		c.Issue = "无法识别卡型"
	}
}

// exchangeHash 接收只含基础值的固定结构，返回可跨设备复算的摘要。此处没有浮点数、外部编码器或失败分支。
func exchangeHash(v any) string {
	raw, _ := json.Marshal(v)
	return stableKey("practice.cards.v1", string(raw))
}

// InspectCards 接收目标牌组、外部行、本地普通卡与保护点，返回只读预览或容量错误。相同内容不受来源行号及顺序影响。
func InspectCards(deck string, input []IncomingCard, cards []CardHead, receipts []CardReceipt) (CardPreview, error) {
	var out CardPreview
	if deck == "" || len(deck) > 128 || len(input) < 1 || len(input) > 500 {
		return out, ExchangeIssue("请选择牌组并提供 1 至 500 条笔记")
	}
	known := map[string]bool{}
	for _, b := range receipts {
		for _, e := range b.Entries {
			known[e.Key] = true
		}
	}
	byFront := map[string][]CardHead{}
	for _, c := range cards {
		if c.Deck == deck && c.Status != "withdrawn" {
			byFront[c.Front] = append(byFront[c.Front], c)
		}
	}
	first := map[string]int{}
	for i, c := range input {
		c.normalize()
		key := stableKey("card-entry", deck, exchangeHash(c.PortableCard))
		row := CardPackRow{IncomingCard: c, Key: key, Status: "new"}
		switch {
		case c.Issue != "":
			row.Status = "invalid"
		case known[key]:
			row.Status = "seen"
		default:
			known[key] = true
			if prior, ok := first[c.Front]; ok {
				row.Status = "conflict"
				if out.Rows[prior].Status == "new" {
					out.Rows[prior].Status = "conflict"
				}
			} else {
				first[c.Front] = i
			}
			// 限制同题候选展开量，避免一份文件和大量同题本地副本产生乘积级响应。
			if len(byFront[c.Front]) > 12 {
				row.Status = "invalid"
				row.Issue = "同题候选超过 12 张，请先整理牌组"
				break
			}
			for _, old := range byFront[c.Front] {
				if row.Status == "new" {
					row.Status = "conflict"
				}
				m := CardMatch{ID: old.ID, Version: old.Version, Back: old.Back}
				// 匹配使用完整版本，只返回短摘要，避免同题大量副本重复发送整篇答案。
				if utf8.RuneCountInString(m.Back) > 300 {
					m.Back = string([]rune(m.Back)[:300]) + "…"
				}
				if old.Kind == c.Kind && old.Back == c.Back {
					row.Status = "duplicate"
					for _, t := range c.Tags {
						if !slices.Contains(old.Tags, t) {
							m.Extra = append(m.Extra, t)
						}
					}
					if len(m.Extra)+len(old.Tags) > 32 {
						m.Extra = nil
					}
				}
				row.Matches = append(row.Matches, m)
			}
			// 按卡号排序保证同一组候选即使本地更新时间不同也有相同预览。
			slices.SortFunc(row.Matches, func(a, b CardMatch) int { return cmp.Compare(a.ID, b.ID) })
		}
		out.Rows = append(out.Rows, row)
	}
	out.Digest = stableKey("card-preview", deck, exchangeHash(out.Rows))
	return out, nil
}

// CardDelta 仅保存内容摘要、目标、操作后指纹和本次追加标签数。撤销时核对全量指纹后去掉尾部增量，避免在回执中复制私人正文。
type CardDelta struct {
	Key   string `json:"key"`
	ID    string `json:"id"`
	After string `json:"after"`
	Added int    `json:"added"`
}

// CardReceipt 是不可变的增量保护点或撤销回执。Undo 指向原批次，允许同步时先收到撤销。
type CardReceipt struct {
	ID      string      `json:"id"`
	Undo    string      `json:"undo,omitempty"`
	Entries []CardDelta `json:"entries,omitempty"`
}

// CardMutation 是已验证的单卡变更。创建时使用完整卡面，合并只修改标签，撤销创建时保留可恢复的原卡。
type CardMutation struct {
	CardHead
	Create bool
}

// fingerprint 无参数，返回卡片可还原内容摘要。设备写入时钟不参与比较，跨设备同时导入后仍能识别同一份内容。
func (c CardHead) fingerprint() string {
	return exchangeHash([]any{c.ID, c.Deck, c.Status, c.PortableCard})
}

// cardCopyID 接收内容键，返回跨端稳定且与普通随机卡号隔离的卡号，无外部错误。
func cardCopyID(key string) string { return "pack-" + key }

// Validate 无参数，核对回执摘要、有序唯一性与变更范围，返回不可信同步输入错误。撤销回执不能携带另一组卡片。
func (b CardReceipt) Validate() error {
	invalid := ExchangeIssue("卡包保护点无效")
	if b.Undo != "" {
		if _, err := hex.DecodeString(b.Undo); err != nil || len(b.Undo) != 64 || b.ID != stableKey("card-undo", b.Undo) || len(b.Entries) > 0 {
			return invalid
		}
		return nil
	}
	if len(b.Entries) == 0 || len(b.Entries) > 500 || b.ID != exchangeHash(b.Entries) {
		return invalid
	}
	ids := map[string]bool{}
	for i, e := range b.Entries {
		if _, err := hex.DecodeString(e.Key + e.After); err != nil || len(e.Key) != 64 || len(e.After) != 64 || e.ID == "" || len(e.ID) > 128 || ids[e.ID] || i > 0 && b.Entries[i-1].Key >= e.Key || e.Added < 0 || e.Added > 32 || e.Added == 0 && e.ID != cardCopyID(e.Key) {
			return invalid
		}
		ids[e.ID] = true
	}
	return nil
}

// Confirm 接收目标牌组、确认摘要、勾选、本地卡和过往回执。返回待保存保护点、写入内容及错误。重放只返回原保护点。
func (p CardPreview) Confirm(deck, digest string, picks []CardPick, cards []CardHead, batches []CardReceipt) (CardReceipt, []CardMutation, error) {
	var zero CardReceipt
	invalid := ExchangeIssue("请重新预检并选择有效卡片，每张卡只能操作一次")
	if digest == "" || len(picks) == 0 || len(picks) > len(p.Rows) {
		return zero, nil, invalid
	}
	chosen := map[string]string{}
	for _, pick := range picks {
		if pick.Index < 0 || pick.Index >= len(p.Rows) {
			return zero, nil, invalid
		}
		r := p.Rows[pick.Index]
		if r.Status == "invalid" {
			return zero, nil, invalid
		}
		target := pick.Target
		if target == "" {
			target = cardCopyID(r.Key)
		}
		chosen[r.Key] = target
	}
	if len(chosen) != len(picks) {
		return zero, nil, invalid
	}
	for _, b := range batches {
		if len(b.Entries) != len(chosen) {
			continue
		}
		same := true
		for _, e := range b.Entries {
			if chosen[e.Key] != e.ID {
				same = false
				break
			}
		}
		if same {
			return b, nil, nil
		}
	}
	if p.Digest != digest {
		return zero, nil, ExchangeIssue("预览已变化，请重新核对卡片")
	}
	byID := map[string]CardHead{}
	for _, c := range cards {
		byID[c.ID] = c
	}
	var receipt CardReceipt
	var writes []CardMutation
	for _, pick := range picks {
		r := p.Rows[pick.Index]
		if r.Status == "seen" {
			return zero, nil, invalid
		}
		id := chosen[r.Key]
		change := CardMutation{CardHead: CardHead{PortableCard: r.PortableCard, ID: id, Deck: deck, Status: "active"}, Create: pick.Target == ""}
		added := 0
		if change.Create {
			if byID[id].ID != "" {
				return zero, nil, invalid
			}
		} else {
			for _, m := range r.Matches {
				if m.ID == id && len(m.Extra) > 0 {
					change.CardHead = byID[id]
					change.Tags = append(slices.Clone(change.Tags), m.Extra...)
					added = len(m.Extra)
				}
			}
			if added == 0 {
				return zero, nil, invalid
			}
		}
		receipt.Entries = append(receipt.Entries, CardDelta{Key: r.Key, ID: id, After: change.fingerprint(), Added: added})
		writes = append(writes, change)
	}
	// 保护点按独立内容排序，事务仍按用户选择顺序写入，便于定位失败项。
	slices.SortFunc(receipt.Entries, func(a, b CardDelta) int { return cmp.Compare(a.Key, b.Key) })
	receipt.ID = exchangeHash(receipt.Entries)
	if receipt.Validate() != nil {
		return zero, nil, invalid
	}
	return receipt, writes, nil
}

// CardProtection 根据当前卡片重新判断可撤销性。撤销只在整批均可逆时开放，回执不代替当前卡面。
type CardProtection struct {
	ID      string         `json:"id"`
	IDs     []string       `json:"ids"`
	Created int            `json:"created"`
	Merged  int            `json:"merged"`
	Undone  bool           `json:"undone"`
	Reason  string         `json:"reason,omitempty"`
	Writes  []CardMutation `json:"-"`
}

// UndoReceipt 无参数，返回确定性的反向回执，无外部错误。两台设备同时撤销时只保留一份记录。
func (p CardProtection) UndoReceipt() CardReceipt {
	return CardReceipt{ID: stableKey("card-undo", p.ID), Undo: p.ID}
}

// CardProtections 接收全部回执和当前普通卡，返回每批保护状态。共享创建、已被复习或关联的卡不得被一键收回。
func CardProtections(batches []CardReceipt, cards []CardHead) []CardProtection {
	byID := map[string]CardHead{}
	for _, c := range cards {
		byID[c.ID] = c
	}
	owners := map[string]int{}
	undone := map[string]bool{}
	for _, b := range batches {
		if b.Undo != "" {
			undone[b.Undo] = true
		}
		for _, e := range b.Entries {
			owners[e.Key]++
		}
	}
	out := []CardProtection{}
	for _, b := range batches {
		if b.Undo != "" {
			continue
		}
		p := CardProtection{ID: b.ID, Undone: undone[b.ID]}
		for _, e := range b.Entries {
			p.IDs = append(p.IDs, e.ID)
			if e.Added == 0 {
				p.Created++
			} else {
				p.Merged++
			}
			if p.Undone {
				continue
			}
			c, ok := byID[e.ID]
			switch {
			case !ok:
				p.Reason = "卡片已删除或尚未同步，请逐项核对"
			case owners[e.Key] > 1:
				p.Reason = "其他批次共用该卡片，请逐项核对"
			case c.fingerprint() != e.After || len(c.Tags) < e.Added:
				p.Reason = "卡片内容、牌组或状态已变化，请逐项核对"
			case e.Added == 0 && c.Used:
				p.Reason = "新增卡已有评分或资料引用，请逐项核对"
			default:
				if e.Added == 0 {
					c.Status = "withdrawn"
				} else {
					c.Tags = c.Tags[:len(c.Tags)-e.Added]
				}
				p.Writes = append(p.Writes, CardMutation{CardHead: c})
			}
		}
		if p.Reason != "" {
			p.Writes = nil
		}
		out = append(out, p)
	}
	return out
}
