// 源码研究由固定任务、追加笔记、闭卷复述与归档操作组成。任务保存用户核对的路径和个人理解，绝不接收仓库文件或运行日志。
package domain

import (
	"errors"
	"path"
	"regexp"
	"slices"
	"strings"
)

// TraceStep 记录一条本人选择的路径。位置由源码能力核对，手填模式没有版本坐标。关联只使用提交内的相对文件和稳定标识。
type TraceStep struct {
	Symbol string `json:"symbol"`
	File   string `json:"file,omitempty"`
	Line   int    `json:"line,omitempty"`
	Link   string `json:"link,omitempty"`
	Flow   string `json:"flow,omitempty"`
}

// ResearchTask 固定一次自测的参照路径。来源缺失不阻断复述，重新关联其他版本时另存新任务。
type ResearchTask struct {
	Title string      `json:"title"`
	Goal  string      `json:"goal,omitempty"`
	Repo  string      `json:"repo,omitempty"`
	Head  string      `json:"head,omitempty"`
	Base  string      `json:"base,omitempty"`
	Steps []TraceStep `json:"steps"`
	Notes string      `json:"notes,omitempty"`
}

// ResearchInput 是用户命令。复述路径和文字解释独立保存，实测说明只作为学习者自述，不转化为系统验证。
type ResearchInput struct {
	ID      string        `json:"id"`
	Root    string        `json:"root"`
	Kind    string        `json:"kind"`
	Task    *ResearchTask `json:"task,omitempty"`
	Order   []string      `json:"order,omitempty"`
	Text    string        `json:"text,omitempty"`
	Witness string        `json:"witness,omitempty"`
}

// ResearchEvent 每次只追加一个操作。显示状态使用独立逻辑序号，离线作答和笔记均不相互覆盖。
type ResearchEvent struct {
	ResearchInput
	At  int64 `json:"at"`
	Seq int   `json:"seq,omitempty"`
}

// ResearchRecord 是从多端合并后的任务投影。未到的根项只阻止该任务显示，不能影响其他任务。
type ResearchRecord struct {
	ID         string          `json:"id"`
	At         int64           `json:"at"`
	Task       ResearchTask    `json:"task"`
	History    []ResearchEvent `json:"history"`
	Archived   bool            `json:"archived"`
	Visibility string          `json:"visibility"`
	Seq        int             `json:"-"`
}

var studyRecordUUID = regexp.MustCompile("^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$")
var researchSHA = regexp.MustCompile("^(?:[0-9a-f]{40}|[0-9a-f]{64})$")
var researchName = regexp.MustCompile("^[a-zA-Z_][a-zA-Z_0-9]{0,127}$")

// Validate 无参数，返回身份、版本和内容约束错误。未关联源码的任务不能伪造已解析的关系或行号。
func (t ResearchTask) Validate() error {
	if strings.TrimSpace(t.Title) == "" || len(t.Title) > 360 || len(t.Notes) > 16384 || len(t.Steps) < 2 || len(t.Steps) > 12 || t.Goal != "" && !studyRecordUUID.MatchString(t.Goal) {
		return errors.New("请填写研究目标、2 到 12 个路径节点和有效的学习目标")
	}
	if t.Repo == "" {
		if t.Head != "" || t.Base != "" {
			return errors.New("手填路径不能附带源码版本")
		}
	} else if !studyRecordUUID.MatchString(t.Repo) || !researchSHA.MatchString(t.Head) || t.Base != "" && (!researchSHA.MatchString(t.Base) || t.Base == t.Head) {
		return errors.New("请核对仓库和提交版本")
	}
	for i, s := range t.Steps {
		if !researchName.MatchString(s.Symbol) || len(s.Flow) > 2048 {
			return errors.New("函数名须为英文标识符，节点说明最多 2 KiB")
		}
		if t.Repo == "" {
			if s.File != "" || s.Line != 0 || s.Link != "" {
				return errors.New("手填路径只允许函数名和个人说明")
			}
			continue
		}
		if !validSourcePosition(s.File, s.Line) ||
			(i == 0 && s.Link != "") || (i > 0 && !slices.Contains([]string{"static", "dynamic", "manual"}, s.Link)) {
			return errors.New("请重新核对函数位置与调用标记")
		}
	}
	return nil
}

