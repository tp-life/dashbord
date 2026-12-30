// 跨类型分享包只包含用户选中的公开值。清单不使用备份实体，导入选择、工作区编号和保护点均由接收方重新生成。
package domain

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

const ShareVersion = "practice.share.v1"
const ShareMaxBytes = 2 << 20

// ShareItem 每行严格对应一种声明式内容。Key 是公开正文的稳定指纹，不能用原件编号写入接收方数据库。
type ShareItem struct {
	Key      string          `json:"key"`
	Kind     string          `json:"kind"`
	Library  *LibraryContent `json:"library,omitempty"`
	Subject  *SubjectPlan    `json:"subject,omitempty"`
	Route    *PublicRoute    `json:"route,omitempty"`
	Material *PublicMaterial `json:"material,omitempty"`
	Card     *PortableCard   `json:"card,omitempty"`
	Exercise *Exercise       `json:"exercise,omitempty"`
}

// SharePack 声明可交换内容及已排除项目。第一版不支持附件，遇到非空附件必须拒绝，不能静默跳过未知来源。
type SharePack struct {
	Format      string      `json:"format"`
	Items       []ShareItem `json:"items"`
	Attachments []string    `json:"attachments"`
	Omitted     []string    `json:"omitted"`
	Checksum    string      `json:"checksum"`
}

// shareDigest 接收声明性结构，返回跨设备一致的内容标识。输入只含可编码值，无指针循环和运行时依赖。
func shareDigest(value any) string {
	raw, _ := json.Marshal(value)
	return stableKey(ShareVersion, string(raw))
}

// Identified 无参数，返回只绑定公开内容的副本。外部声明的 Key 不参与计算，避免递归摘要，无错误。
func (i ShareItem) Identified() ShareItem {
	i.Key = ""
	i.Key = shareDigest(i)
	return i
}

// Title 无参数，返回单行展示名。未识别类型返回空串，长题面只用于在界面辨认，原文不受影响。
func (i ShareItem) Title() string {
	var name string
	switch {
	case i.Library != nil:
		name = i.Library.Title
	case i.Subject != nil:
		name = i.Subject.Title
	case i.Route != nil:
		name = i.Route.Title
	case i.Material != nil:
		name = i.Material.Title
	case i.Card != nil:
		name = i.Card.Front
	case i.Exercise != nil:
		name = i.Exercise.Prompt
	}
	return growthLabel(name)
}

// 明确禁止本机文件定位、路径穿越、带凭据的链接和常见私钥格式。自由文字仍需分享者逐项阅读，不能以校验代替授权。
var unsafeShareText = regexp.MustCompile(`(?i)(?:-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----|(?:sk-[a-z0-9_-]{20,}|gh[pousr]_[a-z0-9]{20,}|github_pat_[a-z0-9_]{20,})|(?:api[_-]?key|token|password|secret|access[_-]?key|密码|密钥)\s*[:=：]\s*\S+|bearer\s+[a-z0-9._-]{8,}|(?:file|javascript|data):(?:/|text/|image/|application/)|javascript:|https?://[^/\s]+@|(?:[a-z]:[\\]|~/|\.\.[/\\]|/(?:Users|home|private|root|etc|var|tmp|mnt|Volumes)/)|(?:^|[\s"'(：:，。])(?:[a-z]:/|\\\\))`)

// SafeShareText 接收公开值，返回是否只含可预览的普通文字。检查解码后的字符串，以免转义写法绕过同一规则，无外部调用。
func SafeShareText(value any) bool {
	raw, _ := json.Marshal(value)
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	for {
		tok, err := decoder.Token()
		if err != nil {
			break
		}
		if v, ok := tok.(string); ok && (strings.ContainsRune(v, 0) || unsafeShareText.MatchString(v)) {
			return false
		}
	}
	return true
}

