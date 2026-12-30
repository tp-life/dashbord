// 资料交换只处理书目。公开包没有学习进度、关系、卡片、原文或任务字段。文件内的来源编号不能作为本库写入目标。
package domain

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
)

// ExchangeIssue 只承载可向用户展示的输入或并发错误，不包含数据库、路径或原文件内容。
type ExchangeIssue string

// Error 无参数，返回可读原因，不访问外部服务。
func (e ExchangeIssue) Error() string { return string(e) }

const MaterialPackVersion = "practice.materials.v1"

// PublicMaterial 的 Ref 仅用于辨别包内来源。公开范围必须由用户逐份选择，默认仅输出书目和格式。
type PublicMaterial struct {
	Ref     string         `json:"ref"`
	Title   string         `json:"title"`
	Subject string         `json:"subject"`
	Tags    []string       `json:"tags"`
	Source  MaterialSource `json:"source"`
}

// MaterialPack 是不携带附件的第一版清单。校验值防止静默损坏，不证明文件来自可信作者。
type MaterialPack struct {
	Format      string           `json:"format"`
	Items       []PublicMaterial `json:"items"`
	Attachments []string         `json:"attachments"`
	Omitted     []string         `json:"omitted"`
	Checksum    string           `json:"checksum"`
}

// PublicEntry 接收是否明确允许分享定位的标志，返回独立的书目快照，不原地清除用户资料或读取原件，无错误。
func (s MaterialState) PublicEntry(position bool) PublicMaterial {
	v := s.Value
	source := MaterialSource{Format: v.Source.Format}
	// 公开定位许可仅覆盖手填字段，原件标记与指纹绝不能通过书目包传播。
	if position && v.Source.Mark == "" && v.Source.Repo == "" {
		source = v.Source
	}
	return PublicMaterial{Ref: stableKey(MaterialPackVersion, "ref", s.Material), Title: v.Title, Subject: v.Subject, Tags: slices.Clone(v.Tags), Source: source}
}

// packDigest 接收仅由值类型组成的清单，返回不含校验字段的稳定摘要。序列化不涉及动态类型，不产生外部错误。
func packDigest(pack MaterialPack) string {
	pack.Checksum = ""
	raw, _ := json.Marshal(pack)
	return stableKey(string(raw))
}

// NewMaterialPack 接收已按逐项许可裁剪的资料，返回包含损失清单的交换包。无外部错误，传输层负责最终字节上限。
func NewMaterialPack(items []PublicMaterial) MaterialPack {
	pack := MaterialPack{Format: MaterialPackVersion, Items: items, Attachments: []string{}, Omitted: []string{"originals", "private_positions", "permissions", "progress", "links", "citations", "history", "jobs"}}
	pack.Checksum = packDigest(pack)
	return pack
}

// CheckManifest 无参数，返回版本、附件、条数、重复引用或内容完整性错误。文件不能通过引用覆盖另一份同名资料。
func (p MaterialPack) CheckManifest() error {
	if p.Format != MaterialPackVersion || len(p.Items) < 1 || len(p.Items) > 200 || p.Attachments == nil || len(p.Attachments) > 0 || !slices.Equal(p.Omitted, NewMaterialPack(nil).Omitted) {
		return ExchangeIssue("仅支持无附件的 practice.materials.v1 书目包，每包 1 至 200 份")
	}
	if p.Checksum != packDigest(p) {
		return ExchangeIssue("资料包校验失败，请重新导出或使用 CSV 编辑后导入")
	}
	seen := map[string]bool{}
	for _, item := range p.Items {
		if item.Source.Mark != "" || item.Source.Stamp != "" || item.Source.Repo != "" {
			return ExchangeIssue("资料包不能指定私有阅读标记或仓库定位")
		}
		if _, err := hex.DecodeString(item.Ref); err != nil || len(item.Ref) != 64 || seen[item.Ref] {
			return ExchangeIssue("资料包引用无效或重复")
		}
		seen[item.Ref] = true
	}
	return nil
}

// PackCandidate 是本地可能匹配的资料。仅在确实能增加标签或补空学科时提供合并，版本列表参与确认摘要。
type PackCandidate struct {
	ID      string   `json:"id"`
	Heads   []string `json:"heads"`
	Title   string   `json:"title"`
	Subject string   `json:"subject"`
	Edition string   `json:"edition"`
	Extra   []string `json:"extra,omitempty"`
	Fill    string   `json:"fill,omitempty"`
}

// MaterialPackRow 是只读预览。Key 根据便携内容计算，不信任外部给出的编号，也不受 CSV 列顺序影响。
type MaterialPackRow struct {
	Item    PublicMaterial  `json:"item"`
	Key     string          `json:"key"`
	Status  string          `json:"status"`
	Reason  string          `json:"reason,omitempty"`
	Matches []PackCandidate `json:"matches,omitempty"`
}

