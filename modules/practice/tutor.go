// 手动导师路由及本机服务调用流水。授权只在当前进程有效，业务表仅由原有目标或题目确认入口写入。
package practice

import (
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"io"
	"net/http"
	"time"
)

// CheckTutorFocus 接收用户本次选择 f 和可选目标号 goal，返回领域核对后的范围摘要或读取错误。
// 只读事务统一观察考试状态、停点与书目，防止并发更新拼出不存在的组合。返回时释放事务，模型请求不占数据库锁。
func (s *Store) CheckTutorFocus(f domain.TutorFocus, goal string) (string, error) {
	tx, err := s.wb.DB().Begin()
	if err != nil {
		return "", errors.New("无法核对专注资料")
	}
	defer tx.Rollback()
	unit := &Store{wb: s.wb, tx: tx}
	board, err := unit.DrillBoard()
	if err != nil {
		return "", errors.New("暂时无法核对考试状态")
	}
	events, err := unit.studyEvents(f.Session)
	if err != nil {
		return "", errors.New("暂时无法核对专注会话")
	}
	var rows []domain.MaterialRevision
	if f.Reading != nil {
		rows, err = unit.MaterialRevisions(f.Reading.Material)
		if err != nil {
			return "", errors.New("暂时无法核对资料版本")
		}
	}
	return f.Check(goal, time.Now(), board, events, rows)
}

// TutorGoal 接收指定目标标识，返回一致的目标投影或读取错误。单次查询包含完整修订链，不依赖外部业务表。
func (s *Store) TutorGoal(id string) (domain.Projection, error) {
	if uuid.Validate(id) != nil {
		return domain.Projection{}, errors.New("目标标识无效")
	}
	history, err := s.revisions(id)
	if err != nil {
		return domain.Projection{}, err
	}
	if len(history) == 0 {
		return domain.Projection{}, ErrNotFound
	}
	return projectGoal(history)
}

