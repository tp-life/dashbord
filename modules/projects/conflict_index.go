// 项目冲突索引区分界面可显示的部分列表和高风险操作依赖的完整快照。
// 冲突及其副本由现有本机同步账本管理，索引按需读取，不复制、持久化或参与项目同步及备份。
package projects

import (
	"context"
	"errors"

	wbstore "github.com/tp-life/workbench/store"
)

// 兼容工作台旧版列表的查询上限。恰好返回上限也无法判断是否有更早的冲突，不能据此授权清理。
const legacyConflictLimit = 200

var errConflictIndexIncomplete = errors.New("当前宿主无法核对全部项目冲突，请先处理部分冲突或升级宿主")

// conflictIndex 接收 ctx（查询上下文）及 summaries（是否展示摘要），返回未解决的身份、是否完整和查询错误。
// 宿主端口已绑定模块，独立宿主缺席时只调用内核公开接口。拒绝跨分区、已解决或缺失原身份的索引。
func (s *Store) conflictIndex(ctx context.Context, summaries bool) ([]wbstore.SyncConflict, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	var rows []wbstore.SyncConflict
	var err error
	complete := true
	if load := s.hooks.OpenConflictsV1; load != nil {
		rows, err = load(ctx, summaries)
	} else {
		rows, err = s.wb.ListSyncConflictsFiltered(true, SyncModProjects)
		complete = len(rows) < legacyConflictLimit
	}
	if err != nil {
		return nil, false, err
	}
	for i := range rows {
		c := &rows[i]
		if c.Module != SyncModProjects || c.Resolved || c.ID == "" || c.EntityType == "" || c.EntityID == "" {
			return nil, false, errors.New("项目同步冲突索引不完整")
		}
		// 兼容端可能连带解密了原件。只把白名单列传递给下游，避免响应或出错日志意外携带正文。
		index := wbstore.SyncConflict{ID: c.ID, Module: c.Module, Kind: c.Kind, EntityType: c.EntityType, EntityID: c.EntityID, CopyID: c.CopyID}
		if summaries {
			index.Summary, index.CreatedAt = c.Summary, c.CreatedAt
		}
		*c = index
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	return rows, complete, nil
}

// requiredConflicts 接收 ctx（操作上下文），返回完整冲突身份。截断或查询失败时返回错误，调用方不得按零冲突继续。
func (s *Store) requiredConflicts(ctx context.Context) ([]wbstore.SyncConflict, error) {
	rows, complete, err := s.conflictIndex(ctx, false)
	if err != nil {
		return nil, err
	}
	if !complete {
		return nil, errConflictIndexIncomplete
	}
	return rows, nil
}

// restoreConflictCount 接收 ctx（请求上下文）和 session（可选的恢复会话），返回范围内未解决冲突数或不完整错误。
// 整模块恢复会重设该分区的账本。局部恢复只核对写入对象和复用的依赖，冲突副本与原件重合也只计一次。
func (s *Store) restoreConflictCount(ctx context.Context, session *restoreSession) (int, error) {
	rows, err := s.requiredConflicts(ctx)
	if err != nil {
		return 0, err
	}
	if session == nil || session.selection == nil {
		return len(rows), nil
	}
	n := 0
	for _, c := range rows {
		if session.selection.Includes(c.EntityType, c.EntityID, c.CopyID) {
			n++
		}
	}
	return n, nil
}
