// 知识关系适配器。已确认观点随学习模块同步及备份。外部资料只保留用户填写的出处，不解析地址、不读取其他模块或本机文件。
package practice

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// RelationRevisions 接收操作号 id，返回对应版本或空号下的全部修订及查询错误。使用同一事务中的单条查询，读完即关闭游标。
func (s *Store) RelationRevisions(id string) ([]domain.RelationRevision, error) {
	query := "SELECT body FROM practice_relations"
	var args []any
	if id != "" {
		query += " WHERE id=?"
		args = append(args, id)
	}
	return s.readRelations(query+" ORDER BY id", args...)
}

// readRelations 接收内部固定查询语句及绑定参数，返回关系修订或解码错误。只读语句共享当前工作单元快照，不额外加锁。
func (s *Store) readRelations(query string, args ...any) ([]domain.RelationRevision, error) {
	rows, err := s.db().Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []domain.RelationRevision
	for rows.Next() {
		var raw []byte
		var row domain.RelationRevision
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &row); err != nil {
			return nil, err
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

// decodeRelation 接收同步记录，返回通过实体键、内容摘要和领域检查的修订或错误。删除只能追加修订，禁止物理墓碑。
func decodeRelation(rec syncer.ChangeRecord) (domain.RelationRevision, error) {
	var row domain.RelationRevision
	if rec.Deleted || len(rec.Payload) > 128<<10 || json.Unmarshal(rec.Payload, &row) != nil || row.ID != rec.EntityID || makeRec("relation", row.ID, row).Hash != rec.Hash {
		return row, errors.New("知识关系记录标识或摘要错误")
	}
	for _, id := range append([]string{row.ID, row.Edge}, row.Parents...) {
		value, err := uuid.Parse(id)
		if err != nil || value == uuid.Nil || value.String() != id {
			return row, errors.New("知识关系操作号无效")
		}
	}
	return row, row.Validate()
}

// applyRelation 接收本地确认或远端到达的修订，返回合入结果或存储错误。事务内按操作号判重，对同一条边核对已到达的因果链。
// 缺少端点或父项不阻塞同步，恢复前另做完整校验。远端合入不写出站意图，即使先收到删除也不会重新发布原版本。
func (s *Store) applyRelation(rec syncer.ChangeRecord) (syncer.ApplyResult, error) {
	var zero syncer.ApplyResult
	r, err := decodeRelation(rec)
	if err != nil {
		return zero, err
	}
	prior, err := s.readRelations("SELECT body FROM practice_relations WHERE edge=? OR id=?", r.Edge, r.ID)
	if err != nil {
		return zero, err
	}
	result := syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}
	for _, old := range prior {
		if old.ID != r.ID {
			continue
		}
		if makeRec("relation", old.ID, old).Hash != rec.Hash {
			return zero, errors.New("同号知识关系内容不同")
		}
		return result, nil
	}
	if _, err = domain.RelationHistory(append(prior, r)); err != nil {
		return zero, err
	}
	body, err := json.Marshal(r)
	if err != nil {
		return zero, err
	}
	if _, err = s.db().Exec("INSERT INTO practice_relations(id,edge,body) VALUES(?,?,?)", r.ID, r.Edge, string(body)); err != nil {
		return zero, err
	}
	result.NotifyChange = true
	return result, nil
}

// AppendRelation 接收用户确认的修订，返回事务写入或登记错误。业务记录和同步意图同一事务提交，失败后由调用者整体回滚。
func (s *Store) AppendRelation(row domain.RelationRevision) error {
	if s.tx == nil {
		return errors.New("缺少知识关系写入事务")
	}
	result, err := s.applyRelation(makeRec("relation", row.ID, row))
	if err != nil {
		return err
	}
	if result.NotifyChange {
		s.recordSyncChange("relation", row.ID, false)
	}
	return s.intentErr
}

// handleRelation 接收 HTTP 请求和响应，无返回值。拒绝未识别字段，修订冲突或闭环返回 409 供页面保留编辑内容。
func (m *Module) handleRelation(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var cmd domain.RelationCommand
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&cmd) != nil || decoder.Decode(new(any)) != io.EOF {
		writeJSON(w, 400, map[string]string{"error": "知识关系请求格式无效"})
		return
	}
	at := m.now().Unix()
	// 在单一写事务中重新读取目标和完整分支，阻止并发写入窗口绕过本地环路检查。
	row, err := localWrite(m.Store, func(unit *Store) (domain.RelationRevision, error) { return application.ChangeRelation(unit, cmd, at) })
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, 200, row)
}
