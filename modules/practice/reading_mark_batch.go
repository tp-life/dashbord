// 批量登记原件的入口。工作区校验、来源请求及超时控制均在取得 SQLite 写锁前完成。
package practice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
)

// handleMarkBatch 接收响应和批量登记请求，无返回值。失效时返回首个问题项，未完成全部检查前绝不写入。
// 同一工作区逐项检查，限制累计时间并避免并发占满原件所有者与宿主共享的连接池。
func (m *Module) handleMarkBatch(w http.ResponseWriter, r *http.Request) {
	if m.studyPrivateAccess(w, r) == "" {
		return
	}
	var cmd struct {
		Confirm bool                      `json:"confirm"`
		Items   []domain.MarkRegistration `json:"items"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	d.DisallowUnknownFields()
	if d.Decode(&cmd) != nil || d.Decode(new(any)) != io.EOF || !cmd.Confirm {
		writeJSON(w, 400, map[string]string{"error": "请逐项核对后确认登记"})
		return
	}
	rows, err := domain.MarkBatch(cmd.Items, m.now().Unix())
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	// fail 接收领域或存储错误，无返回值。仅公开领域校验提示，不暴露内部文件与数据。
	fail := func(err error) {
		var issue domain.ExchangeIssue
		if errors.As(err, &issue) {
			writeJSON(w, 409, map[string]string{"error": issue.Error()})
			return
		}
		writeJSON(w, 503, map[string]string{"error": "登记未完成，请按原选择重试"})
	}
	done, err := application.MarksRecorded(m.Store, rows)
	if err != nil {
		fail(err)
		return
	}
	if !done {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		for i, row := range rows {
			s := row.Value.Source
			result, err := m.requestMarks(ctx, s.Format, markQuery{Action: "inspect", Mark: s.Mark})
			if err != nil || result.Items[0].Stamp != s.Stamp {
				writeJSON(w, 409, map[string]string{"error": fmt.Sprintf("第 %d 项已改版、无法访问或授权失效，请移除后重新选择。本次未登记任何资料", i+1)})
				return
			}
		}
		if ctx.Err() != nil {
			fail(ctx.Err())
			return
		}
		// 回调接收事务仓储，返回实际写入数和错误。修订与 outbox 同时成功才刷新其他窗口。
		n, err := localWrite(m.Store, func(unit *Store) (int, error) { return application.RegisterMarks(unit, rows) })
		if err != nil {
			fail(err)
			return
		}
		if n > 0 {
			m.emitChanged()
		}
	}
	writeJSON(w, 200, map[string]int{"confirmed": len(rows)})
}