// Validate 无参数，校验单项同步消息，返回格式错误。归档只改变可见性，复述与笔记不得附带一份新任务。
func (e ResearchEvent) Validate() error {
	invalid := errors.New("研究任务操作格式无效，请核对标识、内容和类型")
	if !studyRecordUUID.MatchString(e.ID) || !studyRecordUUID.MatchString(e.Root) || e.At <= 0 || len(e.Text) > 16384 || len(e.Witness) > 8192 {
		return invalid
	}
	if e.Kind == "task" {
		if e.Task == nil || e.ID != e.Root || e.Text != "" || e.Witness != "" || len(e.Order) > 0 || e.Seq != 0 {
			return invalid
		}
		return e.Task.Validate()
	}
	if e.Task != nil || e.ID == e.Root {
		return invalid
	}
	switch e.Kind {
	case "archive", "restore":
		if e.Seq < 1 || e.Seq > 1<<30 || len(e.Order) > 0 || e.Text != "" || e.Witness != "" {
			return invalid
		}
	case "note", "recall":
		if e.Seq != 0 || strings.TrimSpace(e.Text) == "" || len(e.Order) > 24 || (e.Kind == "recall") != (len(e.Order) > 0) {
			return errors.New("请填写笔记或独立复述，复述时需按顺序填写 1 至 24 个函数名")
		}
		for _, v := range e.Order {
			if !researchName.MatchString(v) {
				return errors.New("请按顺序填写函数名，用空格或箭头分隔")
			}
		}
	default:
		return invalid
	}
	return nil
}

// ReplayResearch 接收任意次序的事件，返回按任务号索引的投影、是否缺任务和错误。可见性同序号竞争时按操作号决胜，笔记和复述始终逐条保留。
func ReplayResearch(events []ResearchEvent) (map[string]*ResearchRecord, bool, error) {
	items := map[string]*ResearchRecord{}
	seen := map[string]string{}
	for _, e := range events {
		if err := e.Validate(); err != nil {
			return nil, false, err
		}
		if seen[e.ID] != "" {
			return nil, false, errors.New("研究任务操作号重复")
		}
		seen[e.ID] = e.Kind
		if e.Task != nil {
			items[e.ID] = &ResearchRecord{ID: e.ID, At: e.At, Task: *e.Task}
		}
	}
	missing := false
	for _, e := range events {
		if e.Task != nil {
			continue
		}
		r := items[e.Root]
		if r == nil {
			if seen[e.Root] != "" {
				return nil, false, errors.New("研究记录未指向任务")
			}
			missing = true
			continue
		}
		if e.Seq > 0 {
			if e.Seq > r.Seq || e.Seq == r.Seq && e.ID > r.Visibility {
				r.Seq = e.Seq
				r.Visibility = e.ID
				r.Archived = e.Kind == "archive"
			}
			continue
		}
		r.History = append(r.History, e)
	}
	for _, item := range items {
		// 比较两条历史记录，返回时间倒序及同秒编号顺序。设备时间只影响展示，不参与覆盖。
		slices.SortFunc(item.History, func(a, b ResearchEvent) int {
			if a.At > b.At {
				return -1
			}
			if a.At < b.At {
				return 1
			}
			return strings.Compare(a.ID, b.ID)
		})
	}
	return items, missing, nil
}

// NewResearch 接收用户操作、已有记录、最近的可见性操作号和服务端时间，返回待追加事件或并发冲突。
// 只有创建任务需要重新核对外部关联，记录历史时来源可以失效。归档后的迟到跨端记录在重放时仍被保留。
func NewResearch(in ResearchInput, record *ResearchRecord, visibility string, at int64) (ResearchEvent, error) {
	e := ResearchEvent{ResearchInput: in, At: at}
	if in.Kind != "task" {
		if record == nil || record.ID != in.Root {
			return e, errors.New("请等待研究任务同步完成")
		}
		if in.Kind == "archive" || in.Kind == "restore" {
			if visibility != record.Visibility || record.Archived != (in.Kind == "restore") {
				return e, errors.New("归档状态已变化，请刷新后核对")
			}
			e.Seq = record.Seq + 1
		} else if record.Archived {
			return e, errors.New("请先恢复已归档的研究任务")
		}
	}
	return e, e.Validate()
}

// TraceLink 接收上一节点的静态候选、动态候选和下一节点符号，返回学习记录中的关系等级。存在动态歧义时优先标为待核对。
func TraceLink(calls, unknown []string, symbol string) string {
	if slices.Contains(unknown, symbol) {
		return "dynamic"
	}
	if slices.Contains(calls, symbol) {
		return "static"
	}
	return "manual"
}

// validSourcePosition 接收仓库相对文件名 file（string）与一基行号 line（int），返回能否提交给定位能力，无文件访问或外部错误。
// 研究任务和资料回跳采用同一范围，避免可登记却永远无法核对的地址。
func validSourcePosition(file string, line int) bool {
	return line >= 1 && line <= 1048577 && len(file) <= 384 && slices.Contains([]string{".go", ".c", ".h"}, path.Ext(file)) && path.Clean(file) == file && !path.IsAbs(file) && !strings.HasPrefix(file, "../") && !strings.ContainsAny(file, "\\:\x00\r\n")
}