// BeginTutor 接收本机身份 owner 和服务调用 call。操作号与候选引用索引共同提交，网络期间不持锁。未发送的记录由查询排除。
func (s *Store) BeginTutor(owner string, call application.TutorCall) error {
	tx, err := s.wb.DB().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// 首条语句取得 SQLite 写锁。两个页面可同时预览，但后进入者只能读到前一笔已提交的预留。
	// 无需跨网络持锁，未知回执仍占用名额。写锁竞争或提交失败时不调用服务商。
	if _, err = tx.Exec("UPDATE practice_tutor_service SET service=service WHERE id=1"); err != nil {
		return err
	}
	unit := &Store{wb: s.wb, tx: tx}
	rule, err := unit.CurrentBudget()
	if err != nil {
		return application.BudgetRejected(err.Error())
	}
	day, month, err := unit.budgetMeters(time.Unix(call.Started, 0))
	if err != nil {
		return err
	}
	// 后台任务不可借用另一端额度。必须在预留的同一写事务内查询全部未结回执，避免并发任务在未知扣费后继续发出。
	if call.Background {
		var pending bool
		if err = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM practice_tutor_calls WHERE " + pendingReceipt + ")").Scan(&pending); err != nil {
			return err
		}
		if pending || rule.Mode != "limited" || !call.LocalMedia && call.Quote.Micros <= 0 {
			return application.BudgetRejected("请核对未结回执、共享预算和模型单价后再继续")
		}
	}
	if err = rule.Check(call.Quote, day, month); err != nil {
		return application.BudgetRejected(err.Error())
	}
	_, err = tx.Exec("INSERT INTO practice_tutor_calls(id,owner,purpose,provider,model,started,state,reserved) VALUES(?,?,?,?,?,?,?,?)", call.ID, owner, call.Purpose, call.Provider, call.Model, call.Started, call.State, call.Quote.Reserved)
	if err != nil {
		return err
	}
	for _, ref := range call.Memories {
		if _, err = tx.Exec("INSERT INTO practice_memory_uses(call_id,memory_id,version) VALUES(?,?,?)", call.ID, ref.ID, ref.Version); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// EndTutor 接收身份和结算情况，只能从未确认状态单向更新。单条条件写入不需额外事务，回执缺失或已处理返回错误。
func (s *Store) EndTutor(owner string, call application.TutorCall) error {
	result, err := s.db().Exec("UPDATE practice_tutor_calls SET state=?,duration=?,input_tokens=?,output_tokens=?,cost_micros=? WHERE owner=? AND id=? AND state='unknown'", call.State, call.Duration, call.Input, call.Output, call.Micros, owner, call.ID)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n != 1 {
		return errors.New("未能确认导师调用状态")
	}
	return nil
}

// 成功响应也可能缺少部分用量。筛选与条件写入复用同一判定，避免已显示待核对的调用无法解除预留。
const pendingReceipt = "(state IN ('unknown','discarded') OR (state IN ('done','invalid') AND (input_tokens=0 OR output_tokens=0)))"

// ResolveTutor 接收当前身份、调用标识与账单结果，返回更新错误。单条条件更新保留原中断状态，重复或冲突确认不会覆盖先前记录。
func (s *Store) ResolveTutor(owner, id string, charged bool) error {
	suffix := "_free"
	if charged {
		suffix = "_charged"
	}
	result, err := s.db().Exec("UPDATE practice_tutor_calls SET state=state||? WHERE owner=? AND id=? AND "+pendingReceipt, suffix, owner, id)
	if err != nil {
		return errors.New("无法保存本机核对记录，请刷新查看")
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.New("该调用不在待核对范围内，请刷新记录")
	}
	return nil
}

// tutorUsage 为本机流水汇总。缺少服务商用量的请求单列，不能将它解释为零成本。
type tutorUsage struct {
	Calls   int64 `json:"calls"`
	Input   int64 `json:"input"`
	Output  int64 `json:"output"`
	Missing int64 `json:"missing"`
}

// tutorTotals 接收身份与设备当前时间，返回设备本地日、月两组用量或读取错误。
// 同一条只读查询按日历划分，兼容夏令时，不持有写锁。已明确未发送的不计，未知回执仍单列。
func (s *Store) tutorTotals(owner string, now time.Time) (map[string]tutorUsage, error) {
	y, m, d := now.Date()
	start := time.Date(y, m, 1, 0, 0, 0, 0, now.Location())
	today := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
	var day, month tutorUsage
	err := s.db().QueryRow(`WITH ledger AS (
	 SELECT started>=? AS current_day,input_tokens AS i,output_tokens AS o,
	 (input_tokens=0 OR output_tokens=0) AS missing
	 FROM practice_tutor_calls WHERE owner=? AND started>=? AND started<=? AND state!='skipped'
	)
	SELECT count(*),coalesce(sum(i),0),coalesce(sum(o),0),coalesce(sum(missing),0),
	coalesce(sum(current_day),0),coalesce(sum(current_day*i),0),coalesce(sum(current_day*o),0),coalesce(sum(current_day*missing),0) FROM ledger`,
		today.Unix(), owner, start.Unix(), now.Unix()).Scan(&month.Calls, &month.Input, &month.Output, &month.Missing, &day.Calls, &day.Input, &day.Output, &day.Missing)
	if err != nil {
		return nil, err
	}
	return map[string]tutorUsage{"today": day, "month": month}, nil
}

// tutorCalls 接收本机身份、仅查待核对标志，返回最近二十项去正文的服务流水或读取错误。单个游标提供一致视图，重启后中断项保持未知。
func (s *Store) tutorCalls(owner string, pending bool) ([]application.TutorCall, error) {
	query := "SELECT id,purpose,provider,model,started,state,duration,input_tokens,output_tokens,reserved,cost_micros FROM practice_tutor_calls WHERE owner=?"
	if pending {
		query += " AND " + pendingReceipt
	}
	rows, err := s.db().Query(query+" ORDER BY started DESC,id DESC LIMIT 20", owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []application.TutorCall{}
	for rows.Next() {
		var c application.TutorCall
		if err = rows.Scan(&c.ID, &c.Purpose, &c.Provider, &c.Model, &c.Started, &c.State, &c.Duration, &c.Input, &c.Output, &c.Reserved, &c.Micros); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// handleMediaReceipt 接收响应器 w、请求 r 与宿主身份 owner（字符串），返回本人指定媒体调用的核对状态，无函数返回值。
// 恢复时调用可能已超出最近二十条流水。只读一条，不锁库、不读取正文；无记录不代表可自动重发。
func (m *Module) handleMediaReceipt(w http.ResponseWriter, r *http.Request, owner string) {
	id := r.URL.Query().Get("media_receipt")
	purpose := r.URL.Query().Get("purpose")
	if r.Header.Get("X-Practice-Scope") == "" || uuid.Validate(id) != nil || (purpose != "speech" && purpose != "caption_translation") {
		writeJSON(w, 400, map[string]string{"error": "请核对媒体操作号、用途与工作区"})
		return
	}
	if m.studyPrivateAccess(w, r) == "" {
		return
	}
	// 先看进行中状态再查流水。正在预留的请求即使还没有写入账本也要阻止重发。
	if m.tutorGate.Running(owner, id) {
		writeJSON(w, 200, map[string]string{"state": "running"})
		return
	}
	var state string
	var pending bool
	err := m.Store.db().QueryRow("SELECT state,"+pendingReceipt+" FROM practice_tutor_calls WHERE owner=? AND purpose=? AND id=?", owner, purpose, id).Scan(&state, &pending)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		state = "missing"
	case err != nil:
		writeJSON(w, 503, map[string]string{"error": "本机调用记录暂时不可用"})
		return
	case pending:
		state = "pending"
	default:
		state = "settled"
	}
	writeJSON(w, 200, map[string]string{"state": state})
}

// handleTutor 接收宿主授权后的 HTTP 写入器 w 和请求 r，无返回值。预览、确认与撤销分别校验，拒绝伪造身份、模型或额外字段。
func (m *Module) handleTutor(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner := ""
	if m.DraftOwner != nil {
		owner = m.DraftOwner(r)
	}
	if owner == "" {
		writeJSON(w, 403, map[string]string{"error": "未能确认当前身份，仍可使用手动学习"})
		return
	}
	// 目标编辑中的对话携带打开草稿时的工作区。切换身份后，旧页不得借新身份读取配置、
	// 预览草稿、发送或撤销。未绑定草稿的旧版普通辅导仍按原有身份和用途校验。
	if r.Header.Get("X-Practice-Scope") != "" && m.studyPrivateAccess(w, r) == "" {
		return
	}
	if r.Method == http.MethodGet && r.URL.Query().Has("media_receipt") {
		m.handleMediaReceipt(w, r, owner)
		return
	}
	if purpose := r.URL.Query().Get("media"); r.Method == http.MethodGet && purpose != "" {
		if m.studyPrivateAccess(w, r) == "" {
			return
		}
		rule, e := m.Store.CurrentBudget()
		var dest application.TutorRoute
		if e == nil {
			switch {
			case purpose == "speech" && m.Speech != nil:
				dest, e = m.Speech.Destination()
			case purpose == "caption_translation" && m.Tutor != nil:
				dest, e = m.Tutor.Destination()
			}
		}
		// 整轨授权必须展示实际执行的翻译模型，与按片预览、发送和回执校验绑定同一用途。
		if e == nil {
			dest, e = dest.ForInput(rule, domain.TutorInput{Purpose: purpose})
		}
		binding := dest.MediaBinding(owner, purpose, rule)
		if e != nil || binding == "" {
			writeJSON(w, 409, map[string]string{"error": "需启用共享预算并直连本机回环地址的非计费服务，或改为按段手动处理"})
			return
		}
		writeJSON(w, 200, map[string]any{"route": dest, "binding": binding})
		return
	}
	if r.URL.Query().Get("budget") == "1" {
		m.handleBudget(w, r)
		return
	}
	if r.Method == http.MethodGet {
		calls, err := m.Store.tutorCalls(owner, r.URL.Query().Get("pending") == "1")
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": "无法读取本机调用记录"})
			return
		}
		for i := range calls {
			calls[i].Running = m.tutorGate.Running(owner, calls[i].ID)
		}
		totals, err := m.Store.tutorTotals(owner, time.Now())
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": "无法汇总本机用量"})
			return
		}
		var route *application.TutorRoute
		if m.Tutor != nil {
			if dest, err := m.Tutor.Destination(); err == nil {
				route = &dest
			}
		}
		// 仅返回工作区标识用于后续授权，不公开离线加密密钥。无法取到标识时手填辅导仍可使用。
		scope := ""
		if a, e := m.accessFor(r); e == nil && a != nil {
			scope = a.Scope
		}
		writeJSON(w, 200, map[string]any{"scope": scope, "route": route, "calls": calls, "totals": totals})
		return
	}
	var cmd struct {
		Action  string             `json:"action"`
		ID      string             `json:"id"`
		Audio   []byte             `json:"audio,omitempty"`
		Input   *domain.TutorInput `json:"input"`
		Confirm bool               `json:"confirm"`
	}
	// 仅转写确认请求允许携带最多 120 秒的采样。先核对工作区再分配内存，不接受上传到普通辅导或预览的音频。
	audio := r.URL.Query().Get("speech") == "1"
	limit := int64(64 << 10)
	if audio {
		access, err := m.accessFor(r)
		if err != nil || access == nil || access.Scope == "" || access.Scope != r.Header.Get("X-Practice-Scope") {
			writeJSON(w, 403, map[string]string{"error": "请在原工作区确认转写"})
			return
		}
		limit += 120000 * 32 * 4 / 3
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if dec.Decode(&cmd) != nil || dec.Decode(new(any)) != io.EOF {
		writeJSON(w, 400, map[string]string{"error": "请核对导师请求格式"})
		return
	}
	// 报告追问、原件划线、专注提问、字幕翻译与按来源出题绑定当前工作区。重新登录后旧页面的预览和确认均不能借用新身份，普通导师入口沿用原身份规则。
	if cmd.Input != nil && (cmd.Input.Report != nil || len(cmd.Input.Compare) > 0 || cmd.Input.Job != nil || cmd.Input.Passage != nil || cmd.Input.Speech != nil || cmd.Input.Captions != nil || cmd.Input.Focus != nil || cmd.Input.Source != nil && (cmd.Input.Source.Kind == "reading" || cmd.Input.Source.Kind == "lab" || cmd.Input.Source.Independent())) {
		access, err := m.accessFor(r)
		if err != nil || access == nil || access.Scope == "" || access.Scope != r.Header.Get("X-Practice-Scope") {
			writeJSON(w, 403, map[string]string{"error": "请在原学习工作区核对导师请求"})
			return
		}
	}
	var result any
	var err error
	model := m.Tutor
	// 按次授权仅在带工作区校验的这一轮生效。其他请求继续使用只读本地资料的仓储能力。
	var repo application.TutorRepository = m.Store
	if cmd.Input != nil && cmd.Input.Passage != nil {
		repo = &passageRepository{Store: m.Store, module: m, ctx: r.Context()}
	}
	speech := cmd.Input != nil && cmd.Input.Speech != nil
	if audio != (speech && cmd.Action == "run") || len(cmd.Audio) > 0 && !audio {
		writeJSON(w, 400, map[string]string{"error": "音频仅用于已确认的转写请求"})
		return
	}
	if speech {
		model, err = application.BindSpeech(m.Speech, *cmd.Input, cmd.Audio, audio)
		if err != nil {
			writeJSON(w, 409, map[string]string{"error": err.Error()})
			return
		}
	}
	switch {
	case (cmd.Action == "charged" || cmd.Action == "free") && cmd.Input == nil && cmd.Confirm && uuid.Validate(cmd.ID) == nil:
		err = m.tutorGate.Reconcile(m.Store, owner, cmd.ID, cmd.Action == "charged")
		result = map[string]bool{"checked": err == nil}
	case cmd.Action == "stop" && cmd.Input == nil && uuid.Validate(cmd.ID) == nil:
		m.tutorGate.Stop(owner, cmd.ID)
		result = map[string]bool{"stopped": true}
	case cmd.Action == "preview" && cmd.ID == "" && cmd.Input != nil && !cmd.Confirm:
		result, err = m.tutorGate.Preview(repo, model, owner, uuid.NewString(), *cmd.Input)
	case cmd.Action == "run" && cmd.Input != nil && cmd.Confirm && uuid.Validate(cmd.ID) == nil:
		result, err = m.tutorGate.Run(r.Context(), repo, model, owner, cmd.ID, *cmd.Input, uuid.NewString)
	default:
		writeJSON(w, 400, map[string]string{"error": "请先核对预览并明确同意本次发送"})
		return
	}
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, result)
}
