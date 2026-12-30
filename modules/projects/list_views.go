// 命名视图只写项目自有表。偏好通道以单个视图为单位同步，局部版本号只用于防止旧页面覆盖新内容。
package projects

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"

	"dashbord/modules/hostkit/syncledger"
	"dashbord/modules/projects/domain/listview"
)

const viewEntity = "projects_list_view"

var errViewPending = errors.New("视图已经保存到本机，同步登记待重试")

// savedView 是本机页面读模型。Revision 只在当前数据库有意义，不能作为跨端身份或排序依据。
type savedView struct {
	ID       string        `json:"id"`
	Revision string        `json:"revision"`
	View     listview.View `json:"view"`
}

// viewList 将可见视图与待登记状态取自同一快照，删除待办也必须能在页面上重试。
type viewList struct {
	Items   []savedView `json:"items"`
	Pending bool        `json:"pending"`
}

// decodeView 接收 raw（JSON 正文），返回经过协议和领域校验的视图或错误。拒绝未知字段、缺项及空值，
// 特别是 group 缺失不能被解释为“未分组”，archived 缺失不能变成“当前项目”。
func decodeView(raw json.RawMessage) (listview.View, error) {
	var v listview.View
	var fields map[string]json.RawMessage
	if len(raw) > 128<<10 || decodePortable(raw, &v) != nil || json.Unmarshal(raw, &fields) != nil {
		return v, listview.ErrInvalid
	}
	for _, key := range []string{"schema", "name", "layout", "sort", "group", "tags", "flags", "archived", "source", "platform", "run", "hidden", "width"} {
		if len(fields[key]) == 0 || string(fields[key]) == "null" {
			return v, listview.ErrInvalid
		}
	}
	return v.Normalize()
}

// listViews 无参数，返回列表快照及读取或解码错误。单条查询自带一致性读，不持有应用写锁，避免阻塞偏好导出。
func (s *Store) listViews() (viewList, error) {
	out := viewList{Items: []savedView{}}
	rows, err := s.db.Query("SELECT id,revision,body,pending_at IS NOT NULL FROM projects_list_views WHERE body IS NOT NULL OR pending_at IS NOT NULL ORDER BY id")
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var item savedView
		var body sql.NullString
		var pending bool
		if err = rows.Scan(&item.ID, &item.Revision, &body, &pending); err != nil {
			return out, err
		}
		out.Pending = out.Pending || pending
		if !body.Valid {
			continue
		}
		if !listview.ValidID(item.ID) {
			return out, listview.ErrInvalid
		}
		if item.View, err = decodeView([]byte(body.String)); err != nil {
			return out, err
		}
		out.Items = append(out.Items, item)
	}
	return out, rows.Err()
}