// CheckScope 无参数，核对单项的唯一分类和私密边界，返回越权或损坏错误。可恢复的题型错误留给各类预检单独列出。
func (i ShareItem) CheckScope() error {
	count := 0
	for k, present := range map[string]bool{"subject": i.Subject != nil, "library": i.Library != nil, "card": i.Card != nil, "material": i.Material != nil, "route": i.Route != nil, "exercise": i.Exercise != nil} {
		if present {
			count++
			if k != i.Kind {
				return ExchangeIssue("分类和正文不匹配")
			}
		}
	}
	if count != 1 || i.Key != i.Identified().Key {
		return ExchangeIssue("缺少正文或条目摘要不正确")
	}
	if i.Library != nil && (i.Library.Kind == "interview" || i.Library.Kind == "design") {
		return ExchangeIssue("私人面试及设计资料不能加入公开包")
	}
	if i.Material != nil && i.Material.Source != (MaterialSource{Format: i.Material.Source.Format}) {
		return ExchangeIssue("书目仅能携带格式，不能带来源、路径或原件定位")
	}
	if !SafeShareText(i) {
		return ExchangeIssue("疑似包含本机路径、密钥或不安全链接，请先清理正文")
	}
	return nil
}

// NewSharePack 接收已选择并定号的公开项目，返回无附件清单。排除项由协议固定，不能随任一来源扩大权限，无错误。
func NewSharePack(items []ShareItem) SharePack {
	p := SharePack{Format: ShareVersion, Items: items, Attachments: []string{}, Omitted: []string{"history", "drafts", "private_locations", "originals", "links", "permissions", "tutor_memory", "interviews", "credentials", "attachments"}}
	p.Checksum = shareDigest(p)
	return p
}

// Check 无参数，返回清单、引用、附件及体积错误。路线内部依赖必须闭合，跨类型间不隐式复用接收方的同名概念。
func (p SharePack) Check() error {
	if p.Format != ShareVersion || len(p.Items) < 1 || len(p.Items) > 50 || p.Attachments == nil || len(p.Attachments) > 0 || !slices.Equal(p.Omitted, NewSharePack(nil).Omitted) {
		return ExchangeIssue("请选择 1 至 50 项无附件的 practice.share.v1 分享包")
	}
	raw, _ := json.Marshal(p)
	if len(raw) > ShareMaxBytes || p.Checksum != NewSharePack(p.Items).Checksum {
		return ExchangeIssue("分享包超过 2 MiB 或清单校验失败")
	}
	seen := map[string]bool{}
	var routes []PublicRoute
	var materials []PublicMaterial
	for n, i := range p.Items {
		if err := i.CheckScope(); err != nil {
			return ExchangeIssue(fmt.Sprintf("第 %d 项，%s", n+1, err))
		}
		if seen[i.Key] {
			return ExchangeIssue("同一分享包内不能重复列出相同内容")
		}
		seen[i.Key] = true
		if i.Route != nil {
			routes = append(routes, *i.Route)
		}
		if i.Material != nil {
			materials = append(materials, *i.Material)
		}
	}
	if len(routes) > 0 {
		if err := NewRoutePack(routes).CheckManifest(); err != nil {
			return err
		}
	}
	if len(materials) > 0 {
		return NewMaterialPack(materials).CheckManifest()
	}
	return nil
}

// ShareChoice 仅指向当前预览中的条目及可选合并目标。空操作必须显式跳过，不能依赖默认覆盖决定。
type ShareChoice struct {
	Key    string `json:"key"`
	Mode   string `json:"mode"`
	Target string `json:"target,omitempty"`
	Title  string `json:"title,omitempty"`
}

// ShareTarget 只携带接收方可以核对的安全增量，版本号随预览绑定，文件无权指定合并对象。
type ShareTarget struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Version string `json:"version,omitempty"`
}

// ShareRow 对应一项可检查的选择。正文来自原文件，候选来自当前账号；Index 仅供内部调用对应类型的保护点。
type ShareRow struct {
	Key     string        `json:"key"`
	Kind    string        `json:"kind"`
	Title   string        `json:"title"`
	Status  string        `json:"status"`
	Detail  string        `json:"detail,omitempty"`
	Targets []ShareTarget `json:"targets,omitempty"`
	Index   int           `json:"-"`
}

