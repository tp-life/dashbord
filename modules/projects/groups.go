// 项目组只管理归类。组名及解散状态属于组，单个项目的归属属于项目，均通过 projects 原有通道同步与备份。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"dashbord/modules/projects/domain/lifecycle"
	"dashbord/modules/projects/domain/organization"
	"github.com/google/uuid"
)

const groupSelect = "SELECT id,name,lifecycle_json,updated_at FROM projects_groups"

// projectGroup 是带本机编辑版本的组。只有嵌入的领域值进入跨设备消息。
type projectGroup struct {
	organization.Group
	ID        string    `json:"id"`
	UpdatedAt time.Time `json:"updated_at"`
}

// membership 保留原归属供重新分组时核对。未收到组或组已解散时不以引用推断组仍可见。
type membership struct {
	ProjectID string    `json:"project_id"`
	GroupID   string    `json:"group_id"`
	UpdatedAt time.Time `json:"updated_at"`
}

// groupCatalog 仅返回分组所需标识及版本，项目名称使用现有列表，避免重复读取仓库和脚本。
type groupCatalog struct {
	Groups  []projectGroup `json:"groups"`
	Members []membership   `json:"members"`
}

// scanProjectGroup 接收 sc（单行或游标），返回组和本机版本，缺失、损坏或不支持的批次返回错误。
func scanProjectGroup(sc scanner) (projectGroup, error) {
	var g projectGroup
	var raw string
	if err := sc.Scan(&g.ID, &g.Name, &raw, &g.UpdatedAt); err != nil {
		return g, err
	}
	state, err := readLifecycle(raw)
	if err != nil {
		return g, err
	}
	g.Life = state
	return g, g.Validate()
}

