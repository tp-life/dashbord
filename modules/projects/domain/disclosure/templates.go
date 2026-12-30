// 交接模板是项目聚合拥有的可移植说明。模板只提供静态文字，不保存本次任务、工作树、附件或工具授权。
package disclosure

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"dashbord/modules/hostkit/safetext"
	"dashbord/modules/projects/domain/relation"
)

// BriefTemplate 描述一个不可变的模板内容。类型决定沿用哪一份内置约束，名称只供项目成员选择。
type BriefTemplate struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	Text string `json:"text"`
}

// ID 无参数，返回内容的稳定标识，无异常。字段均禁止零字节，使用零字节分隔可避免不同字段组合出现同一输入。
// 同一项目的并发等价新增收敛为一项，离线修改为不同内容则各保留一项供人工核对。
func (t BriefTemplate) ID() string {
	sum := sha256.Sum256([]byte("brief/v1\x00" + t.Kind + "\x00" + t.Name + "\x00" + t.Text))
	return hex.EncodeToString(sum[:])
}

// BriefLevel 接收 kind（模板类型字符串），返回手工交接的授权等级。未知类型返回空串，不能默认获得编辑候选权限。
func BriefLevel(kind string) string {
	switch kind {
	case "review":
		return "L1"
	case "feature", "fix":
		return "L2"
	default:
		return ""
	}
}

// Validate 无参数，返回模板类型、大小、规范格式或敏感信息错误。同步、恢复与本地创建使用同一规则。
// 不把疑似凭据或设备路径替换成占位符后保存，避免另一设备误把缺失的禁止事项当作完整约束。
func (t BriefTemplate) Validate() error {
	if BriefLevel(t.Kind) == "" {
		return errors.New("请选择开发、修复或只读审阅模板")
	}
	if t.Name == "" || t.Name != strings.TrimSpace(t.Name) || utf8.RuneCountInString(t.Name) > 60 || strings.IndexFunc(t.Name, unicode.IsControl) >= 0 {
		return errors.New("请填写单行模板名称，最多 60 个字符")
	}
	if t.Text == "" || strings.TrimSpace(t.Text) != t.Text || len(t.Text) > 6000 || strings.Count(t.Text, "\n") >= 100 || strings.ContainsRune(t.Text, '\r') {
		return errors.New("请填写模板补充说明，最多 6000 字节、100 行")
	}
	if safetext.Clean(t.Name) != t.Name || safetext.Clean(t.Text) != t.Text {
		return errors.New("模板含疑似敏感信息、本机路径或过长的行，请修改后保存")
	}
	return nil
}

// BriefRevision 表示一次选用或移除。奇数版必须带完整内容，偶数版只留标识和版本，不继续传播已删除正文。
type BriefRevision struct {
	Version  uint32         `json:"version"`
	Template *BriefTemplate `json:"template,omitempty"`
}

// BriefTemplates 是单个项目内的模板集合，键为不可变内容标识，缺少字段的旧设备不具有删除含义。
type BriefTemplates map[string]BriefRevision

// Validate 无参数，返回非法版本、伪造标识或无效正文错误。即使某项不会胜出也先检查，拒绝把坏内容放入冲突候选。
func (ts BriefTemplates) Validate() error {
	for key, row := range ts {
		if len(key) != 64 || !revisionID.MatchString(key) || row.Version == 0 || (row.Version%2 == 1) != (row.Template != nil) {
			return errors.New("交接模板标识或版本无效")
		}
		if t := row.Template; t != nil {
			if err := t.Validate(); err != nil {
				return err
			}
			if t.ID() != key {
				return errors.New("交接模板内容与标识不匹配")
			}
		}
	}
	return nil
}

// versions 无参数，返回独立版本表，无异常。复用项目内已有的逐项版本推进和溢出保护。
func (ts BriefTemplates) versions() relation.Links {
	versions := make(relation.Links, len(ts))
	for id, row := range ts {
		versions[id] = row.Version
	}
	return versions
}

// Merge 接收 other（经校验的另一端集合），返回逐项取最新版本的新集合，无异常。
// 同版本的正文由内容标识唯一确定。移除只作用于原内容，不能吞掉另一台设备从同一模板改出的新版本。
func (ts BriefTemplates) Merge(other BriefTemplates) BriefTemplates {
	out := make(BriefTemplates, len(ts)+len(other))
	for id, row := range ts {
		out[id] = row
	}
	for id, row := range other {
		if row.Version > out[id].Version {
			out[id] = row
		}
	}
	return out
}

// Edit 接收 old（原标识，新增时为空）和 next（用户手工填写的说明，删除时为空）。
// 返回新集合或旧项失效、内容不合法、重复及版本溢出错误。先构造完整副本，改名与修改正文均原子替换旧内容。
func (ts BriefTemplates) Edit(old string, next *BriefTemplate) (BriefTemplates, error) {
	if old == "" && next == nil || old != "" && ts[old].Template == nil {
		return nil, errors.New("模板已变化，请重新选择")
	}
	out := ts.Merge(nil)
	versions := ts.versions()
	if next != nil {
		t := *next
		t.Name = strings.TrimSpace(t.Name)
		t.Text = strings.TrimSpace(strings.ReplaceAll(t.Text, "\r\n", "\n"))
		if err := t.Validate(); err != nil {
			return nil, err
		}
		id := t.ID()
		if ts[id].Template != nil {
			return nil, errors.New("相同模板已存在，请调整名称或内容")
		}
		if _, err := versions.Change(id, true); err != nil {
			return nil, err
		}
		out[id] = BriefRevision{Version: versions[id], Template: &t}
	}
	if old != "" {
		if _, err := versions.Change(old, false); err != nil {
			return nil, err
		}
		out[old] = BriefRevision{Version: versions[old]}
	}
	return out, nil
}

// Restore 接收 snapshot（经核验的历史集合），返回具有历史可见内容和新版本的集合，版本耗尽时返回错误。
// 恢复时同时处理快照之后的新增和删除。保留更高版本，避免恢复后被离线旧记录再次覆盖。
func (ts BriefTemplates) Restore(snapshot BriefTemplates) (BriefTemplates, error) {
	versions, err := ts.versions().Restore(snapshot.versions())
	if err != nil {
		return nil, err
	}
	out := make(BriefTemplates, len(versions))
	for id, v := range versions {
		out[id] = BriefRevision{Version: v, Template: snapshot[id].Template}
	}
	return out, nil
}