// MaterialChoice 指向预览行。Target 只能是本次预览实际列出的合并目标，空串表示创建独立资料。
type MaterialChoice struct {
	Index  int    `json:"index"`
	Target string `json:"target,omitempty"`
}

// MaterialPackPreview 保留确认所需的精确范围。用户点击前不创建保护点、资料、任务或同步意图。
type MaterialPackPreview struct {
	Digest string            `json:"digest"`
	Rows   []MaterialPackRow `json:"rows"`
}

// packValue 接收外部书目，返回从未学习、没有关联的新值，标签统一排序。无错误，合法性由既有资料规则检查。
func packValue(item PublicMaterial) MaterialValue {
	tags := append([]string{}, item.Tags...)
	slices.Sort(tags)
	return MaterialValue{Title: item.Title, Subject: item.Subject, Tags: tags, Source: item.Source, Progress: MaterialProgress{State: "new"}, Links: []MaterialLink{}}
}

// packageID 接收命名空间及输入，返回确定性的自定义 UUID。两端独立导入相同项应得到相同修订，不能依赖本机时间或行号，无错误。
func packageID(parts ...string) string {
	key := stableKey(append([]string{MaterialPackVersion}, parts...)...)
	return key[:8] + "-" + key[8:12] + "-8" + key[13:16] + "-a" + key[17:20] + "-" + key[20:32]
}

// PackEntryKey 接收公开书目，返回只依赖内容的去重键。不同导出文件与同一文件的重复行共用判定，无外部错误。
func PackEntryKey(item PublicMaterial) string {
	raw, _ := json.Marshal(packValue(item))
	return stableKey(MaterialPackVersion, string(raw))
}

// inspectCandidate 接收来源与目标，返回可见差异。只补足空学科和缺失标签，已有定位、进度与引用不会被导入覆盖。
func inspectCandidate(item PublicMaterial, state MaterialState) PackCandidate {
	v := state.Value
	c := PackCandidate{ID: state.Material, Title: v.Title, Heads: state.Heads, Subject: v.Subject, Edition: v.Source.Edition}
	if v.Subject == "" {
		c.Fill = item.Subject
	}
	for _, tag := range item.Tags {
		if !slices.Contains(v.Tags, tag) {
			c.Extra = append(c.Extra, tag)
		}
	}
	if len(c.Extra)+len(v.Tags) > 32 {
		c.Extra = nil
		c.Fill = ""
	}
	return c
}

// InspectMaterials 接收解析后的行、各行格式错误和同一事务的资料投影，返回可核对的逐项结果或范围错误。
// 同名项目不会自动合并，已导入记录即使后来被移除或撤销仍须防重。未通过映射的行只能跳过。
func InspectMaterials(items []PublicMaterial, issues map[int]string, states []MaterialState) (MaterialPackPreview, error) {
	var out MaterialPackPreview
	if len(items) < 1 || len(items) > 200 {
		return out, ExchangeIssue("每次请选择 1 至 200 份资料")
	}
	known := map[string]bool{}
	// 引用只由本库稳定标识推导一次。外部提供的摘要最多触发核对，不能直接成为写入目标。
	refs := map[string]string{}
	clues := map[string][len(materialReasons)]string{}
	for _, state := range states {
		if state.Status == "active" {
			clues[state.Material] = materialClues(state.Value)
			refs[state.Material] = stableKey(MaterialPackVersion, "ref", state.Material)
		}
		for _, r := range state.History {
			if r.ImportKey != "" {
				known[r.ImportKey] = true
			}
		}
	}
	// 同一文件内同名或同链接的不同版本都需要核对，不依赖文件行序替用户选定首行。
	// 完全重复项由内容摘要处理，不影响第一份有效记录的默认选择。
	sources := [len(materialReasons)]map[string]int{}
	for i := range sources {
		sources[i] = map[string]int{}
	}
	origins := map[string]int{}
	for i, item := range items {
		v := packValue(item)
		item.Tags = v.Tags
		key := PackEntryKey(item)
		row := MaterialPackRow{Item: item, Key: key, Status: "new"}
		// 采用正式资料首版约束，确保预览通过后不会因空值、非法路径或越界时间在写入阶段悄悄改变定位。
		id := packageID("create", key)
		candidate := MaterialRevision{MaterialCommand: MaterialCommand{ID: id, Material: id, Value: v}, Seq: 1, At: 1}
		if issues[i] != "" {
			row.Status, row.Reason = "invalid", issues[i]
		} else if err := candidate.Validate(); err != nil {
			row.Status, row.Reason = "invalid", err.Error()
		} else if known[key] {
			row.Status, row.Reason = "seen", "包内重复或曾经导入，已跳过。已撤销的资料可在历史中核对"
		} else {
			known[key] = true
			// check 接收一种匹配索引和当前行的非空标识，无返回值或外部错误。重复时同时撤销两行的自动勾选。
			check := func(index map[string]int, value string) {
				if value == "" {
					return
				}
				if first, ok := index[value]; ok {
					previous := &out.Rows[first]
					if previous.Status == "new" {
						previous.Status = "conflict"
					}
					row.Status = "conflict"
					row.Reason = fmt.Sprintf("与文件内第 %d 项同名、同书名别名、同链接、同仓库定位或同引用，请核对后选择", first+1)
					previous.Reason = "文件中另有同名、同书名别名、同链接、同仓库定位或同引用的资料，请核对后选择"
				} else {
					index[value] = i
				}
			}
			keys := materialClues(v)
			for i, key := range keys {
				check(sources[i], key)
			}
			check(origins, item.Ref)
			for _, s := range states {
				old := s.Value
				if s.Status != "active" {
					continue
				}
				if !sharedClue(keys, clues[s.Material]) && item.Ref != refs[s.Material] {
					continue
				}
				if row.Status == "new" {
					row.Status = "conflict"
				}
				if v.Title == old.Title && v.Subject == old.Subject && slices.Equal(v.Tags, old.Tags) && (v.Source == old.Source || v.Source == (MaterialSource{Format: old.Source.Format})) {
					row.Status = "duplicate"
				}
				row.Matches = append(row.Matches, inspectCandidate(item, s))
			}
		}
		out.Rows = append(out.Rows, row)
	}
	raw, _ := json.Marshal(out.Rows)
	out.Digest = stableKey(MaterialPackVersion, string(raw))
	return out, nil
}

