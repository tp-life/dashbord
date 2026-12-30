// 资料分章任务绑定本机面板身份。所有控制与后台检查点在同一张本机表串行提交，正文不进入同步、日志或通知。
package practice

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
)

// ChapterHistory 接收执行者、资料号和秒级时刻，返回未过期的同来源任务或查询错误。单次查询复用调用者的事务快照。
func (s *Store) ChapterHistory(owner, material string, now int64) ([]domain.ChapterJob, error) {
	return reportRows[domain.ChapterJob](s, "SELECT body FROM practice_chapter_jobs WHERE owner=? AND material=? AND expires>? ORDER BY rowid", owner, material, now)
}

// chapterList 接收身份、可选任务号和秒级时刻，返回不含分片的目录或一份完整详情。过期或无权的单条请求返回统一错误，禁止跨身份探测。
func (s *Store) chapterList(owner, id string, now int64) ([]domain.ChapterJob, error) {
	if id == "" {
		return reportRows[domain.ChapterJob](s, `SELECT json_remove(body,'$.parts') FROM practice_chapter_jobs WHERE owner=? AND expires>? AND material<>'' ORDER BY rowid DESC`, owner, now)
	}
	rows, err := reportRows[domain.ChapterJob](s, "SELECT body FROM practice_chapter_jobs WHERE owner=? AND id=? AND expires>? AND material<>''", owner, id, now)
	if err == nil && len(rows) != 1 {
		err = domain.ChapterIssue("任务已清理、过期或不可用")
	}
	return rows, err
}

// chapterWrite 接收生命周期、身份与动作、当前时间和是否来自内部调度的标志，返回生成的计划或执行错误。
// 先申请 SQLite 写锁，再读取控制版本和资料投影。计算不访问外部服务，一次只允许推进一章，暂停或清理后不能再写回旧检查点。
func (s *Store) chapterWrite(ctx context.Context, owner string, c application.ChapterCommand, now int64, worker bool) (domain.ChapterJob, error) {
	var j domain.ChapterJob
	preview := c.Action == "preview" && !worker
	tx, err := s.wb.DB().BeginTx(ctx, &sql.TxOptions{ReadOnly: preview})
	if err != nil {
		return j, err
	}
	defer tx.Rollback()
	u := &Store{wb: s.wb, tx: tx}
	if preview {
		return application.PrepareChapters(u, owner, c, now)
	}
	if _, err = tx.Exec("DELETE FROM practice_chapter_jobs WHERE expires<=?", now); err != nil {
		return j, err
	}
	if c.Action == "start" && !worker {
		j, err = application.PrepareChapters(u, owner, c, now)
		if err != nil {
			return j, err
		}
		old, err := reportRows[domain.ChapterJob](u, "SELECT body FROM practice_chapter_jobs WHERE id=? AND owner=?", c.ID, owner)
		if err != nil {
			return j, err
		}
		if len(old) > 0 {
			if old[0].State == "cancelled" {
				return j, domain.ChapterIssue("这次拆解已取消，请重新选择后发起新任务")
			}
			if !old[0].SameRequest(j) {
				return j, domain.ChapterIssue("任务号已用于其他拆解范围")
			}
			return old[0], nil
		}
		var count int
		if err = tx.QueryRow("SELECT count(*) FROM practice_chapter_jobs WHERE owner=? AND material<>''", owner).Scan(&count); err != nil {
			return j, err
		}
		if count >= 12 {
			return j, domain.ChapterIssue("本机已保留 12 个任务，请清理不再使用的任务")
		}
		body, err := json.Marshal(j)
		if err != nil {
			return j, err
		}
		if _, err = tx.Exec("INSERT INTO practice_chapter_jobs(id,owner,material,expires,body) VALUES(?,?,?,?,?)", j.ID, owner, j.Material, j.Expires, string(body)); err != nil {
			return j, err
		}
		return j, tx.Commit()
	}
	rows, err := u.chapterList(owner, c.ID, now)
	if err != nil || len(rows) != 1 {
		return j, domain.ChapterIssue("任务已清理、过期或不可用")
	}
	j = rows[0]
	if c.Action == "clear" && !worker {
		// 清理只销毁当前执行者的临时原文与处理结果，已保存的卡片和目标不参与删除。
		if j.Control != c.Control {
			return j, domain.ChapterIssue("请刷新任务后重新核对")
		}
		// 保留不含资料号、章节和结果的取消回执至原到期日，迟到的同号创建请求不能重新获得已撤销的执行许可。
		if _, err = tx.Exec(`UPDATE practice_chapter_jobs SET material='',body='{"state":"cancelled"}' WHERE owner=? AND id=?`, owner, j.ID); err != nil {
			return j, err
		}
		return domain.ChapterJob{}, tx.Commit()
	}
	if worker && (j.Control != c.Control || j.Done != c.Index || j.State != "queued" && j.State != "running") {
		return j, nil
	}
	m, err := application.ChapterSource(u, j.Material)
	if err != nil {
		return j, err
	}
	if worker {
		err = j.Advance(m)
	} else {
		err = j.Change(c.Action, c.Control, c.Index, m)
	}
	if err != nil {
		return j, err
	}
	body, err := json.Marshal(j)
	if err != nil {
		return j, err
	}
	if _, err = tx.Exec("UPDATE practice_chapter_jobs SET body=? WHERE id=? AND owner=?", string(body), j.ID, owner); err != nil {
		return j, err
	}
	return j, tx.Commit()
}

