// 议题交换是项目任务的显式操作。平台对象身份由任务稳定主键固定，页面地址仅用于展示，不作为写入目标。
package issue

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Fields 只包含用户可以选择方向的字段。任务的优先级、验收结果、依赖等私有信息不参与比较或外发。
type Fields struct {
	Title  string   `json:"title"`
	Body   string   `json:"body"`
	Labels []string `json:"labels"`
	State  string   `json:"state"`
}

// Stamp 保存某个字段最后一次双方一致的摘要。相同版本出现不同摘要时清空摘要，要求下次重新人工核对。
type Stamp struct {
	Revision uint32 `json:"revision"`
	Digest   string `json:"digest,omitempty"`
}

// Binding 随项目任务备份。Key 为按项目和平台数字身份生成的任务键，网页与编号变更不会重建任务。
type Binding struct {
	Key    string           `json:"key"`
	Number int              `json:"number"`
	URL    string           `json:"url"`
	Base   map[string]Stamp `json:"base,omitempty"`
}

// Choices 的键为字段名，值为 pull 或 push。未选择的字段不随同一批次的其他字段修改。
type Choices map[string]string

// Plan 是用户本次选择产生的两个结果。外部适配器只能发送 Push 中列出的字段，不能上传整个本地对象。
type Plan struct {
	Local  Fields
	Remote Fields
	Push   []string
}

var names = []string{"title", "body", "labels", "state"}

// State 接收 status、reason（任务状态与结束原因），返回议题侧可比较状态，无异常。取消不能视为交付或平台关闭。
func State(status, reason string) string {
	if reason == "cancelled" {
		return "cancelled"
	}
	if status == "done" {
		return "closed"
	}
	return "open"
}

// TaskStatus 接收 status、reason（任务原状态与结束原因）、criteria（验收标准）、accepted（本次人工确认）。
// 返回目标任务状态或验收错误。即使平台已有关闭记录也不能自动完成，未变化的开放状态保留原工作列。
func (plan Plan) TaskStatus(status, reason, criteria string, accepted bool) (string, error) {
	if plan.Local.State == State(status, reason) {
		return status, nil
	}
	if plan.Local.State == "closed" {
		if !accepted || strings.TrimSpace(criteria) == "" {
			return "", errors.New("请先填写验收标准，并确认任务已通过验收")
		}
		return "done", nil
	}
	return "todo", nil
}

// Labels 接收 values（标签名称列表），返回去重有序的独立副本，无错误。标签顺序不是用户修改，空集统一表示为数组。
func Labels(values []string) []string {
	out := append([]string{}, values...)
	slices.Sort(out)
	return slices.Compact(out)
}

// ValidateLabels 接收 labels（规范化的标签集合），返回空名称、重复、控制字符或长度错误，避免不能无损往返的输入。
func ValidateLabels(labels []string) error {
	if !slices.Equal(Labels(labels), labels) {
		return errors.New("议题标签重复或顺序无效")
	}
	for _, v := range labels {
		if v == "" || strings.TrimSpace(v) != v || strings.IndexFunc(v, unicode.IsControl) >= 0 || utf8.RuneCountInString(v) > 255 {
			return errors.New("请核对标签名称、空格与长度")
		}
	}
	return nil
}

// Validate 按 id（任务稳定主键）核对来源和各字段共同版本，返回格式错误。远端消息和恢复记录不能夹带凭据或参数。
func (b *Binding) Validate(id string) error {
	if b == nil {
		return nil
	}
	u, err := url.Parse(b.URL)
	if err != nil || b.Key != id || id == "" || b.Number <= 0 || u.Hostname() == "" || u.User != nil || strings.ContainsAny(b.URL, "?#\\") || (u.Scheme != "https" && u.Scheme != "http") {
		return errors.New("议题来源无效")
	}
	for key, stamp := range b.Base {
		raw, err := hex.DecodeString(stamp.Digest)
		if !slices.Contains(names, key) || stamp.Revision == 0 || err != nil || len(raw) != 0 && len(raw) != sha256.Size {
			return errors.New("议题共同版本无效")
		}
	}
	return nil
}