// Decision 接收本人选择，返回经核实的合并目标或选择错误。已处理和无效条目不得强制写入，完全重复只允许补充缺失字段。
func (r ShareRow) Decision(c ShareChoice) (ShareTarget, error) {
	var empty ShareTarget
	if c.Key == r.Key {
		if c.Mode == "skip" && c.Target == "" && c.Title == "" {
			return empty, nil
		}
		if (r.Status == "new" || r.Status == "conflict") && c.Mode == "copy" && c.Target == "" && (r.Kind == "route" || c.Title == "") {
			return empty, nil
		}
		if c.Mode == "merge" && c.Title == "" {
			for _, t := range r.Targets {
				if t.ID == c.Target && t.ID != "" {
					return t, nil
				}
			}
		}
	}
	return empty, ExchangeIssue("条目不可导入或合并对象已变化")
}

// ShareToken 接收文件摘要、目标牌组、当前预览和两个原生导入摘要，返回需要在提交事务中重算的凭据。无外部错误。
func ShareToken(checksum, deck string, rows []ShareRow, card, material string) string {
	return stableKey(ShareVersion, checksum, deck, shareDigest(rows), card, material)
}

// ShareRoot 接收类型和公开摘要，返回确定性独立副本号。相同内容来自不同文件时仍收敛到同一版本，无错误。
func ShareRoot(kind, key string) string { return packageID(ShareVersion, kind, key) }

// ShareRef 指向各自领域已有的导入保护点，内容库和学科模板只创建全新根，因此保护点是不可变首版。
type ShareRef struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// ShareReceipt 在同一工作单元关联所有子批次，不携带公开文件或原始正文。撤销另写终态，远端重放不再执行撤销。
type ShareReceipt struct {
	ID      string     `json:"id"`
	Request string     `json:"request,omitempty"`
	Count   int        `json:"count,omitempty"`
	Refs    []ShareRef `json:"refs,omitempty"`
	Undo    string     `json:"undo,omitempty"`
}

// ShareRequestID 接收预览凭据和本人决定，返回原请求的固定回执键，允许提交成功后响应丢失时查询相同结果，无错误。
func ShareRequestID(token string, choices []ShareChoice) string {
	return stableKey(ShareVersion, token, shareDigest(choices))
}

// Sealed 无参数，返回绑定全部引用及请求的不可变回执，两个设备的相同选择可生成相同编号，无错误。
func (r ShareReceipt) Sealed() ShareReceipt { r.ID = ""; r.ID = shareDigest(r); return r }

// Validate 无参数，返回摘要、数量、类型或引用错误。被引用的保护点可晚到，使用前必须重查实际记录。
func (r ShareReceipt) Validate() error {
	invalid := ExchangeIssue("分享导入保护点无效")
	if r.ID != r.Sealed().ID {
		return invalid
	}
	if r.Undo != "" {
		if _, err := hex.DecodeString(r.Undo); err != nil || len(r.Undo) != 64 || r.Count != 0 || r.Request != "" || len(r.Refs) > 0 {
			return invalid
		}
		return nil
	}
	if _, err := hex.DecodeString(r.Request); err != nil || len(r.Request) != 64 || r.Count < 1 || r.Count > 50 || len(r.Refs) < 1 || len(r.Refs) > r.Count {
		return invalid
	}
	seen := map[ShareRef]bool{}
	for _, v := range r.Refs {
		if seen[v] {
			return invalid
		}
		seen[v] = true
		switch v.Kind {
		case "card":
			if _, err := hex.DecodeString(v.ID); err != nil || len(v.ID) != 64 {
				return invalid
			}
		case "route", "library", "subject", "material", "exercise":
			if !studyRecordUUID.MatchString(v.ID) {
				return invalid
			}
		default:
			return invalid
		}
	}
	return nil
}
