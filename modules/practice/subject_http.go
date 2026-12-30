// 学科模板只在本人工作区可见。读取目录与训练状态使用同一快照，不在打开页面时创建目标、题目或成绩。
package practice

import (
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

// subjectRun 将已确认的目标和原模板训练进度关联起来。模板尚未抵达时保留目标入口，禁止自动切换到别的模板版本。
type subjectRun struct {
	ID      string                   `json:"id"`
	Title   string                   `json:"title"`
	Edition string                   `json:"edition"`
	Steps   []domain.SubjectProgress `json:"steps,omitempty"`
}

// subjectShelf 是只读目录。考试期间仍提供恢复入口，但不下发含答案的模板正文。
type subjectShelf struct {
	Scope      string                  `json:"scope"`
	Editions   []domain.SubjectEdition `json:"editions"`
	Runs       []subjectRun            `json:"runs"`
	Restricted bool                    `json:"restricted"`
}

// subjectShelf 接收核验后的工作区及服务器时间，在调用方只读事务内合并目标和训练事实，返回目录或读取错误。
func (s *Store) subjectShelf(scope string, now time.Time) (subjectShelf, error) {
	out := subjectShelf{Scope: scope, Editions: []domain.SubjectEdition{}, Runs: []subjectRun{}}
	rows, err := s.SubjectRows("")
	if err != nil {
		return out, err
	}
	b, err := s.DrillBoard()
	if err != nil {
		return out, err
	}
	out.Restricted = b.CheckTopicAccess(now) != nil
	if !out.Restricted && len(rows) > 0 {
		out.Editions = rows
	}
	editions := map[string]domain.SubjectEdition{}
	for _, e := range rows {
		editions[e.ID] = e
	}
	goals, err := s.StudyGoals()
	if err != nil {
		return out, err
	}
	for _, p := range goals {
		if !strings.HasPrefix(p.Goal.Template, "subject:") || p.Goal.Status == "trashed" {
			continue
		}
		run := subjectRun{ID: p.ID, Title: p.Goal.Title, Edition: strings.TrimPrefix(p.Goal.Template, "subject:")}
		if e, ok := editions[run.Edition]; ok && !e.Archived {
			run.Steps, err = e.SubjectTrack(p, b)
			if err != nil {
				return out, err
			}
		}
		out.Runs = append(out.Runs, run)
	}
	return out, nil
}

// subjectCommand 只接收用户可编辑字段。学习实例由后端重建，不允许附加作答、既有概念号、外部资源或可执行文件。
type subjectCommand struct {
	Action   string              `json:"action"`
	ID       string              `json:"id"`
	Parent   string              `json:"parent"`
	Plan     *domain.SubjectPlan `json:"plan"`
	Tags     []string            `json:"tags"`
	Favorite bool                `json:"favorite"`
	Archived bool                `json:"archived"`
	Edition  string              `json:"edition"`
	Title    string              `json:"title"`
	Minutes  int                 `json:"minutes"`
	Goal     string              `json:"goal"`
	Index    int                 `json:"index"`
}

// handleSubjects 接收工作区请求与响应器，无返回值。确认操作分配各自事务，失败不发布刷新通知，不向外部服务发送模板内容。
func (m *Module) handleSubjects(w http.ResponseWriter, r *http.Request) {
	scope := m.studyPrivateAccess(w, r)
	if scope == "" {
		return
	}
	now := m.now()
	if r.Method == http.MethodGet {
		tx, err := m.Store.wb.DB().BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": "暂时无法读取学科模板"})
			return
		}
		defer tx.Rollback()
		out, err := (&Store{wb: m.Store.wb, tx: tx}).subjectShelf(scope, now)
		if err != nil || tx.Commit() != nil {
			writeJSON(w, 500, map[string]string{"error": "无法读取学科模板，请检查同步记录"})
			return
		}
		writeJSON(w, 200, out)
		return
	}
	var c subjectCommand
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512*1024))
	d.DisallowUnknownFields()
	// 交换文件使用独立白名单。预检无数据库写入，禁止把归档、身份、运行态与程序混入可分享内容。
	if r.URL.Query().Get("preview") == "1" {
		var pack struct {
			Format string             `json:"format"`
			Plan   domain.SubjectPlan `json:"plan"`
		}
		if d.Decode(&pack) != nil || d.Decode(new(any)) != io.EOF || pack.Format != "practice-subject-v1" {
			writeJSON(w, 400, map[string]string{"error": "模板版本、字段或文件编码无法识别"})
			return
		}
		if err := pack.Plan.Validate(); err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, 200, pack.Plan)
		return
	}
	if d.Decode(&c) != nil || d.Decode(new(any)) != io.EOF {
		writeJSON(w, 400, map[string]string{"error": "请核对模板格式，单次保存不能超过 512 KiB"})
		return
	}
	var err error
	switch c.Action {
	case "save":
		if c.Plan == nil {
			writeJSON(w, 400, map[string]string{"error": "缺少模板正文"})
			return
		}
		// 模板版本与同步意图一起提交，外部不能覆盖时间、深度或根版本号。
		_, err = localWrite(m.Store, func(unit *Store) (domain.SubjectEdition, error) {
			return application.SaveSubject(unit, domain.SubjectEdition{ID: c.ID, Parent: c.Parent, Tags: c.Tags, Favorite: c.Favorite, Archived: c.Archived, Plan: *c.Plan}, now)
		})
	case "learn":
		err = application.LearnSubject(r.Context(), m.Store, c.Edition, c.ID, c.Title, c.Minutes)
	case "practice":
		// 开卷和首次建题必须使用相同工作单元。确认成功后前端按场次号进入通用训练。
		_, err = localWrite(m.Store, func(unit *Store) (string, error) {
			return application.StartSubject(unit, c.Edition, c.Goal, c.ID, c.Index, now)
		})
	default:
		err = errors.New("未知的学科模板操作")
	}
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, 200, map[string]string{"id": c.ID})
}