// digest 接收 key（受支持字段），返回规范值摘要，无外部错误。不同类型分别编码，正文保留换行和空格。
func (f Fields) digest(key string) string {
	var value any
	switch key {
	case "title":
		value = f.Title
	case "body":
		value = f.Body
	case "labels":
		value = Labels(f.Labels)
	case "state":
		value = f.State
	default:
		return ""
	}
	data, _ := json.Marshal(value)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Compare 接收 local、remote（双方字段），返回各字段相对共同版本的变化来源，无异常。无基线时不默认任何一侧较新。
func (b *Binding) Compare(local, remote Fields) map[string]string {
	result := map[string]string{}
	for _, key := range names {
		a, z := local.digest(key), remote.digest(key)
		base := ""
		if b != nil {
			base = b.Base[key].Digest
		}
		switch {
		case a == z:
			result[key] = "same"
		case base == "":
			result[key] = "unknown"
		case a == base:
			result[key] = "remote"
		case z == base:
			result[key] = "local"
		default:
			result[key] = "both"
		}
	}
	return result
}

// Resolve 接收 local、remote（服务器重读的字段）、choices（逐字段方向）及 creating（是否首次导入）。
// 返回两侧期望结果与最小写回清单，未知字段、空操作、越权导入或无法表达的状态返回错误。
func Resolve(local, remote Fields, choices Choices, creating bool) (Plan, error) {
	plan := Plan{Local: local, Remote: remote}
	if len(choices) == 0 || creating && choices["title"] != "pull" {
		return plan, errors.New("请明确选择字段，新建任务必须导入标题")
	}
	direction := ""
	for key, dir := range choices {
		if direction != "" && direction != dir {
			return plan, errors.New("拉取和写回请分两次确认")
		}
		direction = dir
		if !slices.Contains(names, key) || (dir != "pull" && dir != "push") || creating && dir == "push" {
			return plan, errors.New("议题字段或更新方向无效")
		}
	}
	for _, key := range names {
		dir := choices[key]
		if dir == "" {
			continue
		}
		src, dest := remote, &plan.Local
		if dir == "push" {
			src, dest = local, &plan.Remote
			if local.digest(key) != remote.digest(key) {
				plan.Push = append(plan.Push, key)
			}
		}
		switch key {
		case "title":
			if strings.TrimSpace(src.Title) != src.Title || src.Title == "" || utf8.RuneCountInString(src.Title) > 300 {
				return plan, errors.New("标题为空、含首尾空格或超过 300 字")
			}
			dest.Title = src.Title
		case "body":
			if utf8.RuneCountInString(src.Body) > 20000 {
				return plan, errors.New("正文超过 20000 字，请先调整正文或跳过该字段")
			}
			dest.Body = src.Body
		case "labels":
			if err := ValidateLabels(src.Labels); err != nil {
				return plan, err
			}
			dest.Labels = Labels(src.Labels)
		case "state":
			if local.State == "cancelled" || src.State != "open" && src.State != "closed" {
				return plan, errors.New("已取消任务或未知平台状态不能映射，请先核对状态")
			}
			dest.State = src.State
		}
	}
	return plan, nil
}

// Confirm 接收 link（当前已核验的来源）、local、remote（目标任务与平台回读结果）和 choices（用户选择），
// 返回更新后的共同版本或回执不符错误。跳过的字段保留旧基线，重放同一确认不会递增版本。
func (b *Binding) Confirm(link Binding, local, remote Fields, choices Choices) (*Binding, error) {
	link.Base = map[string]Stamp{}
	if b != nil {
		if b.Key != link.Key {
			return nil, errors.New("议题身份已变化")
		}
		maps.Copy(link.Base, b.Base)
	}
	for key := range choices {
		value := local.digest(key)
		if value == "" || value != remote.digest(key) {
			return nil, errors.New("平台回读结果与选择不一致，请重新比较")
		}
		old := link.Base[key]
		if old.Digest == value {
			continue
		}
		if old.Revision == ^uint32(0) {
			return nil, errors.New("议题共同版本已耗尽")
		}
		link.Base[key] = Stamp{Revision: old.Revision + 1, Digest: value}
	}
	return &link, link.Validate(link.Key)
}

// Merge 接收 other（另一端已验证的同一任务绑定），返回逐字段合并副本，无异常。
// 同一版本冲突时保留版本号并清空摘要。页面仅供展示，按稳定顺序选择，下一次在线确认时重新读取。
func (b *Binding) Merge(other *Binding) *Binding {
	if b == nil {
		return other
	}
	if other == nil {
		return b
	}
	result := *b
	if other.URL > b.URL || other.URL == b.URL && other.Number > b.Number {
		result = *other
	}
	result.Base = map[string]Stamp{}
	maps.Copy(result.Base, b.Base)
	for key, stamp := range other.Base {
		old := result.Base[key]
		if stamp.Revision > old.Revision {
			result.Base[key] = stamp
		}
		if stamp.Revision == old.Revision && stamp.Digest != old.Digest {
			result.Base[key] = Stamp{Revision: stamp.Revision}
		}
	}
	return &result
}
