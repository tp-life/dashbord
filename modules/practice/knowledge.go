// 学习模块内部的知识图谱查询。来源位置只作为用户填写的文本展示，不触发网络请求或文件读取。
package practice

import (
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"database/sql"
	"encoding/json"
	"github.com/google/uuid"
	"io"
	"net/http"
)

// handleKnowledge 接收 HTTP 响应和请求，无返回值。读取失败返回 500。只读事务覆盖路线、进度和证据，避免同步期间同一张图混用两个版本。
func (m *Module) handleKnowledge(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	// 设备时钟配置可能需要读取数据库，必须在占用单连接之前取得评估时刻。
	now := m.now()
	tx, err := m.Store.wb.DB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法读取学习知识图谱"})
		return
	}
	defer tx.Rollback()
	data, err := application.ReadKnowledge(&Store{wb: m.Store.wb, tx: tx}, now)
	if err != nil || tx.Commit() != nil {
		writeJSON(w, 500, map[string]string{"error": "暂时无法核对学习路线与证据，请重试"})
		return
	}
	writeJSON(w, 200, data)
}

// handleMaterialPreview 接收 HTTP 请求和响应，无返回值。请求只允许版本化位置，错误时返回 400 或 409。
// 所有选项来自一条查询得到的有序目标修订快照，预览没有写入，不需要额外写锁或事务。
func (m *Module) handleMaterialPreview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var selection []domain.MaterialSelection
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&selection) != nil || decoder.Decode(new(any)) != io.EOF {
		writeJSON(w, 400, map[string]string{"error": "资料选择格式错误"})
		return
	}
	preview, err := application.PreviewMaterials(m.Store, selection, uuid.NewString)
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, preview)
}
