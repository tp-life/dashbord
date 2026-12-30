// 研发关联是任务聚合内用户确认的引用。分支、提交、评审与构建分别保存，任何外部状态都不能推导出验收结论。
package board

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"dashbord/modules/projects/domain/relation"
)

// 完整对象名能脱离本机提交缓存使用。短哈希即使当前唯一，也可能在获取新对象后产生歧义。
var objectName = regexp.MustCompile("^(?:[0-9a-f]{40}|[0-9a-f]{64})$")

// ValidateDevelopmentRef 接收 key（类别、冒号和目标组成的稳定引用），返回格式、敏感信息或长度错误。
// 手工关联不依赖仓库在线。仅允许无凭据、无查询参数和片段的网页地址，不把设备目录和临时签名链接写入便携数据。
func ValidateDevelopmentRef(key string) error {
	kind, value, ok := strings.Cut(key, ":")
	if !ok || len(key) > 256 || value == "" || strings.IndexFunc(value, unicode.IsControl) >= 0 || strings.IndexFunc(value, unicode.IsSpace) >= 0 || strings.Contains(value, "\\") {
		return errors.New("请填写有效的研发引用，含类别最多 256 字节")
	}
	switch kind {
	case "branch", "commit", "review", "ci":
	default:
		return errors.New("不支持的研发关联类型")
	}
	if strings.HasPrefix(value, "https://") {
		u, err := url.Parse(value)
		if err != nil || u.Hostname() == "" || u.User != nil || u.Path == "" || u.Path == "/" || strings.ContainsAny(value, "?#") || strings.IndexFunc(u.Path, unicode.IsControl) >= 0 {
			return errors.New("请提供不含凭据、参数或片段的 HTTPS 页面地址")
		}
		return nil
	}
	if kind == "commit" && objectName.MatchString(value) {
		return nil
	}
	if kind == "branch" {
		if strings.HasPrefix(value, "-") || strings.HasSuffix(value, ".") || strings.ContainsAny(value, "~^:?*[") || strings.Contains(value, "..") || strings.Contains(value, "@{") || value == "HEAD" || value == "@" {
			return errors.New("请填写分支名称或完整的 HTTPS 页面地址")
		}
		for _, part := range strings.Split(value, "/") {
			if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
				return errors.New("分支名称包含无效路径段")
			}
		}
		return nil
	}
	return errors.New("提交请填写完整小写对象名或 HTTPS 地址，评审与构建请填写 HTTPS 地址")
}

// Development 是任务内部的已确认研发记录。外部对象按实例、仓库和平台对象身份判重，手工输入按完整目标判重。
// 解除时清空展示值，仅保留不可逆的目标摘要和递增版本，以免在同步历史中继续保存已移除的网址。
type Development map[string]DevelopmentRef

// DevelopmentRef 的奇数版本保留展示值，偶数版本只用于抵御旧副本回放。
type DevelopmentRef struct {
	Version uint32 `json:"version"`
	Value   string `json:"value,omitempty"`
}

// developmentIdentity 按 raw（手工引用或平台候选）计算本任务内稳定标识，返回类别与摘要或校验错误。
// 平台候选格式为「类别:对象标识:页面」，对象身份不依赖可更名的仓库路径。该标识只是去重依据，不是执行授权。
func developmentIdentity(raw string) (string, error) {
	kind, rest, _ := strings.Cut(raw, ":")
	id, page, found := strings.Cut(rest, ":")
	if (kind == "review" || kind == "ci") && found && strings.HasPrefix(page, "https://") {
		if len(id) != 36 || !platformID.MatchString(id) {
			return "", errors.New("平台对象标识无效")
		}
		if err := ValidateDevelopmentRef(kind + ":" + page); err != nil {
			return "", err
		}
		return kind + ":" + id, nil
	}
	if err := ValidateDevelopmentRef(raw); err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(raw))
	return kind + ":" + hex.EncodeToString(sum[:]), nil
}

