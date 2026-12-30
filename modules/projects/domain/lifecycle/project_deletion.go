// 项目永久清理以已核对的整个回收批次为边界。成员只记录稳定身份，不持有任务正文或其他业务模块的对象。
package lifecycle

import (
	"encoding/hex"
	"strings"
)

// ProjectDeletion 记录项目批次和按类型、标识排序的成员身份。摘要覆盖去除凭据的全部便携内容与关联。
type ProjectDeletion struct {
	Kind     string      `json:"entity_type"`
	Version  int         `json:"version"`
	Project  string      `json:"project_id"`
	Batch    string      `json:"batch"`
	Revision int64       `json:"revision"`
	Digest   string      `json:"digest"`
	Members  [][2]string `json:"members"`
}

// Validate 无参数，返回非法版本、身份、排序或批次错误。空项目允许零成员，缺少成员清单则必须拒绝。
// 类型严格限定为项目自有实体，防止伪造跨模块删除范围。强制排序也排除了重复标识。
func (d ProjectDeletion) Validate() error {
	if d.Kind != "project" || d.Version != 1 || strings.TrimSpace(d.Project) == "" || strings.TrimSpace(d.Batch) == "" || len(d.Batch) > 128 || d.Revision < 1 || d.Revision > maxRevision || d.Revision%2 != 1 || d.Members == nil {
		return ErrInvalid
	}
	if b, err := hex.DecodeString(d.Digest); err != nil || len(b) != 32 || hex.EncodeToString(b) != d.Digest {
		return ErrInvalid
	}
	var prev [2]string
	for _, key := range d.Members {
		if (key[0] != "iteration" && key[0] != "requirement" && key[0] != "milestone" && key[0] != "release_plan" && key[0] != "run_profile" && key[0] != "workflow" && key[0] != "task") || strings.TrimSpace(key[1]) == "" || key[0] < prev[0] || (key[0] == prev[0] && key[1] <= prev[1]) {
			return ErrInvalid
		}
		prev = key
	}
	return nil
}

// Matches 接收 id（项目标识）、batch（当前批次）、members（当前成员和归属）及 digest（便携内容摘要）。
// 返回当前批次是否仍具备清理条件的错误。恢复过的子项可随项目回收，仍处于独立回收批次的子项必须单独处理。
func (d ProjectDeletion) Matches(id string, batch *ProjectBatch, members []Member, digest string) error {
	if err := d.Validate(); err != nil {
		return err
	}
	if id != d.Project || batch == nil || batch.Validate() != nil || batch.RecycledAt == nil || batch.Batch != d.Batch || batch.Revision != d.Revision || digest != d.Digest || len(members) != len(d.Members) || batch.Differences(members) != 0 {
		return ErrDeletionConflict
	}
	for i, m := range members {
		if m.Independent != "" || d.Members[i] != [2]string{m.Kind, m.ID} {
			return ErrDeletionConflict
		}
	}
	return nil
}
