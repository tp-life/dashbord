// 训练接口只接受意图。题目答案和依据在提交或显式揭晓后提供，索引不携带未公开答案。
package practice

import (
	"cmp"
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"
)

// drillReport 将当前分支、可关联目标和内置版本放进同一快照，避免进度与评价状态错配。
type drillReport struct {
	// 专题仅返回题号，首次确认开卷前不能在普通题库中浏览陌生题面。
	Patterns []domain.AlgorithmPool `json:"patterns"`
	Weekly   *domain.DrillSet       `json:"weekly,omitempty"`
	// 仅为已发布的资料变式解析定位，按题目版本号索引。书目状态随同步重算，不保存副本。
	ReadingRefs map[string]domain.ReadingReference `json:"reading_refs,omitempty"`
	// 导航预览只在明确请求某次作答时返回。用户确认前不写入会话或同步队列。
	Weak *domain.WeakFocus `json:"weak,omitempty"`
	// Access 只在浏览器请求本机副本保护时临时返回，禁止将其写入训练历史、同步载荷或备份。
	Access     *draftAccess            `json:"access,omitempty"`
	SpotPools  []domain.SpotPool       `json:"spot_pools"`
	Variations []domain.VariationGroup `json:"variations"`
	Weaknesses []domain.DrillWeakness  `json:"weaknesses"`
	domain.DrillBoard
	Starter []string          `json:"starter"`
	Targets []*masteryConcept `json:"targets"`
}

