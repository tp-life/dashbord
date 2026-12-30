// 书目核对只追加学习模块已有的 material 修订，随该实体同步、归档和恢复。比较索引可由目录重建，不单独持久化。
package practice

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
)

// handleMaterialMatch 接收响应流和请求，返回空。身份、版本或关联失效时拒绝本次操作，存储失败时不暴露数据库细节。
func (m *Module) handleMaterialMatch(w http.ResponseWriter, r *http.Request) {
	if m.studyPrivateAccess(w, r) == "" {
		return
	}
	var cmd application.MatchRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&cmd) != nil || dec.Decode(new(any)) != io.EOF {
		writeJSON(w, 400, map[string]string{"error": "请核对资料选择"})
		return
	}
	// 同步写入和撤销都由一笔事务持有双方快照，任意一个出站登记失败则回滚。回调接收事务仓储，返回修订数量及错误。
	n, err := localWrite(m.Store, func(unit *Store) (int, error) { return application.ApplyMaterialMatch(unit, cmd) })
	if err != nil {
		var issue domain.ExchangeIssue
		if errors.As(err, &issue) {
			writeJSON(w, 409, map[string]string{"error": issue.Error()})
		} else {
			writeJSON(w, 503, map[string]string{"error": "暂时无法核对资料，请按原选择重试"})
		}
		return
	}
	if n > 0 {
		m.emitChanged()
	}
	writeJSON(w, 200, map[string]int{"saved": n})
}