// ImportedAt 是交换格式的基准秒，并非用户实际导入时间。跨设备执行同一动作时回执、内容和同步摘要必须全部相等。
const ImportedAt int64 = 1767225600

// ImportMaterials 接收预览摘要、选择与最新资料快照，返回全部待追加修订或明确的失败行。先完成全部领域校验再交给事务写入。
func (p MaterialPackPreview) ImportMaterials(digest string, choices []MaterialChoice, states []MaterialState) ([]MaterialRevision, error) {
	if p.Digest != digest || len(choices) == 0 || len(choices) > len(p.Rows) {
		return nil, ExchangeIssue("预览或选择已变化，请重新预检资料")
	}
	byID := map[string]MaterialState{}
	for _, s := range states {
		byID[s.Material] = s
	}
	used := map[string]bool{}
	var result []MaterialRevision
	for _, choice := range choices {
		i := choice.Index
		if i < 0 || i >= len(p.Rows) {
			return nil, ExchangeIssue("选择超出预览范围")
		}
		row := p.Rows[i]
		if used[row.Key] || row.Status == "invalid" || row.Status == "seen" {
			return nil, ExchangeIssue(fmt.Sprintf("第 %d 项不可重复导入", i+1))
		}
		used[row.Key] = true
		id := packageID("create", row.Key)
		cmd := MaterialCommand{ID: id, Material: id, Value: packValue(row.Item)}
		if choice.Target != "" {
			matched := false
			s := byID[choice.Target]
			for _, c := range row.Matches {
				if c.ID != choice.Target || len(c.Extra) == 0 && c.Fill == "" {
					continue
				}
				matched = true
				value := s.Value
				value.Tags = append(slices.Clone(value.Tags), c.Extra...)
				if c.Fill != "" {
					value.Subject = c.Fill
				}
				cmd = MaterialCommand{ID: packageID("merge", row.Key, c.ID, stableKey(c.Heads...)), Material: c.ID, Parents: c.Heads, Value: value}
				break
			}
			if !matched {
				return nil, ExchangeIssue(fmt.Sprintf("第 %d 项没有可合并的新增字段", i+1))
			}
		}
		if used[cmd.Material] || choice.Target == "" && byID[id].Material != "" {
			return nil, ExchangeIssue(fmt.Sprintf("第 %d 项与其他选择指向同一资料，请分批处理", i+1))
		}
		used[cmd.Material] = true
		rev, err := NextMaterial(byID[cmd.Material].History, nil, cmd, ImportedAt)
		if err != nil {
			return nil, ExchangeIssue(fmt.Sprintf("第 %d 项未通过核对，请重新预检", i+1))
		}
		rev.ImportKey = row.Key
		result = append(result, rev)
	}
	return result, nil
}
