// 项目字段冲突只处理当前模块的项目组、项目、任务和里程碑正文。冲突账本由工作台保存，通过公开接口读写，不访问其私表。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"time"

	"dashbord/modules/projects/domain/board"
	"dashbord/modules/projects/domain/changes"
	"dashbord/modules/projects/domain/organization"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

var errReviewBusy = errors.New("有项目编辑或冲突处理尚未完成，请稍后重试")
var errReviewStale = errors.New("冲突记录或当前内容已变化，请重新读取后核对")
var errReviewPending = errors.New("内容已保存，冲突登记未完成。请重新读取并核对当前值后再次确认")

// reviewRow 只包含争议组及可展示的值，不向浏览器返回整份项目、脚本或凭据。
type reviewRow struct {
	Membership map[string]membershipOption `json:"membership,omitempty"`
	Key        string                      `json:"key"`
	Label      string                      `json:"label"`
	Protected  bool                        `json:"protected"`
	Editable   bool                        `json:"editable"`
	Current    map[string]json.RawMessage  `json:"current,omitempty"`
	Local      map[string]json.RawMessage  `json:"local,omitempty"`
	Remote     map[string]json.RawMessage  `json:"remote,omitempty"`
}

// fieldReview 包含展示数据和仅服务端使用的字段视图。确认摘要将这次预览与同一条冲突和本机现状绑定。
type fieldReview struct {
	Token                  string      `json:"token"`
	Rows                   []reviewRow `json:"rows"`
	current, local, remote fieldView
	groups                 []changes.Group
}

// fieldReviewInput 仅接受确认摘要与字段选择。实体标识及原值始终从本机冲突账本读取。
type fieldReviewInput struct {
	Token   string                    `json:"token"`
	Choices map[string]changes.Choice `json:"choices"`
}

// reviewable 接收 c（内核冲突记录），返回是否由本入口负责，无错误。部署和历史整条冲突保留原入口。
func reviewable(c wbstore.SyncConflict) bool {
	return !c.Resolved && c.Module == SyncModProjects && c.Kind == "field_conflict" && len(changes.Groups(c.EntityType)) > 0
}

// reviewValues 接收 view（已解析的正文）及 g（字段组），返回该组已存在的键值，无错误。
// 空映射代表已清除。受保护字段在调用前排除，不依赖前端隐藏。
func reviewValues(view fieldView, g changes.Group) map[string]json.RawMessage {
	values := make(map[string]json.RawMessage)
	copyGroup(values, view.values, g)
	return values
}

// prepareReview 以 c（内核冲突）和 current（本机最新正文）生成三版对照。缺失、异常或已不再有争议的记录返回错误。
// 只比较两份候选之间真正竞争的组，之后在本机新增的其他编辑不纳入可覆盖范围。
func prepareReview(c *wbstore.SyncConflict, current syncer.ChangeRecord) (fieldReview, error) {
	var out fieldReview
	var err error
	out.current, err = splitFields(current)
	if err != nil {
		return out, err
	}
	out.local, err = splitFields(syncer.ChangeRecord{EntityType: c.EntityType, Payload: json.RawMessage(c.LocalPayload)})
	if err != nil {
		return out, err
	}
	out.remote, err = splitFields(syncer.ChangeRecord{EntityType: c.EntityType, Payload: json.RawMessage(c.RemotePayload)})
	if err != nil {
		return out, err
	}
	if out.local.fixed != out.remote.fixed {
		return out, errReviewStale
	}
	// 任务改号不改变稳定标识。禁止将旧项目的里程碑或工作流复制给另一项目。
	for _, v := range []fieldView{out.local, out.remote} {
		if string(v.values["project_id"]) != string(out.current.values["project_id"]) {
			return out, errReviewStale
		}
	}
	for _, g := range changes.Groups(c.EntityType) {
		if out.local.hashes[g.Name] == out.remote.hashes[g.Name] {
			continue
		}
		row := reviewRow{Key: g.Name, Label: fieldTitles[g.Name], Protected: g.Protected(), Editable: g.Editable()}
		if !row.Protected {
			row.Current = reviewValues(out.current, g)
			row.Local = reviewValues(out.local, g)
			row.Remote = reviewValues(out.remote, g)
		}
		out.groups = append(out.groups, g)
		out.Rows = append(out.Rows, row)
	}
	if len(out.Rows) == 0 {
		return out, errReviewStale
	}
	// 确认摘要不包含凭据或其摘要。受保护组只能保持当前值，既不展示旧值也不据此写回。
	out.Token, err = syncer.CanonicalHash([]any{c.ID, c.EntityType, c.EntityID, c.LocalHLC, c.RemoteHLC, current.Hash, out.Rows})
	return out, err
}