// readProjectGroups 接收 db（只读连接或事务），按名称和稳定标识返回组列表或错误。只占用一个游标，不加写锁。
func readProjectGroups(db projectRows) ([]projectGroup, error) {
	rows, err := db.Query(groupSelect + " ORDER BY name COLLATE NOCASE,id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []projectGroup{}
	for rows.Next() {
		g, err := scanProjectGroup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// groupCatalog 接收 ctx（请求上下文），返回组和可见项目的归属，查询错误时丢弃整份结果。
// 只读事务让解散状态与成员共享同一快照。回收项目仍保有原组标识，但不计入当前成员。
func (s *Store) groupCatalog(ctx context.Context) (groupCatalog, error) {
	var out groupCatalog
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	out.Groups, err = readProjectGroups(tx)
	if err != nil {
		return out, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT id,group_id,updated_at FROM projects_live_items ORDER BY id")
	if err != nil {
		return out, err
	}
	defer rows.Close()
	out.Members = []membership{}
	for rows.Next() {
		var ref membership
		if err = rows.Scan(&ref.ProjectID, &ref.GroupID, &ref.UpdatedAt); err != nil {
			return groupCatalog{}, err
		}
		out.Members = append(out.Members, ref)
	}
	if err = rows.Err(); err != nil {
		return groupCatalog{}, err
	}
	return out, tx.Commit()
}

// groupCommand 只接收一个作用对象。成员变更同时携带原归属与项目版本，改入新组还需确认目标版本。
type groupCommand struct {
	Action        string    `json:"action"`
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Batch         string    `json:"batch"`
	Expected      time.Time `json:"expected"`
	ProjectID     string    `json:"project_id"`
	Previous      string    `json:"previous"`
	TargetVersion time.Time `json:"target_version"`
}

// updateMembership 在 tx（当前事务）内校验 cmd（成员变更），以 now（UTC 时间）记录新版本。
// 返回出站凭据或版本、目标、数据库错误。仅更改归属，档案、脚本及仓库地址不参与写入。
func updateMembership(tx *sql.Tx, cmd groupCommand, now time.Time) (recycleReceipt, error) {
	item := recycleReceipt{kind: "project", id: cmd.ProjectID, at: now}
	var current string
	var at time.Time
	err := tx.QueryRow("SELECT group_id,updated_at,lifecycle_json FROM projects_live_items WHERE id=? AND recycle_pending_at IS NULL", cmd.ProjectID).Scan(&current, &at, &item.raw)
	if err != nil {
		return item, err
	}
	if current != cmd.Previous || !at.Equal(cmd.Expected) || cmd.ID == current {
		return item, errRemovalConflict
	}
	// 主动清空可以解除悬空引用。仅对实际新建的关联核对当前组和用户选择时的目标版本。
	if cmd.ID != "" {
		target, version, err := membershipTarget(tx, cmd.ID)
		if err != nil {
			return item, err
		}
		if !target.CanSelect(current) || !version.Equal(cmd.TargetVersion) {
			return item, organization.ErrTarget
		}
	}
	// SQLite 的读写事务会拒绝把过期快照升级成写入。使用同一事务读取和更新，竞争失败不自动重放用户操作。
	result, err := tx.Exec("UPDATE projects_items SET group_id=?,updated_at=?,recycle_pending_at=? WHERE id=? AND group_id=? AND recycled_at IS NULL AND recycle_pending_at IS NULL", cmd.ID, now, now, cmd.ProjectID, current)
	if err != nil {
		return item, err
	}
	if n, err := result.RowsAffected(); err != nil {
		return item, err
	} else if n != 1 {
		return item, errRemovalConflict
	}
	return item, nil
}

// editGroup 在 tx（项目事务）内执行 cmd（组命令），使用 now（本机时间）产生版本，返回登记凭据或业务和存储错误。
// 解散只写一条带批次的组记录。恢复后仅仍引用这个组的成员重新可见，避免恢复旧集合时撤销后来改组或明确解绑。
func editGroup(tx *sql.Tx, cmd groupCommand, now time.Time) (recycleReceipt, error) {
	item := recycleReceipt{kind: "group", id: cmd.ID, at: now}
	var g projectGroup
	var err error
	if cmd.Action == "create" {
		item.id = uuid.NewString()
	} else {
		g, err = scanProjectGroup(tx.QueryRow(groupSelect+" WHERE id=? AND recycle_pending_at IS NULL", cmd.ID))
		if err != nil {
			return item, err
		}
		if !g.UpdatedAt.Equal(cmd.Expected) {
			return item, errRemovalConflict
		}
	}
	if cmd.Action == "dissolve" {
		cmd.Batch = uuid.NewString()
	}
	next, err := g.Change(cmd.Action, cmd.Name, cmd.Batch, now)
	if err != nil {
		return item, err
	}
	item.raw, err = lifecycleJSON(next.Life)
	if err != nil {
		return item, err
	}
	if cmd.Action == "create" {
		_, err = tx.Exec("INSERT INTO projects_groups(id,name,updated_at,recycle_pending_at) VALUES(?,?,?,?)", item.id, next.Name, now, now)
	} else {
		_, err = tx.Exec("UPDATE projects_groups SET name=?,lifecycle_json=?,updated_at=?,recycle_pending_at=? WHERE id=?", next.Name, item.raw, now, now, item.id)
	}
	return item, err
}

// changeGroup 接收 ctx（上下文）和 cmd（已解码命令），返回实际变更的标识及提交或补登记错误。
// 与回收、恢复和清理共用写保护。业务变更和待登记标记原子提交，释放连接后再调用内核，失败时启动补登。
func (s *Store) changeGroup(ctx context.Context, cmd groupCommand) (string, error) {
	if err := s.beginProjectWrite(); err != nil {
		return "", err
	}
	defer s.endProjectWrite()
	s.removalMu.Lock()
	defer s.removalMu.Unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	var item recycleReceipt
	if cmd.Action == "assign" {
		item, err = updateMembership(tx, cmd, now)
	} else {
		item, err = editGroup(tx, cmd, now)
	}
	if err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	if err = s.flushRecycle(item, nil); err != nil {
		return item.id, errors.Join(errRecyclePending, err)
	}
	return item.id, nil
}

// handleGroups 接收 w（响应）与 r（读取请求），无返回值。整份快照读取失败返回可重试错误，不伪造空列表。
func (m *Module) handleGroups(w http.ResponseWriter, r *http.Request) {
	out, err := m.st.groupCatalog(r.Context())
	if err != nil {
		writeErr(w, 503, errors.New("暂时无法读取项目组"))
		return
	}
	writeJSON(w, 200, out)
}

// handleGroupChange 接收 w（响应）和 r（单项写请求），无返回值。旧版本返回冲突，已提交待登记返回警告。
// 业务提交之后才刷新页面，避免同步登记失败时用户重复创建同一个组。
func (m *Module) handleGroupChange(w http.ResponseWriter, r *http.Request) {
	var cmd groupCommand
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&cmd) != nil {
		writeErr(w, 400, errors.New("项目组请求无效"))
		return
	}
	id, err := m.st.changeGroup(r.Context(), cmd)
	if id != "" {
		m.changed("更新了项目分组")
	}
	switch {
	case err == nil:
		writeJSON(w, 200, map[string]string{"id": id})
	case errors.Is(err, errRecyclePending):
		writeJSON(w, 202, map[string]string{"id": id, "warning": errRecyclePending.Error()})
	case errors.Is(err, organization.ErrName), errors.Is(err, lifecycle.ErrInvalid):
		writeErr(w, 400, err)
	case errors.Is(err, organization.ErrTarget), errors.Is(err, errRemovalConflict), errors.Is(err, lifecycle.ErrChanged), errors.Is(err, sql.ErrNoRows):
		writeErr(w, 409, errors.New("项目或分组已变化，请刷新后重试"))
	default:
		writeErr(w, 503, errors.New("暂时无法修改项目组，请稍后重试"))
	}
}

// upsertProjectGroup 把 id（组标识）与 g（便携组值）写入 tx（同步或恢复事务），返回校验或写入错误。
// 禁止覆盖待登记的本机版本。合入不产生出站，业务时间只用于当前设备的编辑保护。
func upsertProjectGroup(tx *sql.Tx, id string, g organization.Group) error {
	if err := g.Validate(); err != nil {
		return err
	}
	raw, err := lifecycleJSON(g.Life)
	if err != nil {
		return err
	}
	result, err := tx.Exec(`INSERT INTO projects_groups(id,name,lifecycle_json,updated_at) VALUES(?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET name=excluded.name,lifecycle_json=excluded.lifecycle_json,updated_at=excluded.updated_at
 WHERE projects_groups.recycle_pending_at IS NULL`, id, g.Name, raw, time.Now().UTC())
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errRecyclePending
	}
	return nil
}
