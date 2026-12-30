// 掌握度查询和人工复核入口。浏览只重放事件，不保存随时间变化的结论。
package practice

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
)

// masteryReport 允许用户在已有的知识点下切换场景。新场景在首次提交前仅存在于页面中。
type masteryReport struct {
	Steps   []domain.MasteryStep `json:"steps"`
	Targets []*masteryConcept    `json:"targets"`
	Concept string               `json:"concept"`
	Scene   string               `json:"scene"`
	Result  domain.Mastery       `json:"result"`
	Sources []evidenceSource     `json:"sources"`
}

// mastery 接收知识点、场景及当前时刻，返回证据、候选训练记录和读库错误。调用者提供一致的只读事务。
// 单独查询场景目录，避免为一个知识点解码所有历史长文本。空目录由客户端引导至目标编辑器。
func (s *Store) mastery(concept, scene string, now time.Time) (masteryReport, error) {
	report := masteryReport{Targets: []*masteryConcept{}, Sources: []evidenceSource{}}
	rows, err := s.db().Query("SELECT DISTINCT concept,json_extract(body,'$.scene') FROM practice_evidence WHERE seq=1 ORDER BY 1,2")
	if err != nil {
		return report, err
	}
	defer rows.Close()
	var index []domain.Evidence
	for rows.Next() {
		var e domain.Evidence
		if err = rows.Scan(&e.Concept, &e.Scene); err != nil {
			return report, err
		}
		index = append(index, e)
	}
	if err = rows.Err(); err != nil {
		return report, err
	}
	targets, err := s.conceptTargets(index)
	if err != nil {
		return report, err
	}
	for _, t := range targets {
		if len(t.Scenes) == 0 {
			t.Scenes = []string{"通用"}
		}
		report.Targets = append(report.Targets, t)
	}
	// 比较两个知识点，返回可用性、名称、标识的排序结果。相同名称不会造成选择漂移，无错误。
	slices.SortFunc(report.Targets, func(a, b *masteryConcept) int {
		if a.Available != b.Available {
			if a.Available {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	if len(report.Targets) == 0 {
		return report, nil
	}
	if concept == "" {
		concept = report.Targets[0].ID
	}
	t := targets[concept]
	if t == nil {
		return report, errors.New("知识点不存在或尚未同步，请重新选择")
	}
	if scene == "" {
		scene = t.Scenes[0]
	}
	if !slices.Contains(t.Scenes, scene) {
		t.Scenes = append(t.Scenes, scene)
	}
	report.Concept, report.Scene = concept, scene
	history, err := s.EvidenceHistory(concept)
	if err != nil {
		return report, err
	}
	// 只重放一次训练。先用原始作答确定证据可用性，再解析当前知识点的复核和复测链，避免事后关联改变原始归属。
	board, err := s.DrillBoard()
	if err != nil {
		return report, err
	}
	facts, sources, err := s.trainingSources(true, &board)
	if err != nil {
		return report, err
	}
	report.Result = domain.EvaluateMastery(history, facts, scene, now)
	board.ResolveReviews(history, now)
	report.Result.AttachFeedback(board)
	report.Steps = report.Result.Steps()
	report.Sources = sources
	return report, nil
}

// handleMastery 接收 HTTP 响应写入器 w 与请求 r，无返回值。拒绝额外成绩字段和失效版本，出错保留原始记录。
func (m *Module) handleMastery(w http.ResponseWriter, r *http.Request) {
	// 复核和申诉随时可能改变判定，历史解释与原始学习内容都不能由浏览器缓存复用。
	w.Header().Set("Cache-Control", "private, no-store")
	now := m.now()
	if r.Method == http.MethodPost {
		var e domain.Evidence
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&e) != nil || dec.Decode(new(any)) != io.EOF || uuid.Validate(e.ID) != nil || uuid.Validate(e.Root) != nil || e.At != 0 || e.Seq != 0 {
			writeJSON(w, 400, map[string]string{"error": "请检查操作号和提交内容，时间与版本由服务端生成"})
			return
		}
		// 在本地写事务内核对预期分支和来源，返回确认记录或冲突错误。提交后通知所有学习页面重读。
		saved, err := localWrite(m.Store, func(unit *Store) (domain.Evidence, error) { return application.SubmitEvidence(unit, e, now) })
		if err != nil {
			writeJSON(w, 409, map[string]string{"error": err.Error()})
			return
		}
		m.emitChanged()
		writeJSON(w, 200, saved)
		return
	}
	scene := strings.TrimSpace(r.URL.Query().Get("scene"))
	if utf8.RuneCountInString(scene) > 80 {
		writeJSON(w, 400, map[string]string{"error": "场景名称最多 80 个字符"})
		return
	}
	tx, err := m.Store.wb.DB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback()
	unit := &Store{wb: m.Store.wb, tx: tx}
	report, err := unit.mastery(r.URL.Query().Get("concept"), scene, now)
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if err = tx.Commit(); err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, report)
}

// attention 接收评估时刻、证据历史和同事务训练投影，返回至多三项建议或读取错误。
// 只对正在进行的目标分组，避免同一知识点在不同场景的结果互相覆盖。调用方持有事务，无需额外加锁。
func (s *Store) attention(now time.Time, events []domain.Evidence, board *domain.DrillBoard) ([]domain.AdviceTip, error) {
	out := []domain.AdviceTip{}
	if len(events) == 0 {
		return out, nil
	}
	targets, err := s.conceptTargets(nil)
	if err != nil {
		return nil, err
	}
	// 共享讲解在原始场景只提醒一次，进入其他场景仍可查看其证据。按场景直接分组避免重复回放所有长文本。
	grouped := map[[2]string][]domain.Evidence{}
	for _, e := range events {
		if t := targets[e.Concept]; t == nil || !t.active {
			continue
		}
		key := [2]string{e.Concept, e.Scene}
		grouped[key] = append(grouped[key], e)
	}
	if len(grouped) == 0 {
		return out, nil
	}
	facts, _, err := s.trainingSources(false, board)
	if err != nil {
		return nil, err
	}
	for key, group := range grouped {
		id, scene := key[0], key[1]
		m := domain.EvaluateMastery(group, facts, scene, now)
		if next := m.Attention(); next.Priority != 0 {
			tip := domain.EvidenceTip(next, id, targets[id].Name, scene)
			out = append(out, tip)
		}
	}
	// 两条建议先比较处理顺序，再比较发生时间及稳定标识，返回排序符号，跨端到达顺序不影响前三项。
	slices.SortFunc(out, func(a, b domain.AdviceTip) int {
		return cmp.Or(cmp.Compare(a.Priority, b.Priority), cmp.Compare(b.At, a.At), cmp.Compare(a.Concept, b.Concept), cmp.Compare(a.Scene, b.Scene))
	})
	return out[:min(len(out), 3)], nil
}

// handleMasteryAttention 接收响应写入器 w 和请求 r，无返回值。建议失败仅影响本区块，避免阻止今日计划加载。
func (m *Module) handleMasteryAttention(w http.ResponseWriter, r *http.Request) {
	// 兼容旧首页仍须检查考试、休假、专注和主动程度，不消耗打断次数。
	out, err := m.advice(r.Context(), "mastery", "")
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "读取掌握度建议失败"})
		return
	}
	writeJSON(w, 200, out.Tips)
}