// selected 接收 input（用户逐组决议），返回以当前版本为底的正文或过期、缺项、非法文本错误。
// 浏览器不能提交结构化字段值或生命周期，缺失的可选键按候选原样删除。
func (r fieldReview) selected(input fieldReviewInput) (json.RawMessage, error) {
	if input.Token == "" || input.Token != r.Token || len(input.Choices) != len(r.groups) {
		return nil, errReviewStale
	}
	values := maps.Clone(r.current.values)
	for i, g := range r.groups {
		choice, err := g.Decide(input.Choices[g.Name])
		if err != nil {
			return nil, err
		}
		// 只能从本次事务中重新解析的候选里选择。即使绕过页面直接提交也不能把项目移入失效组。
		if g.Name == "membership" && choice.Source != "unassign" && !r.Rows[i].Membership[choice.Source].Selectable {
			return nil, organization.ErrTarget
		}
		switch choice.Source {
		case "unassign":
			delete(values, "group_id")
		case "local":
			copyGroup(values, r.local.values, g)
		case "remote":
			copyGroup(values, r.remote.values, g)
		case "edit":
			raw, err := json.Marshal(choice.Text)
			if err != nil {
				return nil, err
			}
			values[g.Fields[0]] = raw
		}
		// 同版本不同内容的选择必须产生新版本，不能依赖临时获胜设备的顺序。候选都由服务端构造。
		if g.Name == "checklist" {
			var selected, left, right board.Checklist
			if json.Unmarshal(values[g.Name], &selected) != nil || json.Unmarshal(r.local.values[g.Name], &left) != nil || json.Unmarshal(r.remote.values[g.Name], &right) != nil {
				return nil, errReviewStale
			}
			resolved, err := selected.Decide(left, right)
			if err != nil {
				return nil, err
			}
			values[g.Name], err = json.Marshal(resolved)
			if err != nil {
				return nil, err
			}
		}
	}
	return json.Marshal(values)
}

// reviewCurrent 接收 tx（本次事务）及 c（待处理冲突），返回当前可见版本或读取错误。缺失的记录绝不重建。
// 复用远端合入的规范投影，项目仅取非凭据版本，后续写入也不覆盖凭据列。
func (s *Store) reviewCurrent(tx *sql.Tx, c *wbstore.SyncConflict) (syncer.ChangeRecord, error) {
	if c.EntityType == "project" {
		row, err := s.scanProjectSyncRow(tx.QueryRow("SELECT "+projectSyncCols+" FROM projects_items WHERE id=?", c.EntityID))
		if err != nil {
			return syncer.ChangeRecord{}, err
		}
		return encodeProjectRecord("project", c.EntityID, toProjectPayload(*row, false))
	}
	p, err := localPlan(tx, c.EntityType, c.EntityID)
	if err != nil {
		return syncer.ChangeRecord{}, err
	}
	if p == nil {
		return syncer.ChangeRecord{}, errReviewStale
	}
	return p.record(p.life)
}

