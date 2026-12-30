// 永久删除后只保留项目组或计划项身份与当时的回收版本。设备重新加入时不依赖日志保留时长或机器时间。
package lifecycle

import (
	"encoding/hex"
	"errors"
	"slices"
	"strings"

	"dashbord/modules/projects/domain/tasknumber"
)

// PlanDeletion 不含计划正文。Hash 对应所有设备已确认的回收版本，防止按相同标识误删离线编辑。
type PlanDeletion struct {
	// 任务永久清理只保留已用号码，不保留标题或提交。旧凭证没有编号，不能编造历史。
	TaskNumbers tasknumber.History `json:"task_numbers,omitempty"`
	Version     int                `json:"version"`
	Project     string             `json:"project_id"`
	Kind        string             `json:"entity_type"`
	ID          string             `json:"entity_id"`
	Batch       string             `json:"batch"`
	Revision    int64              `json:"revision"`
	Hash        string             `json:"hash"`
	Links       string             `json:"links,omitempty"`
}

var ErrDeletionConflict = errors.New("项目组、项目或计划记录与永久清理基线冲突，已保留本机内容，请先核对回收批次和离线编辑")

// Validate 无参数，返回版本、稳定身份、批次或摘要格式错误。只有回收中的奇数版本可以终止原身份。
func (d PlanDeletion) Validate() error {
	if len(d.TaskNumbers) > 0 && (d.Kind != "task" || d.TaskNumbers.Validate() != nil) {
		return ErrInvalid
	}
	// 项目组是独立聚合，不隶属于任何项目。删除凭证不携带成员清单，其他设备只解除仍指向该标识的引用。
	ownerOK := (d.Kind == "group" && d.Project == "") || ((d.Kind == "iteration" || d.Kind == "requirement" || d.Kind == "task" || d.Kind == "milestone") && strings.TrimSpace(d.Project) != "")
	if d.Version != 1 || !ownerOK || strings.TrimSpace(d.ID) == "" ||
		strings.TrimSpace(d.Batch) == "" || len(d.Batch) > 128 || d.Revision < 1 || d.Revision > maxRevision || d.Revision%2 != 1 {
		return ErrInvalid
	}
	// 里程碑必须固定原关联集合（含空集合），同数量但替换了成员也要停止。任务不携带解绑范围。
	if d.Hash == "" || (d.Kind == "milestone") != (d.Links != "") {
		return ErrInvalid
	}
	for _, digest := range []string{d.Hash, d.Links} {
		if digest == "" {
			continue
		}
		if raw, err := hex.DecodeString(digest); err != nil || len(raw) != 32 || hex.EncodeToString(raw) != digest {
			return ErrInvalid
		}
	}
	return nil
}

// Matches 接收 project（项目标识）、kind、id（类型和稳定标识）、state（回收状态）和 hash（当前便携正文摘要）。
// 返回版本错误或离线冲突。旧设备即使时间更晚，也无权用另一轮回收、恢复或编辑替代这次确认。
func (d PlanDeletion) Matches(project, kind, id string, state *State, hash string) error {
	if err := d.Validate(); err != nil {
		return err
	}
	if state == nil || state.Validate() != nil || state.RecycledAt == nil || state.Batch != d.Batch || state.Revision != d.Revision ||
		project != d.Project || kind != d.Kind || id != d.ID || hash != d.Hash {
		return ErrDeletionConflict
	}
	return nil
}

// Same 接收 other（另一份永久清理凭证），返回所有身份、版本、关联和保留编号是否一致，无异常。
func (d PlanDeletion) Same(other PlanDeletion) bool {
	return d.Version == other.Version && d.Project == other.Project && d.Kind == other.Kind && d.ID == other.ID && d.Batch == other.Batch && d.Revision == other.Revision && d.Hash == other.Hash && d.Links == other.Links && slices.Equal(d.TaskNumbers, other.TaskNumbers)
}
