// Package profile 定义项目资料的可编辑范围。资料只持有笔记、平台账号的稳定标识，不能触发仓库或外部写入。
package profile

import (
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Link 是项目常用链接的值对象，顺序和显示名称都是用户资料的一部分。
type Link struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

// State 只包含判断资料编辑所需的项目快照。部署配置、本机路径、凭据和运行状态不参与草稿比较。
type State struct {
	Name, Description, DefaultBranch, GitAccountID, NoteID string
	Pinned                                                 bool
	Tags                                                   []string
	Links                                                  []Link
	UpdatedAt                                              time.Time
}

// Patch 以缺省表示保持原值，非空指针指向空字符串或空集合表示明确清空。禁止通过草稿修改项目类型及归档状态。
type Patch struct {
	Name          *string   `json:"name,omitempty"`
	Description   *string   `json:"description,omitempty"`
	DefaultBranch *string   `json:"default_branch,omitempty"`
	GitAccountID  *string   `json:"git_account_id,omitempty"`
	NoteID        *string   `json:"note_id,omitempty"`
	Pinned        *bool     `json:"pinned,omitempty"`
	Tags          *[]string `json:"tags,omitempty"`
	Links         *[]Link   `json:"links,omitempty"`
}

// ErrConflict 表示编辑所依据的项目版本已经改变，用户需重新查看后再决定是否覆盖。
var ErrConflict = errors.New("项目资料已变化，请核对当前内容后重新编辑")

// Tags 接收原始标签列表，返回去掉空白与重复值的新列表，无错误。保留首个位置，以免重试改变展示顺序。
func Tags(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, raw := range in {
		v := strings.TrimSpace(raw)
		if v != "" && !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// Links 接收原始常用链接，返回与既有项目同步格式一致的新列表，无错误。历史数据读取不因新增输入限制而丢失。
func Links(in []Link) []Link {
	out := make([]Link, 0, len(in))
	for _, link := range in {
		u := strings.TrimSpace(link.URL)
		if u == "" {
			continue
		}
		lower := strings.ToLower(u)
		if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
			u = "https://" + u
		}
		label := strings.TrimSpace(link.Label)
		if label == "" {
			label = u
		}
		out = append(out, Link{Label: label, URL: u})
	}
	return out
}

// trimmed 接收可选文本，返回去除首尾空白的新指针或原空值，无错误。空字符串保留解除关联的语义。
func trimmed(v *string) *string {
	if v == nil {
		return nil
	}
	value := strings.TrimSpace(*v)
	return &value
}

// Normalize 无参数，返回可比较的补丁或输入错误。只处理本次提交的字段，禁止把空名称或带认证信息的链接写入项目。
func (p Patch) Normalize() (Patch, error) {
	if p == (Patch{}) {
		return Patch{}, errors.New("请提供需要修改的项目资料")
	}
	p.Name = trimmed(p.Name)
	if p.Name != nil && *p.Name == "" {
		return Patch{}, errors.New("项目名称不能为空")
	}
	p.DefaultBranch = trimmed(p.DefaultBranch)
	p.NoteID = trimmed(p.NoteID)
	p.GitAccountID = trimmed(p.GitAccountID)
	if p.Tags != nil {
		tags := Tags(*p.Tags)
		p.Tags = &tags
	}
	if p.Links != nil {
		links := Links(*p.Links)
		for _, link := range links {
			u, err := url.Parse(link.URL)
			if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
				return Patch{}, errors.New("请填写不含账号和密码的有效网页链接")
			}
		}
		p.Links = &links
	}
	return p, nil
}

// Delta 接收当前资料 current 和表单打开时的 expected 版本，返回实际变更或冲突。
// 只要提交字段已经全部匹配，就可以补领回执。未提交字段即使已被其他设备改变，也不能在重试时写回旧值。
func (p Patch) Delta(current State, expected time.Time) (Patch, error) {
	if p.Name != nil && *p.Name == current.Name {
		p.Name = nil
	}
	if p.Description != nil && *p.Description == current.Description {
		p.Description = nil
	}
	if p.DefaultBranch != nil && *p.DefaultBranch == current.DefaultBranch {
		p.DefaultBranch = nil
	}
	if p.GitAccountID != nil && *p.GitAccountID == current.GitAccountID {
		p.GitAccountID = nil
	}
	if p.NoteID != nil && *p.NoteID == current.NoteID {
		p.NoteID = nil
	}
	if p.Pinned != nil && *p.Pinned == current.Pinned {
		p.Pinned = nil
	}
	if p.Tags != nil && slices.Equal(*p.Tags, current.Tags) {
		p.Tags = nil
	}
	if p.Links != nil && slices.Equal(*p.Links, current.Links) {
		p.Links = nil
	}
	if p != (Patch{}) && !current.UpdatedAt.Equal(expected) {
		return Patch{}, ErrConflict
	}
	return p, nil
}
