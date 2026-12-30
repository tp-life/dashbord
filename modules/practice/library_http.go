// 私有库接口复用学习工作区身份。所有读取禁止缓存，来源预览和个人交换文件不会自动写库，也不会请求外部服务。
package practice

import (
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
)

// libraryRequest 同一次操作携带页面显示的面试授权，避免录入时授权变化导致敏感信息被意外上传。
type libraryRequest struct {
	domain.LibraryInput
	Sync   *bool `json:"sync"`
	Backup *bool `json:"backup"`
}

// handleLibrary 接收工作区响应器与请求，无返回值。常规写入与只读预览分开执行，读取同一快照内的训练限制与内容。
func (m *Module) handleLibrary(w http.ResponseWriter, r *http.Request) {
	scope := m.studyPrivateAccess(w, r)
	if scope == "" {
		return
	}
	now := m.now()
	op := r.URL.Query().Get("op")
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	d.DisallowUnknownFields()
	if r.Method == http.MethodPost && op == "" {
		var in libraryRequest
		if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF || in.Sync == nil || in.Backup == nil {
			writeJSON(w, 400, map[string]string{"error": "请检查内容格式和授权范围"})
			return
		}
		if !m.checkReviewAccess(w, *in.Sync, *in.Backup) {
			return
		}
		// 版本和同步意图同事务提交，中途断开可以使用原编号重试，提交前不发布刷新事件。
		saved, err := localWrite(m.Store, func(s *Store) (domain.LibraryEvent, error) { return application.SaveLibrary(s, in.LibraryInput, now) })
		if err != nil {
			writeJSON(w, 409, map[string]string{"error": err.Error()})
			return
		}
		m.emitChanged()
		// 回传本人刚提交的不可变事件，供页面在异步目录刷新到达前切换版本或继续复述。
		// 返回值只取已通过授权与事务校验的当前操作，不附带其他用户的学习历史。
		writeJSON(w, 200, map[string]any{"id": saved.ID, "record": saved})
		return
	}
	cfg, err := m.Store.GetPracticeLocalSettings()
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法核对本机面试权限"})
		return
	}
	// 限量解析输入后再打开只读事务，避免慢速上传占用数据库连接。预检包禁止未知字段和拼接的多个对象。
	var source struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	}
	var pack domain.LibraryPackage
	var content domain.LibraryContent
	var download domain.LibraryDownload
	if r.Method == http.MethodPost {
		var dest any
		switch op {
		case "source":
			dest = &source
		case "export":
			dest = &content
		case "download":
			dest = &download
		case "preview":
			dest = &pack
		default:
			writeJSON(w, 400, map[string]string{"error": "未知内容库预览操作"})
			return
		}
		if d.Decode(dest) != nil || d.Decode(new(any)) != io.EOF {
			writeJSON(w, 400, map[string]string{"error": "文件过大或字段不符合格式"})
			return
		}
	} else if op != "" {
		writeJSON(w, 400, map[string]string{"error": "请从内容库选择预览操作"})
		return
	}
	tx, err := m.Store.wb.DB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "暂时无法读取内容库"})
		return
	}
	defer tx.Rollback()
	s := &Store{wb: m.Store.wb, tx: tx}
	b, err := s.DrillBoard()
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法确认当前训练状态"})
		return
	}
	if b.CheckTopicAccess(now) != nil {
		writeJSON(w, 409, map[string]string{"error": "考试中或训练记录不完整，内容库暂时关闭"})
		return
	}
	var result any
	switch op {
	case "source":
		result, err = s.librarySource(source.Kind, source.ID, b)
	case "export":
		err = content.Validate()
		if err == nil {
			result = content.ExportPreview()
		}
	case "download":
		// 在核对考试状态的同一只读快照内取回本人选中的版本。空编号不能退化成整库读取。
		if download.ID == "" {
			writeJSON(w, 400, map[string]string{"error": "请选择下载版本"})
			return
		}
		var rows []domain.LibraryEvent
		rows, err = s.LibraryRows(download.ID)
		if err == nil {
			result, err = download.Package(rows)
		}
	case "preview":
		err = pack.Check()
		if err == nil {
			result = pack.Content
		}
	default:
		var rows []domain.LibraryEvent
		rows, err = s.LibraryRows("")
		if rows == nil {
			rows = []domain.LibraryEvent{}
		}
		result = map[string]any{"scope": scope, "sync": cfg.InterviewSync, "backup": cfg.InterviewBackup, "records": rows}
	}
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	if tx.Commit() != nil {
		writeJSON(w, 500, map[string]string{"error": "内容库读取中断，请刷新"})
		return
	}
	writeJSON(w, 200, result)
}