// advanceChapter 接收模块上下文及当前秒数，返回是否还有可能运行的任务和存储错误。优先级相同时从最早的任务开始。
// 错误只标记未改变的分段；用户已暂停或已取消时禁止旧失败覆盖新控制。确认前不创建正式学习记录，不广播正文。
func (s *Store) advanceChapter(ctx context.Context, now int64) (bool, error) {
	var owner string
	var done int
	var c application.ChapterCommand
	err := s.db().QueryRow(`SELECT owner,id,json_extract(body,'$.control'),json_extract(body,'$.done') FROM practice_chapter_jobs
 WHERE expires>? AND json_extract(body,'$.state') IN ('queued','running') ORDER BY json_extract(body,'$.priority') DESC,rowid LIMIT 1`, now).Scan(&owner, &c.ID, &c.Control, &done)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	// 多进程同时观察到同一队首时，将原进度带入事务核对，过期领取不能替另一个进程提前运行下一章。
	c.Index = done
	if _, err = s.chapterWrite(ctx, owner, c, now, true); err != nil && ctx.Err() == nil {
		_, err = s.db().Exec(`UPDATE practice_chapter_jobs SET body=json_set(body,'$.state','failed','$.reason','本章尚未完成，请核对本机存储后重试')
 WHERE owner=? AND id=? AND json_extract(body,'$.control')=? AND json_extract(body,'$.done')=? AND json_extract(body,'$.state') IN ('queued','running')`, owner, c.ID, c.Control, done)
	}
	return true, err
}

// runChapters 接收宿主功能开关，无返回值。重启读取最近一次已提交检查点，关闭停止领取，失败后降频，避免忙等阻塞其他学习操作。
func (m *Module) runChapters(enabled func() bool) {
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	var clean int64
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-m.chapterWake:
		case <-timer.C:
		}
		now := time.Now().Unix()
		delay := 30 * time.Second
		// 每小时物理清理一次，读取和领取始终按准确期限过滤。过期许可即使模块暂时关闭也不再可用。
		if now >= clean {
			if _, err := m.Store.db().Exec("DELETE FROM practice_chapter_jobs WHERE expires<=?", now); err == nil {
				clean = now + 3600
			}
		}
		if enabled() && m.ctx.Err() == nil {
			if worked, err := m.Store.advanceChapter(m.ctx, now); worked && err == nil {
				delay = 350 * time.Millisecond
			}
		}
		timer.Reset(delay)
	}
}

// handleChapters 接收响应流及请求，无返回值。不接受来自客户端的执行者身份或计算结果。预览只返回目录，不回显原文，失败由页面保留输入。
func (m *Module) handleChapters(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner := ""
	if m.DraftOwner != nil {
		owner = m.DraftOwner(r)
	}
	if owner == "" {
		writeJSON(w, 403, map[string]string{"error": "请确认当前工作台身份"})
		return
	}
	now := time.Now().Unix()
	if r.Method == http.MethodGet {
		rows, err := m.Store.chapterList(owner, r.URL.Query().Get("id"), now)
		if err != nil {
			writeJSON(w, 409, map[string]string{"error": "任务已清理或暂不可用，请刷新"})
			return
		}
		writeJSON(w, 200, map[string]any{"jobs": rows})
		return
	}
	var cmd application.ChapterCommand
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
	dec.DisallowUnknownFields()
	if dec.Decode(&cmd) != nil || dec.Decode(new(any)) != io.EOF || cmd.Action != "preview" && (!cmd.Confirm || uuid.Validate(cmd.ID) != nil) {
		writeJSON(w, 400, map[string]string{"error": "请确认范围和任务操作"})
		return
	}
	j, err := m.Store.chapterWrite(r.Context(), owner, cmd, now, false)
	if err != nil {
		message := "操作未完成，请刷新后核对"
		var issue domain.ChapterIssue
		if errors.As(err, &issue) {
			message = err.Error()
		}
		writeJSON(w, 409, map[string]string{"error": message})
		return
	}
	if cmd.Action == "preview" {
		for i := range j.Parts {
			j.Parts[i].Text = ""
			j.Parts[i].Result = nil
		}
	} else {
		j.Parts = nil
		// 多个控制命令可共用一次唤醒。永不阻塞面板，持久化队列才是当前状态的依据。
		select {
		case m.chapterWake <- struct{}{}:
		default:
		}
	}
	writeJSON(w, 200, j)
}
