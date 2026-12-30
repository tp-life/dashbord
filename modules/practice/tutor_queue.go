// 本机导师队列只保存元数据。工作区重新登录、服务重启或撤销后只能核账，不从历史检查点恢复发送权。
package practice

import (
	"dashbord/modules/practice/domain"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
)

// tutorJob 是单次授权的检查点，回执与预留复用同一操作号。优先级只影响尚未领取的工作。
type tutorJob struct {
	ID       string `json:"id"`
	Purpose  string `json:"purpose"`
	Expires  int64  `json:"expires"`
	Micros   int64  `json:"micros"`
	State    string `json:"state"`
	Priority bool   `json:"priority"`
	Receipt  string `json:"receipt"`
}

// tutorJobs 接收身份 owner（string），返回本机最近记录或读取错误。一次查询取一致快照，无需写锁。
// 进程重启后许可已销毁，以账单为准显示待核对，不把中断任务伪装成等待重发。
func (m *Module) tutorJobs(owner string) ([]tutorJob, error) {
	rows, err := m.Store.db().Query(`SELECT q.id,q.purpose,q.expires,q.micros,q.state,q.priority,coalesce(c.state,'')
 FROM practice_tutor_queue q LEFT JOIN practice_tutor_calls c ON c.id=q.id AND c.owner=q.owner
 WHERE q.owner=? ORDER BY q.expires DESC,q.rowid DESC LIMIT 128`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	jobs := []tutorJob{}
	for rows.Next() {
		var j tutorJob
		if err = rows.Scan(&j.ID, &j.Purpose, &j.Expires, &j.Micros, &j.State, &j.Priority, &j.Receipt); err != nil {
			return nil, err
		}
		if j.State != "cancelled" && j.State != "review" && !m.tutorGate.HasQueued(owner, j.ID) {
			j.State = "expired"
		}
		jobs = append(jobs, j)
	}
	return jobs, rows.Err()
}

// controlTutor 接收身份、操作号、动作（string）与可选已确认的输入，返回并发冲突、权限或存储错误。
// 条件写使领取、暂停与取消互斥。已交给模型的操作只能取消，不以暂停名义重新发行票据。
func (m *Module) controlTutor(owner, id, action string, in *domain.TutorInput) error {
	db := m.Store.db()
	conflict := errors.New("操作未生效，请刷新任务状态并核对账单")
	if action == "add" && in != nil {
		micros, expires, err := m.tutorGate.QueueTutor(m.Store, m.Tutor, owner, id, *in)
		if err != nil {
			return err
		}
		_, err = db.Exec("INSERT INTO practice_tutor_queue(id,owner,purpose,expires,micros,state) VALUES(?,?,?,?,?,'queued')", id, owner, in.Purpose, expires, micros)
		if err != nil {
			m.tutorGate.Stop(owner, id)
			return conflict
		}
	} else {
		query := map[string]string{
			"pause":    "UPDATE practice_tutor_queue SET state='paused' WHERE owner=? AND id=? AND state='queued'",
			"resume":   "UPDATE practice_tutor_queue SET state='queued' WHERE owner=? AND id=? AND state='paused'",
			"priority": "UPDATE practice_tutor_queue SET priority=1-priority WHERE owner=? AND id=? AND state IN ('queued','paused')",
			"cancel":   "UPDATE practice_tutor_queue SET state='cancelled' WHERE owner=? AND id=? AND state!='cancelled'",
		}[action]
		if query == "" || in != nil || action != "cancel" && !m.tutorGate.HasQueued(owner, id) {
			return conflict
		}
		result, err := db.Exec(query, owner, id)
		if err != nil {
			return conflict
		}
		n, err := result.RowsAffected()
		if err != nil || n != 1 {
			return conflict
		}
		if action == "cancel" {
			m.tutorGate.Stop(owner, id)
		}
	}
	// 合并唤醒信号，避免高频调优在模型运行期间积压协程。
	select {
	case m.tutorWake <- struct{}{}:
	default:
	}
	return nil
}

// handleTutorQueue 接收响应写入器及 HTTP 请求，无返回值。列表不含结果，只有原身份和工作区显式领取才回送草稿。
func (m *Module) handleTutorQueue(w http.ResponseWriter, r *http.Request) {
	if m.studyPrivateAccess(w, r) == "" {
		return
	}
	if m.DraftOwner == nil {
		writeJSON(w, 403, map[string]string{"error": "无法确认身份"})
		return
	}
	owner := m.DraftOwner(r)
	if owner == "" {
		writeJSON(w, 403, map[string]string{"error": "请先确认当前身份"})
		return
	}
	if r.Method == http.MethodGet {
		jobs, err := m.tutorJobs(owner)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": "暂时无法核对任务"})
			return
		}
		writeJSON(w, 200, jobs)
		return
	}
	var cmd struct {
		ID      string             `json:"id"`
		Action  string             `json:"action"`
		Confirm bool               `json:"confirm"`
		Input   *domain.TutorInput `json:"input"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	d.DisallowUnknownFields()
	if d.Decode(&cmd) != nil || d.Decode(new(any)) != io.EOF || !markID(cmd.ID) || cmd.Confirm != (cmd.Action == "add") {
		writeJSON(w, 400, map[string]string{"error": "请逐次核对后台任务"})
		return
	}
	if cmd.Action == "result" {
		result, err := m.tutorGate.QueuedResult(m.Store, m.Tutor, owner, cmd.ID)
		if err != nil {
			writeJSON(w, 409, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, result)
		return
	}
	if err := m.controlTutor(owner, cmd.ID, cmd.Action, cmd.Input); err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// runTutorQueue 接收宿主开关 enabled（func() bool），循环至模块关闭，无返回值。只调度已确认的请求。
// 单一工作协程按优先级和到期时间领取，数据库异常退回定时唤醒。领取成功后不因网络异常自动重发。
func (m *Module) runTutorQueue(enabled func() bool) {
	timer := time.NewTicker(30 * time.Second)
	defer timer.Stop()
	db := m.Store.db()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-timer.C:
		case <-m.tutorWake:
		}
		if !enabled() {
			continue
		}
		// 清理一月前的设备进度不影响费用账单。独立删除无需长期事务，与近期控制操作范围互斥。
		now := time.Now().Unix()
		_, _ = db.Exec("DELETE FROM practice_tutor_queue WHERE expires<?", now-30*86400)
		for m.ctx.Err() == nil && enabled() {
			var id, owner string
			err := db.QueryRow("SELECT id,owner FROM practice_tutor_queue WHERE state='queued' AND expires>? ORDER BY priority DESC,expires,rowid LIMIT 1", time.Now().Unix()).Scan(&id, &owner)
			if err != nil {
				break
			}
			// 条件领取在网络操作之前提交。下一轮仅查询 queued，重启后不得把 running 复位。
			res, err := db.Exec("UPDATE practice_tutor_queue SET state='running' WHERE id=? AND state='queued'", id)
			if err != nil {
				break
			}
			if n, e := res.RowsAffected(); e != nil || n != 1 {
				break
			}
			state := "review"
			if enabled() && m.tutorGate.HasQueued(owner, id) {
				if err = m.tutorGate.RunQueued(m.ctx, m.Store, m.Tutor, owner, id, uuid.NewString); err == nil {
					state = "ready"
				} else if m.tutorGate.HasQueued(owner, id) {
					state = "paused"
				}
			}
			// 取消优先，迟到的回执只能影响账单。写入失败也保留 running 以便核对，禁止无条件重领。
			if _, err = db.Exec("UPDATE practice_tutor_queue SET state=? WHERE id=? AND state='running'", state, id); err != nil {
				break
			}
		}
	}
}