// writeReview 接收 tx（包含版本复核的事务）、c（目标冲突）和 raw（服务端合成正文），返回校验或持久化错误。
// 项目只更新白名单资料列，不重写脚本、路径、仓库绑定或凭据。任务严格检查里程碑归属，引用过期不能静默解绑。
func writeReview(tx *sql.Tx, c *wbstore.SyncConflict, raw json.RawMessage) error {
	if c.EntityType == "project" {
		var p projectPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			return err
		}
		tags, err := json.Marshal(p.Tags)
		if err != nil {
			return err
		}
		links, err := json.Marshal(normalizeProjectLinks(p.Links))
		if err != nil {
			return err
		}
		layout, err := encodeBoard(p.Columns)
		if err != nil {
			return err
		}
		result, err := tx.Exec(`UPDATE projects_items SET board_json=?,name=?,description=?,tags_json=?,links_json=?,note_id=?,archived=?,pinned=?,group_id=?,stage=?,updated_at=? WHERE id=? AND recycle_pending_at IS NULL`, layout, p.Name, p.Description, string(tags), string(links), p.NoteID, p.Archived, p.Pinned, p.GroupID, p.Stage, time.Now().UTC(), c.EntityID)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return errReviewStale
		}
		return nil
	}
	p, err := decodePlan(c.EntityType, c.EntityID, raw)
	if err != nil {
		return err
	}
	if p.kind == "task" {
		current, err := localPlan(tx, p.kind, p.id)
		if err != nil {
			return err
		}
		if current == nil {
			return errReviewStale
		}
		if err = prepareWorkResolution(tx, current, &p); err != nil {
			return err
		}
		adjusted, err := upsertTask(tx, fromTaskPayload(p.id, p.task), true)
		if err != nil {
			return err
		}
		if adjusted {
			return errReviewStale
		}
		return nil
	}
	return p.write(tx)
}

// reviewConflict 接收 ctx（请求上下文）、id（冲突标识）、input（空为预览）及 window（本机确认窗口），返回三版投影或处理错误。
// 写入期间排除同一连接池的恢复、清理及普通编辑，SQLite 事务再次核对正文。账本调用在事务外，避免单连接死锁。
// 提交后先登记原实体再关闭冲突。任一登记失败时保留入口，重新预览后即使选择当前值也可补登记。
func (s *Store) reviewConflict(ctx context.Context, id string, input *fieldReviewInput, window confirmationWindow) (fieldReview, error) {
	var empty fieldReview
	if input != nil {
		if err := s.beginExclusiveProjectWrite(errReviewBusy); err != nil {
			return empty, err
		}
		defer s.endProjectWrite()
		if err := NewProjectsAdapter(s).requireRestoreComplete(ctx); err != nil {
			return empty, err
		}
	}
	// 先取得写窗口再核对恢复代次，失效的选择连上一次登记也不能代为重试。
	if !window.current(s) {
		return empty, errReviewStale
	}
	c, err := s.wb.GetSyncConflict(id)
	if err != nil || c == nil || !reviewable(*c) {
		return empty, errReviewStale
	}
	if input != nil {
		// 上一次已落盘而登记中断时，允许当前记录先补登。只处理同一标识，不自动确认任何冲突。
		s.removalMu.Lock()
		defer s.removalMu.Unlock()
		if err = s.recoverEntityReceipt(c.EntityType, c.EntityID); err != nil {
			return empty, errRecyclePending
		}
		if err = s.requireRemovalReceipts(); err != nil {
			return empty, err
		}
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: input == nil})
	if err != nil {
		return empty, err
	}
	defer tx.Rollback()
	current, err := s.reviewCurrent(tx, c)
	if err != nil {
		return empty, err
	}
	review, err := prepareReview(c, current)
	if err == nil && c.EntityType == "project" {
		err = review.attachMembership(tx)
	}
	if err != nil {
		return empty, err
	}
	// 候选组也参与版本计算。最后再绑定本机身份，避免重算组版本时覆盖身份摘要。
	review.Token = projectWindowScope("field-review/v1", id, window.reader, review.Token)
	if input == nil {
		return review, nil
	}
	raw, err := review.selected(*input)
	if err != nil {
		return empty, err
	}
	hash, err := syncer.CanonicalHash(raw)
	if err != nil {
		return empty, err
	}
	if hash != current.Hash {
		if err = writeReview(tx, c, raw); err != nil {
			return empty, err
		}
	}
	if err = s.commitConflictContent(tx, c.EntityType, c.EntityID); err != nil {
		return empty, err
	}
	if err = s.wb.ResolveSyncConflictWithAction(c.ID, "merge_fields"); err != nil {
		return empty, errReviewPending
	}
	return empty, nil
}
