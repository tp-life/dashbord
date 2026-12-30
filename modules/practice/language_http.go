// 语境生词本仅在本人工作区读取。写入需要页面启动时取得的工作区标识，禁止切换账号后误交旧页面中的原句。
package practice

import (
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"encoding/json"
	"io"
	"net/http"
)

// handleLanguage 接收响应器与请求，无返回值。读取是单次一致查询，保存由用例在同一事务内确认词条、原句与出站操作。
func (m *Module) handleLanguage(w http.ResponseWriter, r *http.Request) {
	scope := m.studyPrivateAccess(w, r)
	if scope == "" {
		return
	}
	if r.Method == http.MethodGet {
		rows, err := m.Store.LanguageRows("", "")
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": "无法读取生词本"})
			return
		}
		writeJSON(w, 200, map[string]any{"scope": scope, "rows": rows})
		return
	}
	var e domain.LanguageEntry
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
	d.DisallowUnknownFields()
	if d.Decode(&e) != nil || d.Decode(new(any)) != io.EOF || e.At != 0 {
		writeJSON(w, 400, map[string]string{"error": "请核对语言记录格式或长度"})
		return
	}
	now := m.now().Unix()
	// 写锁由 localWrite 统一取得。网络中断时客户端复用同号，不允许同号覆盖先到的内容。
	saved, err := localWrite(m.Store, func(unit *Store) (domain.LanguageEntry, error) { return application.SaveLanguage(unit, e, now) })
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, 200, saved)
}
