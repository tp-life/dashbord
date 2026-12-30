// 导师长期记忆聚合只存用户确认的条目。修订标识用于因果合并，授权、调用流水和临时模型输出不属于可携带的记忆。
package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"
)

// MemoryFact 是用户可以校正的陈述。原始证据留在管理界面，导师只收到正文、事实或推断标记和另行许可的临时统计。
type MemoryFact struct {
	Text     string         `json:"text"`
	Source   string         `json:"source"`
	Category string         `json:"category"`
	Inferred bool           `json:"inferred"`
	Goal     string         `json:"goal,omitempty"`
	Purpose  string         `json:"purpose"`
	Records  []MemorySource `json:"records,omitempty"`
}

// MemoryHead 是一份仍未被后续复核覆盖的版本。过期时间使用服务端绝对秒，跨设备不因时区变化延长授权。
type MemoryHead struct {
	MemoryFact
	Revision string `json:"revision"`
	Reviewed int64  `json:"reviewed"`
	Expires  int64  `json:"expires"`
}

// Memory 以稳定编号独立合并。Seen 只保留看过的版本号，覆盖和删除不会在应用层继续保留旧正文。
type Memory struct {
	ID     string       `json:"id"`
	Seen   []string     `json:"seen,omitempty"`
	Heads  []MemoryHead `json:"heads,omitempty"`
	Erased bool         `json:"erased,omitempty"`
	Bans   []string     `json:"bans,omitempty"`
}

// MemoryRef 表示一次明确选择，不传入可伪造的陈述正文。
type MemoryRef struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}

// MemoryKey 接收原句，返回去除空白并统一大小写后的摘要，不返回原文。只用于阻止相同陈述再次入库，不能识别同义改写。
func MemoryKey(text string) string {
	digest := sha256.Sum256([]byte(strings.ToLower(strings.Join(strings.Fields(text), ""))))
	return hex.EncodeToString(digest[:])
}

