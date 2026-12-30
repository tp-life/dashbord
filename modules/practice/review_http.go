// 策略切换用同一批事实生成预览和确认凭据。确认前重新读取，避免覆盖其他设备新提交的评分或策略。
package practice

import (
	"dashbord/modules/practice/domain"
	"dashbord/modules/practice/infrastructure"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// reviewUnit 只用于一次模拟，Key 区分题目、卡片和具体挖空，名称仅供当前设备展示。
type reviewUnit struct {
	Key     string
	Title   string
	Events  []ReviewEvent
	Active  bool
	Private bool
}

// reviewInputs 无参数，返回按稳定键排序的完整评分集合，查询失败时终止。由调用方在单个 SQLite 快照内读取。
// 未启用的题卡也纳入版本核对，但不产生负担。只读作答的最小字段，避免大批历史代码进入模拟。
func (s *Store) reviewInputs() ([]reviewUnit, error) {
	byKey := map[string]*reviewUnit{}
	rows, err := s.db().Query(`SELECT a.slug,a.id,a.finished_at,a.grade,coalesce(f.suspended,0) OR coalesce(f.mastered,0)
 FROM practice_attempts a LEFT JOIN practice_problem_flags f ON a.slug=f.slug WHERE a.deleted=0 ORDER BY a.finished_at,a.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var slug string
		var e ReviewEvent
		var skip bool
		if err = rows.Scan(&slug, &e.ID, &e.At, &e.Grade, &skip); err != nil {
			return nil, err
		}
		key := "problem:" + slug
		if byKey[key] == nil {
			byKey[key] = &reviewUnit{Key: key, Title: slug, Active: !skip}
		}
		byKey[key].Events = append(byKey[key].Events, e)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	decks, err := s.ListPracticeDecks()
	if err != nil {
		return nil, err
	}
	suspended := map[string]bool{}
	for _, d := range decks {
		suspended[d.ID] = d.Suspended
	}
	cards, err := s.ListPracticeCards("", "")
	if err != nil {
		return nil, err
	}
	for _, c := range cards {
		clozes := []int{0}
		if c.Kind == "cloze" {
			clozes = ParseClozeIndices(c.Front)
		}
		for _, cl := range clozes {
			key := fmt.Sprintf("card:%s:%d", c.ID, cl)
			title := truncateRunes(c.Front, 50)
			if cl > 0 {
				title += fmt.Sprintf(" · 空 %d", cl)
			}
			byKey[key] = &reviewUnit{Key: key, Title: title, Active: c.Status == "active" && !suspended[c.DeckID], Private: c.SourceKind == "interview"}
		}
	}
	reviews, err := s.ListPracticeCardReviews("")
	if err != nil {
		return nil, err
	}
	for _, r := range reviews {
		key := fmt.Sprintf("card:%s:%d", r.CardID, r.Cloze)
		// 无法解析来源时按私密且停用处理，既保护孤立记录也不误计已删除的挖空。
		if byKey[key] == nil {
			byKey[key] = &reviewUnit{Key: key, Private: true}
		}
		byKey[key].Events = append(byKey[key].Events, ReviewEvent{ID: r.ID, At: r.ReviewedAt, Grade: r.Grade})
	}
	var keys []string
	for k, u := range byKey {
		if len(u.Events) > 0 {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	units := make([]reviewUnit, 0, len(keys))
	for _, k := range keys {
		units = append(units, *byKey[k])
	}
	return units, nil
}

// policyDiff 记录一个活跃单元的下次实际到期日变化，不在设备间交换展示内容。
type policyDiff struct {
	Key    string `json:"key"`
	Title  string `json:"title"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// policyPreview 为同一次比较的两组分日负担。客户端可截取 7、30、90 天并计算峰值。
type policyPreview struct {
	Head    reviewRevision      `json:"head"`
	Target  domain.ReviewPolicy `json:"target"`
	Dates   []string            `json:"dates"`
	Before  [90]int             `json:"before"`
	After   [90]int             `json:"after"`
	Changes []policyDiff        `json:"changes"`
	Pending int                 `json:"pending"`
	Units   int                 `json:"units"`
	Token   string              `json:"token"`
	Zone    string              `json:"zone"`
	guard   reviewRange
}

var errStalePolicy = errors.New("策略、评分、可复习范围或规划日已变化，请重新预览")
var errWaitingPolicy = errors.New("正在等待同步学习设置，请在首次同步完成后再切换策略")

// simulatePolicy 接收事务外基线 env、目标策略 target 和时刻 now，返回预测及绑定本次输入的摘要。无持久化副作用。
// 摘要核对所有本机评分，保护副本仅存普通记录的范围，防止未授权面试内容随策略外传。
func (s *Store) simulatePolicy(env reviewEnvironment, target domain.ReviewPolicy, now time.Time) (policyPreview, error) {
	var v policyPreview
	head, waiting, err := s.reviewHead(env)
	if err != nil {
		return v, err
	}
	if waiting {
		return v, errWaitingPolicy
	}
	if reflect.DeepEqual(head.Policy, target) {
		return v, errors.New("拟应用的参数与当前策略相同")
	}
	now, err = s.reviewTime(now)
	if err != nil {
		return v, err
	}
	v.Head = head
	v.Target = target
	v.Zone = now.Location().String()
	v.Changes = []policyDiff{}
	for i := range v.Before {
		v.Dates = append(v.Dates, now.AddDate(0, 0, i).Format(time.DateOnly))
	}
	units, err := s.reviewInputs()
	if err != nil {
		return v, err
	}
	public := map[string][]ReviewEvent{}
	for _, u := range units {
		if !u.Private {
			public[u.Key] = u.Events
			for _, e := range u.Events {
				t := e.At.Unix()
				if v.guard.Count == 0 || t < v.guard.First {
					v.guard.First = t
				}
				if v.guard.Count == 0 || t > v.guard.Last {
					v.guard.Last = t
				}
				v.guard.Count++
			}
		}
		if !u.Active {
			continue
		}
		a := domain.Forecast(head.Policy, u.Events, now, infrastructure.NewMemoryModel(head.Policy), v.Before[:])
		b := domain.Forecast(target, u.Events, now, infrastructure.NewMemoryModel(target), v.After[:])
		v.Pending += a.Pending
		if a.DueAt == nil || b.DueAt == nil {
			continue
		}
		v.Units++
		from, to := a.DueAt.In(now.Location()).Format(time.DateOnly), b.DueAt.In(now.Location()).Format(time.DateOnly)
		if from != to {
			v.Changes = append(v.Changes, policyDiff{u.Key, u.Title, from, to})
		}
	}
	v.guard.Digest, err = syncer.CanonicalHash(public)
	if err != nil {
		return v, err
	}
	v.Token, err = syncer.CanonicalHash([]any{v, units})
	return v, err
}

// handleReviewPolicy 接收响应 w 和请求 r，无返回值。读取和预览为只读事务，确认时原子校验、保存修订并登记同步。
// 回退同样传入旧参数重新预览，绝不把旧排期直接覆盖到已有新评分的单元上。
func (m *Module) handleReviewPolicy(w http.ResponseWriter, r *http.Request) {
	// 后台只读预检带入原工作区身份。先核对再解析文件或获取数据库连接，避免切换账号后读取其他人的卡片及评分。
	if r.Header.Values("X-Practice-Scope") != nil && m.studyPrivateAccess(w, r) == "" {
		return
	}
	var request struct {
		Target domain.ReviewPolicy `json:"target"`
		Token  string              `json:"token"`
	}
	if r.Method == http.MethodPost {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
		dec.DisallowUnknownFields()
		if dec.Decode(&request) != nil {
			writeJSON(w, 400, map[string]string{"error": "请检查复习策略格式"})
			return
		}
		if err := request.Target.Validate(); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
	}
	now := m.now()
	env, err := m.Store.reviewEnv()
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	if strings.HasSuffix(r.URL.Path, "/confirm") {
		if request.Token == "" {
			writeJSON(w, 409, map[string]string{"error": "请先预览负担变化"})
			return
		}
		// 本地工作单元接收事务仓储，返回新版本和校验或写入错误。并发改变快照时 SQLite 拒绝升级写锁，需刷新重试。
		saved, err := localWrite(m.Store, func(unit *Store) (reviewRevision, error) {
			v, err := unit.simulatePolicy(env, request.Target, now)
			if err != nil {
				return reviewRevision{}, err
			}
			if request.Token != v.Token {
				return reviewRevision{}, errStalePolicy
			}
			rev := reviewRevision{ID: uuid.NewString(), Seq: v.Head.Seq + 1, Scope: "all", Parent: v.Head.ID, Before: &v.Head.Policy, Policy: v.Target, Range: &v.guard, At: now.Unix()}
			if err = rev.validate(); err != nil {
				return reviewRevision{}, err
			}
			if err = unit.insertPolicy(rev); err != nil {
				return reviewRevision{}, err
			}
			unit.recordSyncChange("review_policy", rev.ID, false)
			return rev, nil
		})
		if err != nil {
			writeJSON(w, 409, map[string]string{"error": err.Error()})
			return
		}
		m.emitChanged()
		writeJSON(w, 200, saved)
		return
	}
	tx, err := m.Store.wb.DB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	defer tx.Rollback()
	unit := &Store{wb: m.Store.wb, tx: tx}
	if r.Method == http.MethodGet {
		head, waiting, err := unit.reviewHead(env)
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		blocked, err := unit.incompatibleReviewPeer()
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		// 只有设置页需要全部修订，其他调用者仍使用轻量的当前策略响应。
		result := map[string]any{"head": head, "waiting": waiting, "blocked": blocked}
		if r.URL.Query().Get("history") == "1" {
			history, err := unit.reviewHistory("")
			if err != nil {
				writeJSON(w, 500, map[string]string{"error": err.Error()})
				return
			}
			result["history"] = history
		}
		writeJSON(w, 200, result)
		return
	}
	preview, err := unit.simulatePolicy(env, request.Target, now)
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, preview)
}
