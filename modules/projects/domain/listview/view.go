// Package listview 定义命名列表视图。单个视图是一次完整的筛选意图，组名、当前项目和本机搜索输入不属于它。
package listview

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// View 是偏好实体的完整便携值。实体标识由外部信封给出，版本号描述格式而非设备的并发版本。
type View struct {
	Schema   int      `json:"schema"`
	Name     string   `json:"name"`
	Layout   string   `json:"layout"`
	Sort     string   `json:"sort"`
	Group    string   `json:"group"`
	Tags     []string `json:"tags"`
	Flags    []string `json:"flags"`
	Archived bool     `json:"archived"`
	Stage    string   `json:"stage,omitempty"`
	Release  string   `json:"release,omitempty"`
	Source   string   `json:"source"`
	Platform string   `json:"platform"`
	Run      string   `json:"run"`
	Hidden   []string `json:"hidden"`
	Width    int      `json:"width"`
}

var (
	ErrInvalid  = errors.New("视图格式或筛选条件无效，请重新核对")
	ErrConflict = errors.New("视图已在其他位置修改或删除，请重新选择或另存为新视图")
	ErrGroup    = errors.New("目标项目组已失效，请重新选择分组")
	identifier  = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	// 平台只接收主机或带端口的主机。禁止把含用户、签名或工作区路径的克隆地址写入偏好。
	host = regexp.MustCompile(`^([a-z0-9_][a-z0-9._-]*|\[[a-f0-9:]+\])(:[0-9]{1,5})?$`)
)

// ValidID 接收 id（string，实体或项目组标识），返回是否为唯一规范的小写 UUID 形式。无异常。
func ValidID(id string) bool {
	return identifier.MatchString(id) && id != "00000000-0000-0000-0000-000000000000"
}

// validLabel 接收 text（string，名称或标签）和 limit（int，字符上限），返回是否可用作单行标签，无异常。
func validLabel(text string, limit int) bool {
	return text != "" && strings.TrimSpace(text) == text && utf8.ValidString(text) && utf8.RuneCountInString(text) <= limit &&
		strings.IndexFunc(text, unicode.IsControl) < 0
}

// set 接收 values（字符串集合）及 allowed（可选枚举），返回排序且去重的独立集合或格式错误。
// 输入顺序不改变匹配语义，统一空数组和排序可避免不同设备在同一筛选上反复上传。
func set(values []string, allowed ...string) ([]string, error) {
	if values == nil || len(values) > 128 {
		return nil, ErrInvalid
	}
	out := append([]string{}, values...)
	for _, v := range out {
		if !validLabel(v, 128) || len(allowed) > 0 && !slices.Contains(allowed, v) {
			return nil, ErrInvalid
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// Normalize 校验接收者 v（View），无其他参数。返回便携副本或名称、字段范围、版本错误。
// 未知条件不能被旧端忽略，否则重新打开可能扩大批量范围。组引用只校验格式，允许远端项目组稍后到达。
func (v View) Normalize() (View, error) {
	v.Name = strings.TrimSpace(v.Name)
	if !validLabel(v.Name, 64) {
		return View{}, errors.New("视图名称需为 1 到 64 个字符，不能包含换行")
	}
	// 格式一继续按原样导出，不能因升级改变旧视图摘要。只有格式二可以携带阶段或回执条件。
	switch v.Schema {
	case 1:
		if v.Stage != "" || v.Release != "" || slices.Contains(v.Hidden, "stage") || slices.Contains(v.Hidden, "release") {
			return View{}, ErrInvalid
		}
	case 2:
		if !slices.Contains([]string{"any", "unset", "idea", "planning", "development", "maintenance", "paused"}, v.Stage) ||
			!slices.Contains([]string{"any", "none", "planned", "local", "remote", "pending", "draft", "prerelease", "published", "unknown"}, v.Release) {
			return View{}, ErrInvalid
		}
	default:
		return View{}, ErrInvalid
	}
	if !slices.Contains([]string{"list", "compact", "groups", "cards"}, v.Layout) ||
		!slices.Contains([]string{"activity", "recent", "name", "dirty"}, v.Sort) ||
		!slices.Contains([]string{"any", "empty", "remote", "local", "git", "plain", "unchecked"}, v.Source) ||
		!slices.Contains([]string{"any", "running", "bad", "none", "stopped", "unknown"}, v.Run) ||
		v.Width < 180 || v.Width > 480 || v.Width%20 != 0 ||
		v.Group != "" && v.Group != "*" && !ValidID(v.Group) ||
		v.Platform != "" && (len(v.Platform) > 260 || !host.MatchString(v.Platform)) {
		return View{}, ErrInvalid
	}
	var err error
	if v.Flags, err = set(v.Flags, "dirty", "ahead", "behind", "error", "deploy", "pinned"); err != nil {
		return View{}, err
	}
	if v.Hidden, err = set(v.Hidden, "group", "tags", "task", "source", "activity", "instances", "stage", "release"); err != nil {
		return View{}, err
	}
	if v.Tags, err = set(v.Tags); err != nil {
		return View{}, err
	}
	return v, nil
}

// NeedsGroup 接收 previous（string，原视图组标识），返回本次是否需要校验新组。保留悬空条件不会被强制清空，无异常。
func (v View) NeedsGroup(previous string) bool {
	return v.Group != "" && v.Group != "*" && v.Group != previous
}