// drills 接收评估时刻 now，返回训练快照和查询错误。调用者开启只读事务，无须额外写锁。
func (s *Store) drills(now time.Time) (drillReport, error) {
	var out drillReport
	board, err := s.DrillBoard()
	if err != nil {
		return out, err
	}
	history, err := s.EvidenceHistory("")
	if err != nil {
		return out, err
	}
	board.ResolveReviews(history, now)
	board.PrepareFeedback()
	out.Weaknesses = board.Weaknesses()
	out.Variations = board.VariationGroups()
	// 只解析目录及反馈实际引用的书目，和本次训练使用同一只读快照。引用暂不可用时仍能作答。
	out.ReadingRefs = s.readingReferences(board)
	out.DrillBoard = board
	// 暂停中的考试仍可能有效，训练历史缺失时同样不提供专题演算入口。
	if board.CheckTopicAccess(now) == nil {
		out.Patterns = board.AlgorithmPools(now)
		week := board.AlgorithmWeek(now)
		out.Weekly = &week
	}
	out.Targets = []*masteryConcept{}
	targets, err := s.conceptTargets(nil)
	if err != nil {
		return out, err
	}
	for _, t := range targets {
		if t.Available {
			out.Targets = append(out.Targets, t)
		}
	}
	// 历史目标可能停用。只展示仍可关联的知识点，保留原来自由练习的场景，不擅自把失效关联改为自由练习。
	out.SpotPools = []domain.SpotPool{}
	for _, pool := range board.SpotPools() {
		if t := targets[pool.Concept]; pool.Concept == "" || t != nil && t.Available {
			out.SpotPools = append(out.SpotPools, pool)
		}
	}
	// 两个同名知识点按稳定标识排序，刷新时保持用户选择，无外部错误。
	slices.SortFunc(out.Targets, func(a, b *masteryConcept) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
	for _, e := range domain.ChannelQuestions() {
		out.Starter = append(out.Starter, e.ID)
		if _, ok := board.Events[e.ID]; !ok {
			q := *e.Exercise
			q.Hint, q.Key, q.Reason = "", "", ""
			out.Catalog = append(out.Catalog, domain.ExerciseVersion{ID: e.ID, Root: e.ID, Version: 1, Exercise: q})
		}
	}
	return out, nil
}

// handleDrills 接收 HTTP 写入器 w 和请求 r，返回空。错误按格式、版本冲突和存储故障区分，写成功才发送刷新事件。
func (m *Module) handleDrills(w http.ResponseWriter, r *http.Request) {
	now := m.now()
	// GET 先确认工作区，再开启读事务。首次生成设备密钥可能写入本机库，不得持有训练读事务等待写锁。
	// 旧客户端仍可只提交在线操作。新客户端的待交副本必须按原身份核对，连同号重放也不能跨账号匹配。
	w.Header().Set("Cache-Control", "no-store")
	scope := r.Header.Get("X-Practice-Scope")
	var access *draftAccess
	if scope != "" || r.Method == http.MethodGet && r.URL.Query().Get("protect") == "1" {
		var err error
		access, err = m.accessFor(r)
		if err != nil || scope != "" && (access == nil || access.Scope != scope) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "请回到原工作区核对训练身份"})
			return
		}
	}
	if r.Method == http.MethodPost {
		// 题包与作答共用训练权限，文件内容只能进入独立的批量校验流程。
		if r.URL.Query().Get("pack") == "1" {
			m.handleExercisePack(w, r)
			return
		}
		// 分组错因只作为本次开卷的核对条件，独立于持久化命令，兼容已有训练事件的回执和同步摘要。
		var cmd struct {
			domain.DrillCommand
			application.DrillChecks
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&cmd) != nil || dec.Decode(new(any)) != io.EOF || uuid.Validate(cmd.ID) != nil {
			writeJSON(w, 400, map[string]string{"error": "请检查训练标识与内容，得分和版本由服务端生成"})
			return
		}
		// 只拦截专题开卷，已确认试卷仍可补交、复习和导出，通用诊断不受影响。
		if cmd.Pattern != "" && m.disabled.reject(w, "algorithm") {
			return
		}
		// 路线、阅读、复盘和自选范围生成的题目必须在原身份下确认，避免工作区切换后发布私人草稿。
		if scope == "" && (cmd.Publication != nil || cmd.Variation != nil && (cmd.Variation.Reading != nil || cmd.Variation.Detached)) {
			writeJSON(w, 403, map[string]string{"error": "请在原学习工作区发布变式"})
			return
		}
		// 出题来源仅跟随本次确认请求，不进入训练事件。只允许携带不含选文的定位，避免把材料原文写入题库或离线队列。
		// 外部能力调用必须在写事务前完成，来源禁用、版本变化或超时均不允许继续发布。
		if p := cmd.Passage; p != nil {
			if err := cmd.CheckPassagePublication(cmd.DrillCommand); err != nil {
				writeJSON(w, 400, map[string]string{"error": err.Error()})
				return
			}
			repo := passageRepository{Store: m.Store, module: m, ctx: r.Context()}
			if _, err := repo.passage(*p); err != nil {
				writeJSON(w, 409, map[string]string{"error": err.Error()})
				return
			}
		}
		// 工作单元内串行校验父版本，防止另一个标签页在读取后覆盖当前进度。返回新事件或失败原因。
		saved, err := localWrite(m.Store, func(unit *Store) (domain.DrillEvent, error) {
			return application.SubmitDrillWithChecks(unit, cmd.DrillCommand, now, cmd.DrillChecks)
		})
		if err != nil {
			// 只把确定的规则冲突交给用户处理。事务提交失败可能尚未取得回执，必须允许原操作号安全重试。
			var conflict application.DrillConflict
			if errors.As(err, &conflict) {
				writeJSON(w, http.StatusConflict, map[string]string{"error": conflict.Error()})
			} else {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "训练记录暂时无法保存，请稍后重试"})
			}
			return
		}
		m.emitChanged()
		writeJSON(w, 200, map[string]string{"id": saved.ID})
		return
	}
	tx, err := m.Store.wb.DB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback()
	unit := &Store{wb: m.Store.wb, tx: tx}
	// 目标编辑器只需要诊断摘要。使用训练接口既有的身份核对和单次只读快照，避免加载全量作答、题目及导师上下文到草稿页面。
	if r.URL.Query().Get("starting_points") == "1" {
		board, readErr := unit.DrillBoard()
		if readErr == nil {
			readErr = tx.Commit()
		}
		if readErr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "诊断记录读取失败，请稍后重试"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"starting_points": board.StartingPoints(now)})
		return
	}
	report, err := unit.drills(now)
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if id := r.URL.Query().Get("weak"); id != "" {
		report.Weak = report.FocusWeakness(id)
	}
	if m.disabled["algorithm"] {
		report.Patterns, report.Weekly = nil, nil
	}
	// 考试、抽查与复测保留续作位置和辅助记录，不能经原始作答索引提前看到分数和答案。
	report.Attempts = report.FeedbackAttempts()
	report.Access = access
	writeJSON(w, 200, report)
}

// handleDrillDownload 接收响应流和带工作区、会话头、题数的只读请求，无返回值。
// 身份失效、范围失效与暂时不可用分别响应，任何失败均须保留原下载。只读取一次训练事件集，单条查询自带一致快照，无须额外事务。
func (m *Module) handleDrillDownload(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	scope := r.Header.Get("X-Practice-Scope")
	access, err := m.accessFor(r)
	if err != nil || scope == "" || access == nil || access.Scope != scope {
		writeJSON(w, 403, map[string]string{"error": "请回到原工作区核对下载身份"})
		return
	}
	head := r.URL.Query().Get("head")
	count, err := strconv.Atoi(r.URL.Query().Get("count"))
	if err != nil || uuid.Validate(head) != nil || count < 1 || count > 50 {
		writeJSON(w, 400, map[string]string{"error": "请核对当前训练与下载题数"})
		return
	}
	paper, err := application.DownloadDrill(m.Store, head, count)
	if err != nil {
		var conflict application.DrillConflict
		if errors.As(err, &conflict) {
			writeJSON(w, 409, map[string]string{"error": conflict.Error()})
		} else {
			writeJSON(w, 503, map[string]string{"error": "暂时无法读取原试卷，请稍后重试"})
		}
		return
	}
	writeJSON(w, 200, paper)
}
