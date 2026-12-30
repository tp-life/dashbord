// 证据仓储只操作学习模块自己的表。原记录、复核、申诉和撤回以独立操作同步，掌握度可从事实重建。
package practice

import (
	"dashbord/modules/practice/domain"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// FindEvidence 接收稳定操作号 id，返回单条证据或空。数据库错误和损坏的正文显式上报，单行查询无需写锁。
func (s *Store) FindEvidence(id string) (*domain.Evidence, error) {
	var body string
	err := s.db().QueryRow("SELECT body FROM practice_evidence WHERE id=?", id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var e domain.Evidence
	if err = json.Unmarshal([]byte(body), &e); err != nil {
		return nil, err
	}
	return &e, nil
}

// EvidenceHistory 接收知识点编号 concept，返回稳定顺序的历史及查询、解码错误。空值仅用于全量导出或场景索引。
func (s *Store) EvidenceHistory(concept string) ([]domain.Evidence, error) {
	q := "SELECT body FROM practice_evidence"
	var args []any
	if concept != "" {
		q += " WHERE concept=?"
		args = append(args, concept)
	}
	rows, err := s.db().Query(q+" ORDER BY concept,seq,id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.Evidence{}
	for rows.Next() {
		var raw string
		var e domain.Evidence
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(raw), &e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// insertEvidence 接收独立记录 e，返回格式、大小或唯一约束错误。调用方持有事务，远端与本地共用此写入步骤。
func (s *Store) insertEvidence(e domain.Evidence) error {
	if uuid.Validate(e.ID) != nil || uuid.Validate(e.Root) != nil {
		return errors.New("证据操作标识不正确")
	}
	if err := e.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if len(raw) > syncer.MaxEntityPayloadBytes {
		return errors.New("证据记录过大")
	}
	_, err = s.db().Exec("INSERT INTO practice_evidence(id,concept,seq,body) VALUES(?,?,?,?)", e.ID, e.Concept, e.Seq, string(raw))
	return err
}

// AppendEvidence 接收已核对版本的本地记录 e，返回写入错误。出站登记失败由工作单元负责整体回滚。
func (s *Store) AppendEvidence(e domain.Evidence) error {
	if s.tx == nil {
		return errors.New("缺少能力评估事务")
	}
	if err := s.insertEvidence(e); err != nil {
		return err
	}
	s.recordSyncChange("evidence", e.ID, false)
	return s.intentErr
}

// applyEvidence 接收远端不可变记录 rec，返回合入结果或摘要、身份和写入错误。允许乱序，不发出新的出站意图。
func (s *Store) applyEvidence(rec syncer.ChangeRecord) (syncer.ApplyResult, error) {
	var zero syncer.ApplyResult
	var e domain.Evidence
	if rec.Deleted || json.Unmarshal(rec.Payload, &e) != nil || e.ID != rec.EntityID {
		return zero, errors.New("证据必须按操作号追加，撤回请发布关联记录")
	}
	h, err := syncer.CanonicalHash(e)
	if err != nil || h != rec.Hash {
		return zero, errors.New("不支持的证据内容，请核对客户端版本")
	}
	old, err := s.FindEvidence(e.ID)
	if err != nil {
		return zero, err
	}
	if old != nil {
		if makeRec("evidence", old.ID, old).Hash != h {
			return zero, errors.New("同号证据包含不同内容")
		}
	} else if err = s.insertEvidence(e); err != nil {
		return zero, err
	}
	return syncer.ApplyResult{Applied: true, NewHash: h, NewHLC: rec.HLC, NotifyChange: old == nil}, nil
}

// masteryConcept 是路线与历史共同生成的知识点索引。移除路线后仍可查看旧证据，但不能继续添加新的关联。
type masteryConcept struct {
	active    bool
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Scenes    []string `json:"scenes"`
	Available bool     `json:"available"`
}

// conceptTargets 接收已知证据 history，返回可选场景及查询错误。只读取本模块目标修订，按稳定编号关联，不按同名合并。
func (s *Store) conceptTargets(history []domain.Evidence) (map[string]*masteryConcept, error) {
	revisions, err := s.revisions("")
	if err != nil {
		return nil, err
	}
	targets := map[string]*masteryConcept{}
	groups := map[string][]domain.Revision{}
	// add 接收知识点标识、名称和使用场景，按首次出现顺序去重并返回索引项，名称缺失时保留历史标识，无错误。
	add := func(id, name, scene string) *masteryConcept {
		t := targets[id]
		if t == nil {
			t = &masteryConcept{ID: id, Name: name, Scenes: []string{}}
			targets[id] = t
		}
		if scene != "" && !slices.Contains(t.Scenes, scene) {
			t.Scenes = append(t.Scenes, scene)
		}
		return t
	}
	var ids []string
	for _, r := range revisions {
		if len(groups[r.GoalID]) == 0 {
			ids = append(ids, r.GoalID)
		}
		groups[r.GoalID] = append(groups[r.GoalID], r)
	}
	for _, id := range ids {
		p := domain.Replay(groups[id])
		if p.ID == "" || p.Goal.Status == "trashed" {
			continue
		}
		for _, n := range p.Goal.Nodes {
			if n.ConceptID != "" {
				t := add(n.ConceptID, n.Concept, truncateRunes(strings.TrimSpace(p.Goal.Subject), 80))
				t.Available = true
				t.active = t.active || p.Goal.Status == "active"
			}
		}
	}
	for _, e := range history {
		add(e.Concept, "已移除的知识点 · "+truncateRunes(e.Concept, 12), e.Scene)
	}
	return targets, nil
}

// CanRecord 接收知识点编号 id，返回目标是否仍引用该知识点或查询错误。与证据创建共用事务，避免并发删改。
func (s *Store) CanRecord(id string) (bool, error) {
	targets, err := s.conceptTargets(nil)
	return targets[id] != nil && targets[id].Available, err
}

// evidenceSource 为显式选择提供简短定位，不把原始代码、卡面或面试正文复制进证据。
type evidenceSource struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	Title       string `json:"title"`
	At          int64  `json:"at"`
	Grade       string `json:"grade"`
	Independent bool   `json:"independent"`
	First       bool   `json:"first"`
}

// Training 无参数，返回原始作答和卡片评分索引或查询错误。调用方持有事务，避免两次查询读到不同的撤回状态。
func (s *Store) Training() (domain.TrainingFacts, error) {
	facts, _, err := s.trainingSources(false, nil)
	return facts, err
}

// attemptFacts 接收是否排除面试模式的标记 excludeInterview，按倒序读取算法作答的最小评估字段，返回事实集合或查询、解码错误。
// 错题与掌握度共用此读取，调用方持有同一快照的只读事务，无需写锁。避免为分组加载代码和个人笔记。
func (s *Store) attemptFacts(excludeInterview bool) ([]domain.AttemptFact, error) {
	attempts := []domain.AttemptFact{}
	query := "SELECT id,slug,finished_at,grade,hints_used,used_answer,assessment,mode FROM practice_attempts WHERE deleted=0"
	// 跨题补弱只处理普通算法作答，和历史整理入口保持相同范围。旧单题列表及已有关联的重放仍保留兼容行为。
	if excludeInterview {
		query += " AND mode!='interview'"
	}
	rows, err := s.db().Query(query + " ORDER BY finished_at DESC,id DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var f domain.AttemptFact
		var at time.Time
		var raw, mode string
		if err = rows.Scan(&f.ID, &f.Slug, &at, &f.Grade, &f.Hints, &f.Answer, &raw, &mode); err != nil {
			return nil, err
		}
		f.At = at.Unix()
		if raw != "" {
			if err = json.Unmarshal([]byte(raw), &f.Assessment); err != nil {
				return nil, err
			}
		}
		// 仅显式的独立复测能关闭错题，普通练习通过不能替代复测。
		f.Retest = mode == "retest"
		attempts = append(attempts, f)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return attempts, nil
}

// trainingSources 接收是否需要选择列表 labels 和可复用的同一事务训练投影 board，返回事实索引、可选来源列表或查询错误。读取窄字段，避免将代码或面试内容装入响应。
func (s *Store) trainingSources(labels bool, board *domain.DrillBoard) (domain.TrainingFacts, []evidenceSource, error) {
	var zero domain.TrainingFacts
	attempts, err := s.attemptFacts(false)
	if err != nil {
		return zero, nil, err
	}
	// 面试资料不允许通过普通知识点评估间接同步。只列普通卡片，已删除的原评分不生成替代记录。
	cards, err := s.db().Query(`SELECT r.id,r.reviewed_at,r.grade,substr(c.front,1,48),r.cloze
 FROM practice_card_reviews r JOIN practice_cards c ON c.id=r.card_id WHERE c.source_kind!='interview' ORDER BY r.reviewed_at DESC,r.id DESC`)
	if err != nil {
		return zero, nil, err
	}
	defer cards.Close()
	recalls := []domain.RecallFact{}
	sources := []evidenceSource{}
	for cards.Next() {
		var f domain.RecallFact
		var at time.Time
		var title string
		var cloze int
		if err = cards.Scan(&f.ID, &at, &f.Grade, &title, &cloze); err != nil {
			return zero, nil, err
		}
		f.At = at.Unix()
		recalls = append(recalls, f)
		if labels {
			if cloze > 0 {
				title += fmt.Sprintf(" · 空 %d", cloze)
			}
			sources = append(sources, evidenceSource{ID: f.ID, Kind: "recall", Title: title, At: f.At, Grade: f.Grade})
		}
	}
	if err = cards.Err(); err != nil {
		return zero, nil, err
	}
	// 首页已检查考试状态，复用同一份题目和作答，避免为每轮建议再次重放全部训练。
	if board == nil {
		current, err := s.DrillBoard()
		if err != nil {
			return zero, nil, err
		}
		board = &current
	}
	facts := domain.IndexTraining(attempts, recalls)
	// 同一事务内按已交卷分支构建可见事实。未交卷作答仍有原始同步事件，但不能借掌握度或来源选择器提前获知答案。
	facts.Drills = board.Submitted(1 << 62)
	if labels {
		for _, r := range facts.Drills {
			if r.Diagnostic || r.Concept != "" {
				continue
			}
			sources = append(sources, evidenceSource{ID: r.ID, Kind: r.EvidenceKind(), Title: truncateRunes(r.Question.Prompt, 48), At: r.At, Grade: r.Grade, Independent: r.Status == "passed"})
		}
		// 同秒提交按稳定标识排序，重新加载不会随机切换待选来源。
		slices.SortFunc(sources, func(a, b evidenceSource) int {
			if a.At > b.At {
				return -1
			}
			if a.At < b.At {
				return 1
			}
			return strings.Compare(a.ID, b.ID)
		})
	}
	if labels {
		for _, f := range attempts {
			sources = append(sources, evidenceSource{ID: f.ID, Kind: "code", Title: f.Slug, At: f.At, Grade: f.Grade, Independent: f.Independent(), First: facts.First[f.Slug] == f.ID})
		}
	}
	return facts, sources, nil
}