var platformID = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-8[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$")

// validateDevelopment 接收 refs（含解除历史的引用），返回身份、版本或页面校验错误。墓碑禁止夹带地址，恢复不触发外部访问。
func validateDevelopment(refs Development) error {
	for key, item := range refs {
		kind, id, _ := strings.Cut(key, ":")
		if item.Version == 0 || (kind != "branch" && kind != "commit" && kind != "review" && kind != "ci") || !(len(id) == 64 && objectName.MatchString(id) || (kind == "review" || kind == "ci") && platformID.MatchString(id)) {
			return errors.New("研发关联标识或版本无效")
		}
		if item.Version%2 == 0 {
			if item.Value != "" {
				return errors.New("已解除的研发关联不能带有内容")
			}
			continue
		}
		actual, err := developmentIdentity(item.Value)
		if err != nil {
			return err
		}
		if actual != key {
			return errors.New("研发关联目标与身份不一致")
		}
	}
	return nil
}

// versions 无参数，返回独立的端点版本表，无错误。借用项目既有的奇偶版本模型，不接收客户端指定的版本号。
func (d Development) versions() relation.Links {
	out := make(relation.Links, len(d))
	for key, item := range d {
		out[key] = item.Version
	}
	return out
}

// Select 接收 values（用户确认的所有目标），返回更新后的版本集合及校验错误。未提交该字段时沿用原集合。
// 同一平台对象更换网址仍是同一个端点，版本前进两步保持有效；拒绝溢出，避免旧端重放复活历史引用。
func (d Development) Select(values []string) (Development, error) {
	if values == nil {
		return d, nil
	}
	keys := make([]string, 0, len(values))
	wanted := map[string]string{}
	for _, value := range values {
		key, err := developmentIdentity(value)
		if err != nil {
			return nil, err
		}
		if _, found := wanted[key]; found {
			return nil, errors.New("同一研发对象不能重复关联")
		}
		keys = append(keys, key)
		wanted[key] = value
	}
	versions, _, err := d.versions().Select(keys)
	if err != nil {
		return nil, err
	}
	next := make(Development, len(versions))
	for key, v := range versions {
		if old := d[key]; v == old.Version && old.Value != wanted[key] {
			if v > ^uint32(0)-2 {
				return nil, errors.New("研发关联版本已耗尽")
			}
			v += 2
		}
		next[key] = DevelopmentRef{Version: v, Value: wanted[key]}
	}
	return next, nil
}

// Merge 接收 other（另一端已校验的记录），返回逐对象合并副本，无异常。并发关联同一平台对象时按值稳定决胜。
func (d Development) Merge(other Development) Development {
	out := make(Development, len(d)+len(other))
	maps.Copy(out, d)
	for key, item := range other {
		old := out[key]
		if item.Version > old.Version || item.Version == old.Version && item.Value > old.Value {
			out[key] = item
		}
	}
	return out
}

// Restore 接收 snapshot（快照中的研发记录），返回保留历史的选定结果或版本错误。恢复后其他设备不能重新带回已撤销项。
func (d Development) Restore(snapshot Development) (Development, error) {
	values := []string{}
	for _, item := range snapshot {
		if item.Version%2 == 1 {
			values = append(values, item.Value)
		}
	}
	return d.Merge(snapshot).Select(values)
}

// SameSelection 接收 other（另一份表单），返回所有有效目标是否一致，无异常。回执必须同时确认页面和对象身份。
func (d Development) SameSelection(other Development) bool {
	for _, pair := range [][2]Development{{d, other}, {other, d}} {
		for key, item := range pair[0] {
			if item.Value != pair[1][key].Value {
				return false
			}
		}
	}
	return true
}

// ManualDevelopmentID 接收 kind（评审或构建类别）和 page（用户看到的完整页面），返回手工关联的稳定键。
// 页面不可作为仓库身份。仅核对无凭据的 HTTPS 原始地址，未提供、类型无效或网址不合规时返回空串。
func ManualDevelopmentID(kind, page string) string {
	if (kind != "review" && kind != "ci") || !strings.HasPrefix(page, "https://") {
		return ""
	}
	key, err := developmentIdentity(kind + ":" + page)
	if err != nil {
		return ""
	}
	return key
}
