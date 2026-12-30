// 题包导入适配器只解析用户提供的 JSON 文本。拒绝其他字段、附件、外部路径和多份拼接清单，不加载文件中的任何资源。
package practice

import (
	"dashbord/modules/practice/application"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// handleExercisePack 接收响应 w 和已校验身份的请求 r，无返回值。预览不申请写事务，正式确认失败时不发送刷新事件。
func (m *Module) handleExercisePack(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Document string                   `json:"document"`
		Choices  []application.PackChoice `json:"choices,omitempty"`
	}
	// 文件上限为一兆字节。外层 JSON 会转义反斜线和引号，使用稍大的传输上限，解包后再按原文件大小限制。
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 3<<20))
	d.DisallowUnknownFields()
	if d.Decode(&body) != nil || d.Decode(new(any)) != io.EOF || len(body.Document) > 1<<20 || len(body.Choices) > 50 {
		writeJSON(w, 400, map[string]string{"error": "请检查题包大小和选择范围"})
		return
	}
	req := application.PackRequest{Choices: body.Choices}
	pack := json.NewDecoder(strings.NewReader(strings.TrimPrefix(body.Document, "\ufeff")))
	pack.DisallowUnknownFields()
	if pack.Decode(&req.Pack) != nil || pack.Decode(new(any)) != io.EOF {
		writeJSON(w, 400, map[string]string{"error": "题包格式不正确，请检查 JSON、字段名和选项类型，不支持附件或历史记录"})
		return
	}
	var result application.PackResult
	var err error
	if len(body.Choices) == 0 {
		// 预览只读一次完整事件流，确认时重新取得一致快照，应对其他标签页或设备在此期间修订题库。
		result, err = application.ImportExercises(m.Store, req)
	} else {
		// 写入回调接收事务仓储 unit，返回所有新增版本或错误。同步意图与题目一起提交，避免半包可见。
		result, err = localWrite(m.Store, func(unit *Store) (application.PackResult, error) { return application.ImportExercises(unit, req) })
	}
	if err != nil {
		var conflict application.DrillConflict
		var failed *application.PackWriteError
		// 题目追加失败时事务已经回滚，可以明确报告行号。最终提交未取得回执时则只能建议重新预览。
		if errors.As(err, &failed) {
			writeJSON(w, 503, map[string]string{"error": failed.Error()})
		} else if errors.As(err, &conflict) {
			writeJSON(w, 409, map[string]string{"error": conflict.Error()})
		} else {
			writeJSON(w, 503, map[string]string{"error": "题包处理失败，请重新预览后重试。相同内容不会重复写入"})
		}
		return
	}
	if len(result.Added) > 0 {
		m.emitChanged()
	}
	writeJSON(w, 200, result)
}
