// 空项目属于项目聚合。复用现有项目的同步标识、恢复互斥和回执，不读取本机路径或装配部署模块。
package projects

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
)

var errEmptyConflict = errors.New("上次创建的项目已变化或不可用，请刷新项目列表后核对")

// handleCreateEmptyProject 从 r（请求）只提取项目名和本次创建标识，向 w（响应）写入结果，无返回值。
// 不接收目录、服务配置或账号，避免旧表单的残留字段被当成用户授权。失败不暴露数据库细节。
func (m *Module) handleCreateEmptyProject(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name      string `json:"name"`
		Operation string `json:"operation_id"`
	}
	if !decode(w, r, &in) {
		return
	}
	name := strings.TrimSpace(in.Name)
	op, err := uuid.Parse(in.Operation)
	if name == "" || strings.ContainsAny(name, "\x00\r\n") || err != nil || op == uuid.Nil {
		writeErr(w, http.StatusBadRequest, errors.New("请填写项目名称并使用有效的创建标识"))
		return
	}
	// 同一表单重试始终命中同一项目。标题不作为身份，不同用户意图允许创建同名项目。
	id := uuid.NewSHA1(op, []byte("projects.empty.v1")).String()
	p, created, err := m.st.createEmptyProject(id, name)
	if created {
		m.changed("新建了空项目")
	}
	switch {
	case errors.Is(err, errEmptyConflict):
		writeErr(w, http.StatusConflict, errEmptyConflict)
	case errors.Is(err, errRecyclePending):
		storeErr(w, err)
	case err != nil:
		writeErr(w, http.StatusServiceUnavailable, errors.New("暂时无法确认创建结果，请保留窗口重试"))
	case created:
		writeJSON(w, http.StatusCreated, p)
	default:
		writeJSON(w, http.StatusOK, p)
	}
}

// createEmptyProject 接收 id（由创建操作派生的项目标识）与 name（已去空白的名称），返回项目、新建标记和错误。
// 短事务原子写入项目与待登记时间，提交后才访问同步账本。重发只补领未完成的登记，不覆盖现有内容。
func (s *Store) createEmptyProject(id, name string) (*Project, bool, error) {
	if err := s.beginProjectWrite(); err != nil {
		return nil, false, err
	}
	defer s.endProjectWrite()
	// 与回收、清理和启动补登记保持相同的加锁顺序。跨进程重复提交仍由主键及短名唯一约束裁决。
	s.removalMu.Lock()
	defer s.removalMu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()
	var oldName, kind string
	var inactive bool
	err = tx.QueryRow("SELECT name,kind,archived OR recycled_at IS NOT NULL FROM projects_items WHERE id=?", id).Scan(&oldName, &kind, &inactive)
	if err == nil {
		if inactive || oldName != name || kind != ProjectKindCode {
			return nil, false, errEmptyConflict
		}
		if err = tx.Rollback(); err != nil {
			return nil, false, err
		}
		if err = s.recoverEntityReceipt("project", id); err != nil {
			return nil, false, errors.Join(errRecyclePending, err)
		}
		p, err := s.GetProject(id)
		return p, false, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}
	// 清理基线阻止旧页面复活已删除的项目。触发器还会拒绝并发提交的永久删除。
	var retired bool
	if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM projects_project_deletions WHERE project_id=?)", id).Scan(&retired); err != nil {
		return nil, false, err
	}
	if retired {
		return nil, false, errEmptyConflict
	}
	slug := strings.Trim(nonSlugChars.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if slug == "" {
		slug = "app-" + id
	}
	slug, err = uniqueProjectSlug(tx, slug, name)
	if err != nil {
		return nil, false, err
	}
	now := time.Now().UTC()
	if err = s.insertProjectRow(tx, Project{ID: id, Name: name, Slug: slug, Kind: ProjectKindCode}, now); err != nil {
		return nil, false, err
	}
	if _, err = tx.Exec("UPDATE projects_items SET recycle_pending_at=? WHERE id=?", now, id); err != nil {
		return nil, false, err
	}
	if err = tx.Commit(); err != nil {
		return nil, false, err
	}
	// 新建行的生命周期为空。只有重发才需要扫描历史回执，正常创建按本次写入时间直接登记。
	if err = s.flushRecycle(recycleReceipt{"project", id, "", now}, nil); err != nil {
		return nil, true, errors.Join(errRecyclePending, err)
	}
	p, err := s.GetProject(id)
	return p, true, err
}