// recoverViewChanges 无参数，在启动或人工重试时补齐未确认的本地变更，返回数据库或登记错误。
// 串行扫描后先关闭结果集再访问内核账本，避免单连接 SQLite 在持有读游标时等待自身。
func (s *Store) recoverViewChanges() error {
	s.viewMu.Lock()
	defer s.viewMu.Unlock()
	rows, err := s.db.Query("SELECT id,revision,body IS NULL,pending_at FROM projects_list_views WHERE pending_at IS NOT NULL ORDER BY pending_at,id")
	if err != nil {
		return err
	}
	var jobs []viewReceipt
	for rows.Next() {
		var job viewReceipt
		if err = rows.Scan(&job.id, &job.revision, &job.deleted, &job.at); err != nil {
			rows.Close()
			return err
		}
		jobs = append(jobs, job)
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil || len(jobs) == 0 {
		return err
	}
	ledger, err := syncledger.Load(s.wb.SyncTables, SyncModPreferences)
	if err != nil {
		return err
	}
	for _, job := range jobs {
		err = errors.Join(err, s.finishViewChange(job, ledger))
	}
	return err
}

// viewReceipt 记录一次已提交的本机修改。即使删后正文为空，也能按原实体身份重新登记墓碑。
type viewReceipt struct {
	id, revision string
	deleted      bool
	at           time.Time
}

// finishViewChange 在调用方持有视图锁时接收 job（本次变更）和 ledger（可选恢复账本），返回登记或确认错误。
// 内核需要独立事务，业务提交之后才调用。按版本清除标记，避免其他连接的新修改被旧回执误认。
func (s *Store) finishViewChange(job viewReceipt, ledger *syncledger.Receipts) error {
	done, err := ledger.Contains(viewEntity, job.id, job.deleted, job.at)
	if err != nil {
		return err
	}
	if !done {
		if err = s.RecordSyncChange(SyncModPreferences, viewEntity, job.id, job.deleted); err != nil {
			return err
		}
	}
	_, err = s.db.Exec("UPDATE projects_list_views SET pending_at=NULL WHERE id=? AND revision=?", job.id, job.revision)
	return err
}

// writeView 接收 id、expected（字符串身份与预期版本）、v（规范视图指针，空表示删除）、remote（是否由内核合入）。
// 返回本机新版本或冲突、数据库及登记错误。远端和恢复只替换偏好，不读取其他表或重发出站。
func (s *Store) writeView(id, expected string, v *listview.View, remote bool) (string, error) {
	if !listview.ValidID(id) {
		return "", listview.ErrInvalid
	}
	if !remote {
		if err := s.beginProjectWrite(); err != nil {
			return "", err
		}
		defer s.endProjectWrite()
	}
	s.viewMu.Lock()
	defer s.viewMu.Unlock()
	// 一次短事务核对版本与新关联，并原子保存正文和待办。SQLite 快照已过期时放弃写入，不重试旧授权。
	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var revision string
	var old sql.NullString
	var pending bool
	err = tx.QueryRow("SELECT revision,body,pending_at IS NOT NULL FROM projects_list_views WHERE id=?", id).Scan(&revision, &old, &pending)
	exists := err == nil
	if !exists && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if pending {
		return "", errViewPending
	}
	var body, at any
	if v != nil {
		raw, err := json.Marshal(v)
		if err != nil {
			return "", err
		}
		body = string(raw)
	}
	job := viewReceipt{id: id, revision: uuid.NewString(), deleted: v == nil, at: time.Now().UTC()}
	if !remote {
		// 创建请求重发只接受内容完全相同的活跃实体。已删除的身份不能通过重试重新创建。
		if expected == "" && old.Valid && old.String == body {
			return revision, nil
		}
		if expected == "" && (exists || v == nil) || expected != "" && (!old.Valid || expected != revision) {
			return "", listview.ErrConflict
		}
		if v != nil {
			var previous listview.View
			if old.Valid {
				if previous, err = decodeView([]byte(old.String)); err != nil {
					return "", err
				}
			}
			if v.NeedsGroup(previous.Group) {
				target, _, err := membershipTarget(tx, v.Group)
				if err != nil {
					return "", err
				}
				if !target.CanSelect(previous.Group) {
					return "", listview.ErrGroup
				}
			}
		}
		at = job.at
	}
	// 同值远端重放保留原并发版本，避免无实际修改时使已打开的编辑表单失效。
	if exists && (v == nil && !old.Valid || old.Valid && old.String == body) {
		return revision, nil
	}
	_, err = tx.Exec(`INSERT INTO projects_list_views(id,body,revision,pending_at) VALUES(?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET body=excluded.body,revision=excluded.revision,pending_at=excluded.pending_at`, id, body, job.revision, at)
	if err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	if !remote {
		if err = s.finishViewChange(job, nil); err != nil {
			return job.revision, errViewPending
		}
	}
	return job.revision, nil
}

// PrefSpecs 无参数，返回项目贡献给全局偏好的集合描述，无异常。每个命名视图独立参与冲突判定，
// 同一视图的条件与列配置是一次明确的整份替换，不能把两台设备的筛选条件拼接成用户未确认的范围。
func (m *Module) PrefSpecs() []syncer.PrefEntitySpec {
	// 快捷键按动作独立登记，避免用整份键位表覆盖另一端对其他动作的修改。
	return []syncer.PrefEntitySpec{
		{EntityType: viewEntity, Order: 140, List: m.st.exportViews, Upsert: m.st.applyView, Delete: m.st.removeView, RemoteLabel: viewLabel},
		{EntityType: shortcutEntity, Order: 141, List: m.st.exportShortcuts, Upsert: m.st.applyShortcut, Delete: m.st.removeShortcut, RemoteLabel: shortcutLabel},
		{EntityType: displayEntity, Order: 142, List: m.st.exportDisplay, Upsert: m.st.applyDisplay, Delete: m.st.removeDisplay, RemoteLabel: displayLabel},
	}
}

// exportViews 接收导出选项（无凭据字段），返回每个视图的稳定标识、名称和便携值，未完成登记时拒绝导出。
func (s *Store) exportViews(_ syncer.ExportOpts) ([]syncer.PrefEntity, error) {
	list, err := s.listViews()
	if err != nil {
		return nil, err
	}
	if list.Pending {
		return nil, errViewPending
	}
	items := make([]syncer.PrefEntity, 0, len(list.Items))
	for _, item := range list.Items {
		items = append(items, syncer.PrefEntity{ID: item.ID, Label: item.View.Name, Payload: item.View})
	}
	return items, nil
}

// applyView 接收 id（同步身份）、raw（便携正文）及应用选项，返回协议或入库错误。组可晚于视图到达。
func (s *Store) applyView(id string, raw json.RawMessage, _ syncer.ApplyOpts) error {
	v, err := decodeView(raw)
	if err != nil {
		return err
	}
	_, err = s.writeView(id, "", &v, true)
	return err
}

// removeView 接收 id（远端删除身份），返回校验或数据库错误。只删除视图，不影响项目及组。
func (s *Store) removeView(id string) error {
	_, err := s.writeView(id, "", nil, true)
	return err
}

// viewLabel 接收 raw（远端正文），返回冲突中心标题。格式不识别时显示通用名称，避免回显未知字段。
func viewLabel(raw json.RawMessage) string {
	if v, err := decodeView(raw); err == nil {
		return v.Name
	}
	return "项目列表视图"
}
