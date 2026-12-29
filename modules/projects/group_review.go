// 项目归属的人工决议只读取项目模块自有数据。预览与写入使用相同的候选规则，远端自动合入仍允许乱序。
package projects

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"dashbord/modules/projects/domain/organization"
	"github.com/tp-life/workbench/syncer"
)

// membershipOption 是冲突面板的一列。版本只参与确认摘要，不返回数据库时间、组回收批次或其他成员。
type membershipOption struct {
	organization.MembershipTarget
	Selectable bool `json:"selectable"`
}

// membershipTarget 接收 tx（预览或写入事务）和 id（候选组标识），返回组状态、本机编辑版本或读取错误。
// 查询缺项要进一步区分永久凭证与暂时未同步，不能把连接或解码故障等同于未分组。
func membershipTarget(tx *sql.Tx, id string) (organization.MembershipTarget, time.Time, error) {
	target := organization.MembershipTarget{ID: id, Status: organization.Unassigned}
	if id == "" {
		return target, time.Time{}, nil
	}
	g, err := scanProjectGroup(tx.QueryRow(groupSelect+" WHERE id=?", id))
	if errors.Is(err, sql.ErrNoRows) {
		gone, err := retiredPlan(tx, "group", id)
		if err != nil {
			return target, time.Time{}, err
		}
		target.Status = organization.Unavailable
		if gone {
			target.Status = organization.Retired
		}
		return target, time.Time{}, nil
	}
	if err != nil {
		return target, time.Time{}, err
	}
	target.Name, target.Status = g.Name, organization.Available
	if !g.Active() {
		target.Status = organization.Dissolved
	}
	return target, g.UpdatedAt, nil
}

// checkMembershipChange 接收 tx（业务事务）、current 和 next（原组与目标标识），返回目标失效或存储错误。
// 仅在改变引用时校验，避免无关资料冲突被一个尚未同步到达的组阻塞。调用方在同一事务内提交。
func checkMembershipChange(tx *sql.Tx, current, next string) error {
	if next == current || next == "" {
		return nil
	}
	target, _, err := membershipTarget(tx, next)
	if err != nil {
		return err
	}
	if !target.CanSelect(current) {
		return organization.ErrTarget
	}
	return nil
}

// attachMembership 接收 tx（与当前正文一致的事务），为归属争议填充三版组信息，返回格式、摘要或读取错误。
// 最多解析三个身份。提交时重新生成确认摘要，预览后候选被改名、解散或恢复，即使同名也须重新确认。
func (r *fieldReview) attachMembership(tx *sql.Tx) error {
	for i := range r.Rows {
		row := &r.Rows[i]
		if row.Key != "membership" {
			continue
		}
		row.Membership = make(map[string]membershipOption, 3)
		versions := make(map[string]time.Time, 3)
		var current string
		for _, col := range []struct {
			source string
			view   fieldView
		}{{"current", r.current}, {"local", r.local}, {"remote", r.remote}} {
			var id string
			if raw, ok := col.view.values["group_id"]; ok && (string(raw) == "null" || json.Unmarshal(raw, &id) != nil) {
				return errReviewStale
			}
			if col.source == "current" {
				current = id
			}
			target, version, err := membershipTarget(tx, id)
			if err != nil {
				return err
			}
			row.Membership[col.source] = membershipOption{MembershipTarget: target, Selectable: target.CanSelect(current)}
			versions[col.source] = version
		}
		token, err := syncer.CanonicalHash([]any{r.Token, row.Membership, versions})
		if err != nil {
			return err
		}
		r.Token = token
	}
	return nil
}