// Version 无参数，返回所有当前分支的对比标识。结构仅含可编码的标量与切片，无编码错误。
func (m Memory) Version() string {
	raw, _ := json.Marshal(m)
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

// Validate 无参数，验证归档与远端消息。已删除记录只允许保留禁止摘要，不得借不可见的旧版本携带正文。
func (m Memory) Validate() error {
	if m.ID == "" || !slices.IsSorted(m.Seen) || !slices.IsSorted(m.Bans) {
		return errors.New("记忆标识或修订顺序不正确")
	}
	if m.Erased {
		if len(m.Heads)+len(m.Seen) > 0 {
			return errors.New("删除标记不能携带正文或修订")
		}
		for i, b := range m.Bans {
			if _, err := hex.DecodeString(b); err != nil || len(b) != 64 || strings.ToLower(b) != b || i > 0 && b == m.Bans[i-1] {
				return errors.New("无效的禁止记录")
			}
		}
		return nil
	}
	if len(m.Heads) == 0 || len(m.Bans) > 0 {
		return errors.New("记忆缺少有效版本")
	}
	for i, v := range m.Seen {
		if v == "" || i > 0 && v == m.Seen[i-1] {
			return errors.New("重复的记忆修订")
		}
	}
	for i, h := range m.Heads {
		if _, ok := slices.BinarySearch(m.Seen, h.Revision); !ok || i > 0 && h.Revision <= m.Heads[i-1].Revision {
			return errors.New("记忆分支标识不完整")
		}
		if strings.TrimSpace(h.Text) == "" || strings.TrimSpace(h.Source) == "" || utf8.RuneCountInString(h.Text) > 1000 || utf8.RuneCountInString(h.Source) > 500 {
			return errors.New("请填写记忆正文（最多 1000 字）与来源（最多 500 字）")
		}
		if !slices.Contains([]string{"background", "goal", "preference", "pace", "question", "mastery", "error", "habit"}, h.Category) || !slices.Contains([]string{"coach", "diagnose", "route", "exercise"}, h.Purpose) {
			return errors.New("请指定记忆分类和使用范围")
		}
		if err := validateSources(h.Records); err != nil {
			return err
		}
		if h.Reviewed <= 0 || h.Expires <= h.Reviewed || h.Expires-h.Reviewed > 365*86400 {
			return errors.New("有效期须在一年以内")
		}
	}
	return nil
}

// Review 接收复核后的事实、全新版本号、当前时刻与有效天数，返回替换所有已知分支的记忆。过期后可复核，已删除身份永久失效。
func (m Memory) Review(f MemoryFact, rev string, now int64, days int) (Memory, error) {
	if m.Erased || rev == "" || slices.Contains(m.Seen, rev) || days < 1 || days > 365 {
		return Memory{}, errors.New("记忆已删除、版本重复或期限不正确")
	}
	// 空列表与旧版省略字段规范成一种表示，避免同一个版本在解码或合并后误报异文。
	if len(f.Records) == 0 {
		f.Records = nil
	}
	m.Seen = append(slices.Clone(m.Seen), rev)
	slices.Sort(m.Seen)
	m.Heads = []MemoryHead{{MemoryFact: f, Revision: rev, Reviewed: now, Expires: now + int64(days)*86400}}
	return m, m.Validate()
}

// Erase 接收是否禁止再次记忆，返回清除正文后的永久删除记录。禁止时覆盖所有待复核分支，保留原始学习证据不变。
func (m Memory) Erase(ban bool) Memory {
	out := Memory{ID: m.ID, Erased: true, Bans: slices.Clone(m.Bans)}
	if ban {
		for _, h := range m.Heads {
			out.Bans = append(out.Bans, MemoryKey(h.Text))
		}
		slices.Sort(out.Bans)
		out.Bans = slices.Compact(out.Bans)
	}
	return out
}

// MergeMemory 接收同一条目的两个版本，返回确定性的合并结果或非法修订错误。删除永久优先，不按设备时间戳覆盖离线修改。
func MergeMemory(a, b Memory) (Memory, error) {
	if a.ID != b.ID || a.Validate() != nil || b.Validate() != nil {
		return Memory{}, errors.New("记忆版本无效")
	}
	if a.Erased || b.Erased {
		out := a.Erase(false)
		out.Bans = append(out.Bans, b.Bans...)
		slices.Sort(out.Bans)
		out.Bans = slices.Compact(out.Bans)
		return out, nil
	}
	out := Memory{ID: a.ID, Seen: append(slices.Clone(a.Seen), b.Seen...)}
	slices.Sort(out.Seen)
	out.Seen = slices.Compact(out.Seen)
	// 已经见过却不再是当前分支的版本，说明它已被明确修订。并发产生且对方未见的版本须保留供人工核对。
	heads := map[string]MemoryHead{}
	for _, pair := range [][2]Memory{{a, b}, {b, a}} {
		for _, h := range pair[0].Heads {
			if old, ok := heads[h.Revision]; ok && !reflect.DeepEqual(old, h) {
				return Memory{}, errors.New("同一修订包含不同记忆")
			}
			if _, seen := slices.BinarySearch(pair[1].Seen, h.Revision); seen {
				i, ok := slices.BinarySearchFunc(pair[1].Heads, h.Revision, compareMemoryHead)
				if !ok {
					continue
				}
				if !reflect.DeepEqual(pair[1].Heads[i], h) {
					return Memory{}, errors.New("记忆修订内容不一致")
				}
			}
			heads[h.Revision] = h
		}
	}
	for _, id := range out.Seen {
		if h, ok := heads[id]; ok {
			out.Heads = append(out.Heads, h)
		}
	}
	return out, out.Validate()
}

// compareMemoryHead 接收分支和目标修订号，返回稳定字典序比较结果，二分查找不依赖设备时间，无错误。
func compareMemoryHead(h MemoryHead, id string) int { return strings.Compare(h.Revision, id) }

// Recall 接收版本、用途、目标、禁止摘要和当前秒，返回无关联的手填陈述或授权错误。有关联的记忆必须通过依据校验。
func (m Memory) Recall(ref MemoryRef, purpose, goal string, banned map[string]bool, now int64) (string, error) {
	if len(m.Heads) == 1 && len(m.Heads[0].Records) > 0 {
		return "", errors.New("请先核对本机依据范围")
	}
	return m.CheckScope(ref, purpose, goal, banned, now)
}

// CheckScope 接收记忆版本、用途、目标、禁止项与当前时刻，返回独立陈述或范围错误。只检查条目本身，不代替关联依据的授权检查。
func (m Memory) CheckScope(ref MemoryRef, purpose, goal string, banned map[string]bool, now int64) (string, error) {
	if m.ID != ref.ID || m.Version() != ref.Version || m.Erased || len(m.Heads) != 1 {
		return "", errors.New("记忆已变化或需要先复核")
	}
	h := m.Heads[0]
	if banned[MemoryKey(h.Text)] || h.Goal != "" && h.Goal != goal || h.Purpose != purpose || now < h.Reviewed || now >= h.Expires {
		return "", errors.New("记忆已过期、被禁止或不适用于本次辅导")
	}
	if h.Inferred {
		return "推断（不确定）：" + h.Text, nil
	}
	return "本人确认：" + h.Text, nil
}
