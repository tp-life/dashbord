// 本机正文、私人面试关联不能进入题库归档。两台设备分别确认的变式与书目修订按操作号合并，资料移除后仍可独立恢复。
package adapters_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"dashbord/internal/store"
	"dashbord/modules/practice"
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/syncer"
)

// subjectRunReport 只投影模板回跳需要的目标和步骤，不在测试中读取私有表。
type subjectRunReport struct {
	ID    string                   `json:"id"`
	Steps []domain.SubjectProgress `json:"steps"`
}

// sourceReport 是选题测试需要的只读响应。面试选择接口只使用 points 和 scope，训练与复盘数据不得合并存储。
type sourceReport struct {
	Share    application.ShareResult `json:"-"`
	Document string                  `json:"document"`
	Sources  []domain.ShareRow       `json:"sources"`
	Receipts []domain.ShareReceipt   `json:"history"`
	Growth   []domain.GrowthRow      `json:"-"`
	Token    string                  `json:"token"`
	Rhythm   *domain.Rhythm          `json:"rhythm"`
	First    struct {
		Text string `json:"text"`
	} `json:"first"`
	Latest struct {
		Text string `json:"text"`
	} `json:"latest"`
	Editions []domain.SubjectEdition           `json:"editions"`
	Runs     []subjectRunReport                `json:"runs"`
	Research map[string]*domain.ResearchRecord `json:"-"`
	Rows     []domain.LabRevision              `json:"rows"`
	Heads    []string                          `json:"heads"`
	Missing  bool                              `json:"missing"`
	Patterns []domain.AlgorithmPool            `json:"patterns"`
	domain.DrillBoard
	Access struct {
		Scope string `json:"scope"`
	} `json:"access"`
	Refs map[string]domain.ReadingReference `json:"reading_refs"`

	Scope  string                     `json:"scope"`
	Points domain.InterviewWeaknesses `json:"points"`
}

// sourceHarness 接收测试上下文 t，返回两台临时设备共用的请求和同步函数，HTTP 或同步错误会中止测试。
func sourceHarness(t *testing.T) (func(*testDevice, string, string, any, int) sourceReport, func(...*testDevice) int) {
	t.Helper()
	ctx := t.Context()
	// call 接收设备、公开路径、身份范围、可选请求体和期望状态。返回训练投影，序列化及请求失败时中止。
	call := func(d *testDevice, path, scope string, cmd any, status int) (result sourceReport) {
		t.Helper()
		router := chi.NewRouter()
		// 身份回调接收已认证的测试请求，固定返回测试账号，密钥由每台设备独立生成，无外部错误。
		m := practice.Module{Store: d.st.PracticeStore(), DraftOwner: func(*http.Request) string { return "reader" }}
		m.Mount(router)
		body, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		method := "POST"
		if cmd == nil {
			method = "GET"
		}
		req := httptest.NewRequest(method, "/practice/"+path, bytes.NewReader(body))
		req.Header.Set("X-Practice-Scope", scope)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatal(path, rec.Code, rec.Body.String())
		}
		// 分享目录不得携带答题明细，预检与确认共用同一投影，浏览器不可缓存这些文件。
		if path == "share" && status == 200 {
			if rec.Header().Get("Cache-Control") != "private, no-store" || json.Unmarshal(rec.Body.Bytes(), &result) != nil || json.Unmarshal(rec.Body.Bytes(), &result.Share) != nil {
				t.Fatal("无法读取分享响应")
			}
			return
		}
		// 成长时间线与实验室同名的 rows 字段含义不同，单独解码以核对普通读取不会返回作答原文。
		if path == "growth" && status == 200 {
			var v struct {
				Rows []domain.GrowthRow `json:"rows"`
			}
			if rec.Header().Get("Cache-Control") != "private, no-store" || json.Unmarshal(rec.Body.Bytes(), &v) != nil || json.Unmarshal(rec.Body.Bytes(), &result) != nil {
				t.Fatal("成长档案响应无效")
			}
			if len(v.Rows) > 0 && strings.Contains(rec.Body.String(), "机密代码") {
				t.Fatal("列表泄露作答")
			}
			result.Growth = v.Rows
			return
		}
		if cmd == nil && json.Unmarshal(rec.Body.Bytes(), &result) != nil {
			t.Fatal("无法读取训练投影")
		}
		// 实验室的 items 为列表，研究任务按编号索引。只在研究接口读取该同名字段，避免破坏其他响应。
		if cmd == nil && path == "research" {
			var board struct {
				Items map[string]*domain.ResearchRecord `json:"items"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &board); err != nil {
				t.Fatal(err)
			}
			result.Research = board.Items
		}
		return
	}
	// run 接收同步设备列表，返回最后一次上传与下载数，网络或模块失败即中止。交替同步模拟并发离线操作。
	run := func(devices ...*testDevice) int {
		t.Helper()
		changes := 0
		for _, d := range devices {
			report, err := d.eng.RunSync(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			r := report.Modules[store.SyncModPractice]
			if r.Error != "" {
				t.Fatal(r.Error)
			}
			changes = int(r.Pushed + r.Pulled)
		}
		return changes
	}
	return call, run
}

// TestPracticeDrillReading 接收测试上下文 t，无返回值。身份、来源、成绩、同步或快照不一致时立即终止。
func TestPracticeDrillReading(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "reading-drill-a", be), newPracticeDevice(t, "reading-drill-b", be)
	call, run := sourceHarness(t)
	id := uuid.NewString()
	book := domain.MaterialCommand{ID: id, Material: id, Value: domain.MaterialValue{Title: "本机手册", Subject: "Go", Source: domain.MaterialSource{Format: "markdown", Edition: "初版"}, Progress: domain.MaterialProgress{State: "new"}}}
	call(a, "materials", "", book, 200)
	run(a, b)
	scope := call(a, "training?protect=1", "", nil, 200).Access.Scope
	q := domain.DrillCommand{Action: "exercise", ID: uuid.NewString(), Exercise: &domain.Exercise{Kind: "blank", Prompt: "缺省缓冲容量是多少？", Key: "0", Hint: "没有指定容量", Reason: "未指定容量时无缓冲"},
		Variation: &domain.Variation{Origin: id, Head: id, Step: "边界", Difficulty: "基础", Minutes: 2, Reading: &domain.ReadingLines{From: 3, To: 5}}}
	call(a, "training", "", q, 403)
	call(a, "training", "wrong", q, 403)
	q.Variation.Reading.To = 2
	call(a, "training", scope, q, 409)
	q.Variation.Reading.To = 5
	// 甲离线发布题目，乙同时移除原书。汇合后正式题仍可用，但不允许借原版本追加新题。
	call(a, "training", scope, q, 200)
	if call(a, "training", "", nil, 200).Refs[q.ID].Status != "current" {
		t.Fatal("无法解析本机资料")
	}
	// 乙先换版。甲仍持有发布时的旧版，允许重发原操作，却不能用旧授权创建另一道题。
	book.ID, book.Parents = uuid.NewString(), []string{id}
	book.Value.Source.Edition = "第二版"
	call(b, "materials", "", book, 200)
	run(b, a, b, a)
	if ref := call(a, "training", "", nil, 200).Refs[q.ID]; ref.Status != "changed" || ref.Edition != "第二版" {
		t.Fatal("旧题定位未提示换版", ref)
	}
	call(a, "training", scope, q, 200)
	another := q
	another.ID = uuid.NewString()
	another.Exercise = &domain.Exercise{Kind: "blank", Prompt: "空缓冲中有多少元素？", Key: "0", Hint: "尚未写入", Reason: "初始为空"}
	call(a, "training", scope, another, 409)
	// 甲离线创建新版题，乙并发移除资料。两条独立操作都应保留，不能把新题来源绑定回旧版。
	updated := *q.Variation
	updated.Head = book.ID
	another.Variation = &updated
	call(a, "training", scope, another, 200)
	book.ID, book.Parents, book.Removed = uuid.NewString(), []string{book.ID}, true
	call(b, "materials", "", book, 200)
	run(b, a, b, a)
	call(a, "training", scope, another, 200)
	start := domain.DrillCommand{ID: uuid.NewString(), Action: "start", Set: &domain.DrillSet{Title: "阅读题", Mode: "strict", Scene: "Go", Items: []string{q.ID}}}
	call(b, "training", "", start, 200)
	answer := domain.DrillCommand{ID: uuid.NewString(), Action: "submit", Base: start.ID, Answer: "0", Raw: "good"}
	call(b, "training", "", answer, 200)
	if run(b, a, b, a) != 0 || run(b) != 0 {
		t.Fatal("阅读题同步未收敛")
	}
	// check 接收待核对的设备，要求历史引用、首次披露与缺失提示一致，不返回数据，失败立即中止。
	check := func(d *testDevice) {
		t.Helper()
		state := call(d, "training", "", nil, 200)
		s := state.Attempts[answer.ID]
		if state.Incomplete || state.Refs[q.ID].Status != "unavailable" || state.Refs[another.ID].Status != "unavailable" || s == nil || !reflect.DeepEqual(s.Question.Variation, q.Variation) || !s.Previewed || s.Status != "assisted" || len(state.VariationGroups()) != 0 {
			t.Fatal("原件移除后题目定位、首练或分组异常", state.Refs, s)
		}
	}
	check(a)
	check(b)
	adapter := newPracticeAdapter(t, a.st)
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		archive, err := adapter.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		records, err := adapter.ExportAll(archive, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		slices.Reverse(records)
		d := newPracticeDevice(t, "reading-"+purpose, be)
		if _, err = newPracticeAdapter(t, d.st).RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		check(d)
	}
}

// TestPracticeDrillTopic 接收测试上下文 t，无返回值。私人来源泄露、过期版本被接受或恢复丢失题目时中止。
func TestPracticeDrillTopic(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "topic-a", be), newPracticeDevice(t, "topic-b", be)
	call, run := sourceHarness(t)
	st := a.st.PracticeStore()
	iv, err := st.SavePracticeInterview(practice.PracticeInterview{Kind: "design", Status: "active", Topic: "私有面试题"})
	if err != nil {
		t.Fatal(err)
	}
	path := "interviews/" + iv.ID + "/weaknesses"
	call(a, path, "", nil, 409)
	iv.Status = "finished"
	iv.WeakTags = []string{"私有标签甲", "私有标签乙"}
	iv.Report = "私有报告"
	if _, err = st.SavePracticeInterview(*iv); err != nil {
		t.Fatal(err)
	}
	first := call(a, path, "", nil, 200)
	scope := first.Scope
	cmd := struct {
		domain.DrillCommand
		Publication *application.TopicPublication `json:"publication,omitempty"`
	}{DrillCommand: domain.DrillCommand{ID: uuid.NewString(), Action: "exercise", Exercise: &domain.Exercise{Kind: "blank", Prompt: "两次相同加载合并为几次？", Key: "1", Hint: "考虑合并", Reason: "相同键只执行一次"}, Variation: &domain.Variation{Detached: true, Step: "边界", Difficulty: "基础", Minutes: 3}}}
	call(a, "training", scope, cmd, 409)
	cmd.Publication = &application.TopicPublication{Source: domain.TutorSource{Kind: "interview_weak", ID: iv.ID, Heads: []string{first.Points.Head}, WeakPoint: 2}}
	call(a, "training", scope, cmd, 409)
	cmd.Publication.Confirm = true
	call(a, "training", "", cmd, 403)
	// 在同一秒内调整标签顺序也必须重新选择，不能仅凭秒级更新时间绑定授权。
	slices.Reverse(iv.WeakTags)
	if _, err = st.SavePracticeInterview(*iv); err != nil {
		t.Fatal(err)
	}
	call(a, "training", scope, cmd, 409)
	second := call(a, path, "", nil, 200)
	cmd.Publication.Source.Heads = []string{second.Points.Head}
	cmd.Variation.Origin = iv.ID
	call(a, "training", scope, cmd, 409)
	cmd.Variation.Origin = ""
	call(a, "training", scope, cmd, 200)
	if run(a, b, a, b) != 0 {
		t.Fatal("普通独立变式未收敛")
	}
	// verify 接收一台没有原始面试的设备，检查独立题可以在普通题库使用。无返回值，数据缺失或越权时失败。
	verify := func(d *testDevice) {
		t.Helper()
		rows, err := d.st.PracticeStore().ListPracticeInterviews()
		if err != nil || len(rows) != 0 {
			t.Fatal("未授权的面试被传输", err)
		}
		event, err := d.st.PracticeStore().FindDrill(cmd.ID)
		if err != nil || event == nil || !reflect.DeepEqual(event.Variation, cmd.Variation) || event.Exercise == nil || event.Exercise.Key != "1" {
			t.Fatal("独立题缺失", err)
		}
		if state := call(d, "training", "", nil, 200); state.Incomplete || len(state.VariationGroups()) != 0 {
			t.Fatal("独立题错误地要求原作答")
		}
	}
	verify(b)
	adapter := newPracticeAdapter(t, a.st)
	for _, purpose := range []string{"sync", "module_snapshot", "full_backup"} {
		archive := ctx
		if purpose != "sync" {
			archive, err = adapter.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
			if err != nil {
				t.Fatal(err)
			}
		}
		records, err := adapter.ExportAll(archive, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range records {
			for _, secret := range []string{iv.ID, second.Points.Head, "私有", "weak_point", "interview_weak", "publication"} {
				if bytes.Contains(r.Payload, []byte(secret)) {
					t.Fatal("发现未经授权的面试数据", purpose, r.EntityType)
				}
			}
		}
		if purpose == "sync" {
			continue
		}
		slices.Reverse(records)
		d := newPracticeDevice(t, "topic-"+purpose, be)
		if _, err = newPracticeAdapter(t, d.st).RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		verify(d)
	}
	// 删除后原操作只应返回既有回执，新题则失去来源，不产生新的同步记录。
	if err = st.DeletePracticeInterview(iv.ID); err != nil {
		t.Fatal(err)
	}
	call(a, "training", scope, cmd, 200)
	cmd.ID = uuid.NewString()
	cmd.Exercise.Prompt = "相同请求最终发起几次加载？"
	call(a, "training", scope, cmd, 409)
}

// TestPracticeDrillGoalStep 接收测试上下文 t，无返回值。模拟另一端修改路线，校验来源版本、步骤归属与已发布题目独立性，失配时中止。
func TestPracticeDrillGoalStep(t *testing.T) {
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "step-a", be), newPracticeDevice(t, "step-b", be)
	call, run := sourceHarness(t)
	scope := call(a, "training?protect=1", "", nil, 200).Access.Scope
	id := uuid.NewString()
	first, second := uuid.NewString(), uuid.NewString()
	edit := application.GoalEdit{ID: id, Operation: id, Goal: domain.Goal{Title: "学习架构", Subject: "架构", Criteria: "能解释设计权衡", Status: "active", Minutes: 30, Nodes: []domain.Node{
		{ID: first, Title: "分片", Minutes: 15, SkipReason: "已经掌握"}, {ID: second, Title: "分片", Minutes: 15},
	}}}
	call(a, "goals", "", edit, 200)
	run(a, b)
	current, err := b.st.PracticeStore().TutorGoal(id)
	if err != nil {
		t.Fatal(err)
	}
	cmd := struct {
		domain.DrillCommand
		Publication application.TopicPublication `json:"publication"`
	}{DrillCommand: domain.DrillCommand{Action: "exercise", ID: uuid.NewString(), Exercise: &domain.Exercise{Kind: "blank", Prompt: "八个节点平均分配十六个分区，每个几个？", Key: "2", Hint: "整数除法", Reason: "十六除以八"}, Variation: &domain.Variation{Detached: true, Step: "数据", Difficulty: "基础", Minutes: 2}}, Publication: application.TopicPublication{Confirm: true, Source: domain.TutorSource{Kind: "goal_step", ID: id, Heads: []string{current.Version}, GoalNode: first}}}
	// 跳过项、错号和混合来源均应拒绝，失败不得占用操作号，也不得错用同名的另一项。
	call(a, "training", scope, cmd, 409)
	cmd.Publication.Source.GoalNode = uuid.NewString()
	call(a, "training", scope, cmd, 409)
	cmd.Publication.Source.GoalNode = second
	cmd.Publication.Source.SelfTopic = true
	call(a, "training", scope, cmd, 409)
	cmd.Publication.Source.SelfTopic = false
	call(a, "training", scope, cmd, 200)
	edit.Operation, edit.Version = uuid.NewString(), current.Version
	edit.Goal.Nodes[1].Title = "按用户分片"
	call(b, "goals", "", edit, 200)
	if run(b, a, b, a) != 0 {
		t.Fatal("路线与独立题未收敛")
	}
	// 已发布题目重试只看原命令。更换命令后必须核对新版本，即使节点号未改变也不能使用旧授权。
	call(a, "training", scope, cmd, 200)
	cmd.ID = uuid.NewString()
	cmd.Exercise.Prompt = "八个节点平分十六个新分区，每个几个？"
	call(a, "training", scope, cmd, 409)
	revised, err := a.st.PracticeStore().TutorGoal(id)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Publication.Source.Heads = []string{revised.Version}
	call(a, "training", scope, cmd, 200)
}

// TestPracticeDrillAlgorithm 接收测试上下文，无返回值。陌生题重复开卷、并发丢作答、恢复丢进度或同步回环时失败。
func TestPracticeDrillAlgorithm(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "algo-a", be), newPracticeDevice(t, "algo-b", be)
	call, run := sourceHarness(t)
	initial := call(a, "training", "", nil, 200)
	if len(initial.Patterns) != 7 || len(initial.Catalog) != 4 || len(initial.Patterns[0].Fresh) != 3 {
		t.Fatal("浏览专题提前发布了题目")
	}
	q := initial.Patterns[0].Fresh[0]
	var attempts []string
	// 双端离线首开同一题，题目使用固定版本，开卷与作答各自保留。先拒绝绕过核对的普通请求。
	for _, d := range []*testDevice{a, b} {
		start := domain.DrillCommand{ID: uuid.NewString(), Action: "start", Set: &domain.DrillSet{Title: "动态规划", Mode: "strict", Scene: "动态规划", Items: []string{q}}}
		call(d, "training", "", start, 409)
		cmd := struct {
			domain.DrillCommand
			Pattern string `json:"check_pattern"`
		}{start, "dp"}
		call(d, "training", "", cmd, 200)
		call(d, "training", "", cmd, 200)
		cmd.ID = uuid.NewString()
		call(d, "training", "", cmd, 409)
		answer := domain.DrillCommand{ID: uuid.NewString(), Action: "submit", Base: start.ID, Answer: "19", Raw: "good"}
		call(d, "training", "", answer, 200)
		attempts = append(attempts, answer.ID)
	}
	if run(a, b, a, b) != 0 || run(a) != 0 {
		t.Fatal("算法专题未收敛")
	}
	// check 接收临时设备，比对开卷数、独立通过数和实际记录，不返回值。双端并发只计一题，不得删掉任一作答。
	check := func(d *testDevice) {
		t.Helper()
		state := call(d, "training", "", nil, 200)
		pool := state.Patterns[0]
		if state.Incomplete || len(state.Catalog) != 5 || len(pool.Fresh) != 2 || slices.Contains(pool.Fresh, q) || pool.Completed != 1 || pool.Independent != 1 || len(state.Attempts) != 2 {
			t.Fatal("恢复后的专题进度异常", pool, len(state.Catalog), len(state.Attempts))
		}
		for _, id := range attempts {
			if x := state.Attempts[id]; x == nil || x.Question.ID != q || x.Status != "passed" {
				t.Fatal("首练结果缺失", x)
			}
		}
	}
	check(a)
	check(b)
	adapter := newPracticeAdapter(t, a.st)
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		archive, err := adapter.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		records, err := adapter.ExportAll(archive, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		slices.Reverse(records)
		d := newPracticeDevice(t, "algo-"+purpose, be)
		if _, err = newPracticeAdapter(t, d.st).RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		check(d)
	}
}

// TestPracticeLab 接收测试上下文，无返回值。模拟双端离线追加、乱序归档、重试、过期提交与人工合并，内容丢失或同步回环时失败。
func TestPracticeLab(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "lab-a", be), newPracticeDevice(t, "lab-b", be)
	call, run := sourceHarness(t)
	id := uuid.NewString()
	path := "lab?project=" + id
	sa, sb := call(a, "lab", "", nil, 200).Scope, call(b, "lab", "", nil, 200).Scope
	src := domain.LabSource{Title: "相加", Task: "求和", Language: "python", Files: []domain.LabFile{{Name: "main.py", Text: "print(3)"}, {Name: "test_sum.py", Text: "assert 1+2==3"}}, Cases: []domain.LabCase{{Name: "简单", Expected: "3", Check: true}}}
	// save 接收设备、工作区、版本、父项、评阅和预期状态。走真实服务入口，拒绝伪造的本机授权，失败终止测试。
	save := func(d *testDevice, scope, op string, parents []string, notes string, status int) {
		t.Helper()
		call(d, "lab", scope, map[string]any{"id": op, "project": id, "source": src, "parents": parents, "notes": notes}, status)
	}
	save(a, "", id, nil, "", 403)
	save(a, sa, id, nil, "第一版", 200)
	save(a, sa, id, nil, "第一版", 200)
	save(a, sa, id, nil, "覆盖", 409)
	call(a, path, "", nil, 403)
	run(a, b)
	left, right := uuid.NewString(), uuid.NewString()
	src.Files[0].Text = "print(2+1)"
	save(a, sa, left, []string{id}, "甲", 200)
	src.Files[0].Text = "print(1+2)"
	save(b, sb, right, []string{id}, "乙", 200)
	if run(b, a, b, a) != 0 || run(b) != 0 {
		t.Fatal("分支未收敛")
	}
	heads := []string{left, right}
	slices.Sort(heads)
	for _, d := range []*testDevice{a, b} {
		s := call(d, "lab", "", nil, 200).Scope
		rows := call(d, path, s, nil, 200)
		if len(rows.Rows) != 3 || !slices.Equal(rows.Heads, heads) || rows.Missing {
			t.Fatal("分支缺失", rows.Heads)
		}
		save(d, s, uuid.NewString(), []string{left}, "旧输入", 409)
	}
	merge := uuid.NewString()
	save(b, sb, merge, heads, "共同确认", 200)
	if run(b, a, b) != 0 || run(a) != 0 {
		t.Fatal("合并后反复上传")
	}
	want := call(a, path, sa, nil, 200)
	if len(want.Rows) != 4 || !slices.Equal(want.Heads, []string{merge}) || want.Rows[0].Seq != 3 || want.Rows[0].Notes != "共同确认" || !reflect.DeepEqual(want.Rows[0].Source, src) {
		t.Fatal("合并后数据损坏")
	}
	// 在同一项目跨端轮流更换语言，旧源码和入口必须仍然可读。保存不要求本机安装编译器或建立 SQL 实例。
	for i, lang := range []string{"java", "cpp", "rust", "sql", "shell"} {
		src.Language = lang
		src.Files = []domain.LabFile{{Name: domain.LabEntry(lang), Text: "此版本只验证文件与评阅的保存"}}
		if lang == "cpp" {
			src.Files = append(src.Files, domain.LabFile{Name: "sum.hpp", Text: "头文件样本"})
		}
		device, scope := a, sa
		if i%2 == 1 {
			device, scope = b, sb
		}
		next := uuid.NewString()
		save(device, scope, next, []string{merge}, lang, 200)
		merge = next
		if run(device, a, b, a) != 0 || run(b) != 0 {
			t.Fatal("更换语言未收敛", lang)
		}
		want = call(a, path, sa, nil, 200)
		if !slices.Equal(want.Heads, []string{merge}) || !reflect.DeepEqual(want.Rows[0].Source, src) || !reflect.DeepEqual(want.Rows, call(b, path, sb, nil, 200).Rows) {
			t.Fatal("语言版本不同步", lang)
		}
	}
	adapter := newPracticeAdapter(t, a.st)
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		archive, err := adapter.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		records, err := adapter.ExportAll(archive, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		slices.Reverse(records)
		d := newPracticeDevice(t, "lab-"+purpose, be)
		if _, err = newPracticeAdapter(t, d.st).RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		actual := call(d, path, call(d, "lab", "", nil, 200).Scope, nil, 200)
		if !reflect.DeepEqual(actual.Rows, want.Rows) || !slices.Equal(actual.Heads, want.Heads) || actual.Missing {
			t.Fatal("恢复版本、文件或评阅不一致", purpose)
		}
	}
}

// TestPracticeResearch 接收测试上下文 t，无返回值。模拟来源停用、离线并发归档与复述、幂等写入和逆序还原，发现数据丢失或回环即失败。
func TestPracticeResearch(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "research-a", be), newPracticeDevice(t, "research-b", be)
	call, run := sourceHarness(t)
	const path = "research"
	sa, sb := call(a, path, "", nil, 200).Scope, call(b, path, "", nil, 200).Scope
	id := uuid.NewString()
	task := domain.ResearchInput{ID: id, Root: id, Kind: "task", Task: &domain.ResearchTask{Title: "写入路径", Steps: []domain.TraceStep{{Symbol: "start"}, {Symbol: "writeValue", Flow: "更新键值"}}}}
	call(a, path+"/trace", sa, map[string]any{"repo": uuid.NewString()}, 409)
	call(a, path, "", task, 403)
	call(a, path, sa, task, 200)
	call(a, path, sa, task, 200)
	task.Task.Title = "覆盖"
	call(a, path, sa, task, 409)
	run(a, b)
	note := domain.ResearchInput{ID: uuid.NewString(), Root: id, Kind: "note", Text: "提交后更新", Witness: "观察到一次写入"}
	archive := domain.ResearchInput{ID: uuid.NewString(), Root: id, Kind: "archive"}
	answer := domain.ResearchInput{ID: uuid.NewString(), Root: id, Kind: "recall", Text: "遗漏分支", Order: []string{"start"}}
	call(a, path, sa, note, 200)
	call(a, path, sa, archive, 200)
	call(a, path, sa, answer, 409)
	call(b, path, sb, answer, 200)
	if run(b, a, b, a) != 0 || run(b) != 0 {
		t.Fatal("离线研究未收敛")
	}
	for _, d := range []*testDevice{a, b} {
		row := call(d, path, "", nil, 200).Research[id]
		if row == nil || !row.Archived || row.Visibility != archive.ID || len(row.History) != 2 || row.Task.Title != "写入路径" {
			t.Fatal("归档丢失并发历史", row)
		}
	}
	restore := map[string]string{"kind": "restore", "id": uuid.NewString(), "root": id}
	call(b, path, sb, restore, 409)
	restore["visibility"] = archive.ID
	call(b, path, sb, restore, 200)
	if run(b, a, b) != 0 || run(a) != 0 {
		t.Fatal("恢复操作反复上传")
	}
	want := call(a, path, "", nil, 200).Research
	if want[id].Archived || !reflect.DeepEqual(want, call(b, path, "", nil, 200).Research) {
		t.Fatal("两端可见状态不一致")
	}
	adapter := newPracticeAdapter(t, a.st)
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		archive, err := adapter.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		records, err := adapter.ExportAll(archive, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		slices.Reverse(records)
		d := newPracticeDevice(t, "research-"+purpose, be)
		if _, err = newPracticeAdapter(t, d.st).RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		got := call(d, path, "", nil, 200)
		if got.Missing || !reflect.DeepEqual(got.Research, want) {
			t.Fatal("研究记录恢复不一致", purpose)
		}
	}
}

// TestPracticeJobReview 接收临时测试上下文，无返回值。覆盖确认前字段限制、授权变化、同秒消息顺序、重复同步和两种归档恢复，越权或丢失即失败。
func TestPracticeJobReview(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "job-a", be), newPracticeDevice(t, "job-b", be)
	call, run := sourceHarness(t)
	const path = "interviews/job-review"
	scope := call(a, path, "", nil, 200).Scope
	id := uuid.NewString()
	cmd := map[string]any{"id": id, "role": "后端", "level": "高级", "mode": "技术", "style": "友好", "minutes": 10, "seconds": 0, "end": "主动停止",
		"turns":   []domain.JobTurn{{Topic: "技术", Prompt: "第一问", Answer: "第一答"}, {Topic: "追问", Prompt: "第二问", Answer: "第二答"}, {Topic: "语音", Prompt: "第三问", VoiceOnly: true}},
		"ratings": map[string]int{"表达结构": 3, "技术深度": 4, "证据与权衡": 2}, "next": "补充指标", "weak": []string{"可靠性"}, "sync": false, "backup": false}
	call(a, path, "", cmd, 403)
	cmd["resume"] = "未经授权的简历"
	call(a, path, scope, cmd, 400)
	delete(cmd, "resume")
	// 录音、未采用的转写草稿没有持久化通道。纯口述标记与实际正文互斥，不能借标记夹带私密回答。
	cmd["audio"] = "不应留存的录音"
	call(a, path, scope, cmd, 400)
	delete(cmd, "audio")
	turns := cmd["turns"].([]domain.JobTurn)
	turns[2].Answer = "未采用的草稿"
	call(a, path, scope, cmd, 400)
	turns[2].Answer = ""
	cards := []domain.JobCardDraft{{Turn: 1, Front: "面试候选一", Back: "第一份校对稿"}, {Turn: 1, Front: "面试候选二", Back: "口述后本人重写"}}
	cmd["cards"] = cards
	call(a, path, scope, cmd, 400)
	cards[1].Turn = 3
	call(a, path, scope, cmd, 200)
	call(a, path, scope, cmd, 200)
	cards[0].Front = "不能修改已保存候选"
	call(a, path, scope, cmd, 409)
	cards[0].Front = "面试候选一"
	cmd["next"] = "同号改写"
	call(a, path, scope, cmd, 409)
	cmd["next"] = "补充指标"
	// 架构推演与岗位面试共用本机授权，独立编号存储。缺项可保存，超界假设、跨工作区和同号改写不能落库。
	const designPath = "interviews/design-review"
	designID := uuid.NewString()
	plan := domain.DesignPlan{Version: 1, Notes: map[string]string{"scope": "订单查询推演", "outage": "关闭非核心请求"}, Inputs: map[string]float64{"daily": 86400, "read": 101, "price": 0}, Diagram: "flowchart LR\nA --> B", Positions: map[string]domain.DesignPoint{"A": {X: 100, Y: 120}}}
	design := map[string]any{"id": designID, "topic": "订单查询", "plan": plan, "sync": false, "backup": false}
	call(a, designPath, "", design, 403)
	call(a, designPath, scope, design, 400)
	plan.Inputs["read"] = 80
	call(a, designPath, scope, design, 200)
	call(a, designPath, scope, design, 200)
	plan.Inputs["daily"] = 1
	call(a, designPath, scope, design, 409)
	plan.Inputs["daily"] = 86400
	for _, action := range []string{"finish", "message", "save-note"} {
		call(a, "interviews/"+designID+"/"+action, scope, map[string]string{"content": "不应发送"}, 409)
	}
	adapter := newPracticeAdapter(t, a.st)
	// records 接收归档用途和预期授权状态，返回本次导出条目。每次重新读取本机授权，避免沿用上一次归档范围。
	records := func(purpose string, allowed bool) []syncer.ChangeRecord {
		t.Helper()
		archive := ctx
		var err error
		if purpose != "sync" {
			archive, err = adapter.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
			if err != nil {
				t.Fatal(err)
			}
		}
		rows, err := adapter.ExportAll(archive, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, r := range rows {
			if r.EntityType == "interview" || r.EntityType == "interview_msg" || r.EntityType == "card" && bytes.Contains(r.Payload, []byte("面试候选")) {
				n++
			}
			if !allowed && (bytes.Contains(r.Payload, []byte(id)) || bytes.Contains(r.Payload, []byte("第一答")) || bytes.Contains(r.Payload, []byte("校对稿"))) {
				t.Fatal("复盘越权导出", purpose)
			}
		}
		if allowed && n != 10 || !allowed && n != 0 {
			t.Fatal(purpose, n)
		}
		return rows
	}
	for _, purpose := range []string{"sync", "module_snapshot", "full_backup"} {
		records(purpose, false)
	}
	for _, d := range []*testDevice{a, b} {
		if err := d.st.PracticeStore().SavePracticeLocalSettings(practice.PracticeLocalSettings{InterviewSync: true}); err != nil {
			t.Fatal(err)
		}
	}
	call(a, path, scope, cmd, 409)
	call(a, designPath, scope, design, 409)
	cmd["sync"] = true
	call(a, path, scope, cmd, 200)
	records("sync", true)
	records("full_backup", false)
	if run(a, b, a, b) != 0 || run(a) != 0 {
		t.Fatal("岗位面试未收敛")
	}
	// check 接收恢复后的设备，无返回值。按原始轮次比对问题和回答，同一秒的多次写入也必须无损。
	check := func(d *testDevice) {
		t.Helper()
		arch, err := d.st.PracticeStore().GetPracticeInterview(designID)
		var restored domain.DesignPlan
		if err != nil || arch.Kind != "architecture" || json.Unmarshal([]byte(arch.Report), &restored) != nil || !reflect.DeepEqual(restored, plan) {
			t.Fatal("设计图、假设或预案丢失", err)
		}
		iv, err := d.st.PracticeStore().GetPracticeInterview(id)
		if err != nil || iv.Kind != "job" || iv.Status != "finished" || len(iv.Messages) != 6 || !slices.Equal(iv.WeakTags, []string{"可靠性"}) {
			t.Fatal("复盘不完整", err)
		}
		// 每轮至多一张，纯口述只携带本人主动重写的答案。合入及恢复不得转为自动复习或通用来源。
		pending, err := d.st.PracticeStore().ListPracticeCards("", "pending")
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, card := range pending {
			if card.SourceID == id {
				if card.SourceKind != "interview" || card.Status != "pending" || got[card.Front] != "" {
					t.Fatal("面试候选权限或唯一性异常")
				}
				got[card.Front] = card.Back
			}
		}
		if len(got) != 2 || got["面试候选一"] != "第一份校对稿" || got["面试候选二"] != "口述后本人重写" {
			t.Fatal("面试候选恢复不完整", got)
		}
		for i, text := range []string{"第一问", "第一答", "第二问", "第二答", "第三问", "本轮仅作语音练习，未保存录音或转写。"} {
			if !bytes.Contains([]byte(iv.Messages[i].Content), []byte(text)) {
				t.Fatal("问答次序不一致", i)
			}
		}
	}
	check(b)
	if err := a.st.PracticeStore().SavePracticeLocalSettings(practice.PracticeLocalSettings{InterviewBackup: true}); err != nil {
		t.Fatal(err)
	}
	records("sync", false)
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		rows := records(purpose, true)
		slices.Reverse(rows)
		d := newPracticeDevice(t, "job-"+purpose, be)
		if _, err := newPracticeAdapter(t, d.st).RestoreSnapshot(ctx, rows, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		check(d)
	}
}

// TestPracticeCacheProject 接收测试上下文，无返回值。只提供版本化公开消息样本，验证授权、失联、分支合并、重放和两种恢复；不启动容器。
func TestPracticeCacheProject(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "stage-a", be), newPracticeDevice(t, "stage-b", be)
	call, run := sourceHarness(t)
	sa, sb := call(a, "lab", "", nil, 200).Scope, call(b, "lab", "", nil, 200).Scope
	// 测试提供者只提供项目摘要及任务的公开 JSON，验证获取结果不夹带路径和另一项目的任务。
	bus := broker.New(func(string) bool { return true }, nil)
	for id, sample := range map[string]string{
		"projects.list.v1":       `{"projects":[{"id":"real-1","name":"临时名称","path":"私人路径"},{"id":"archived","archived":true}]}`,
		"projects.list_tasks.v1": `{"tasks":[{"project_id":"real-1","title":"临时需求","status":"open","work":{"acceptance":"读取一致"}},{"project_id":"other","title":"无关任务"}]}`,
	} {
		// 只读处理器接收调用者与原始查询，返回该能力自己的样本；不经授权不得触发任务查询。
		err := bus.Provide("projects", module.CapabilitySpec{ID: id, Title: "只读样本", Visibility: "public", Effect: "read"}, func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			if id == "projects.list_tasks.v1" && !bytes.Contains(raw, []byte("real-1")) {
				t.Fatal("没有限定项目")
			}
			return json.RawMessage(sample), nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	m := practice.Module{Store: a.st.PracticeStore(), Broker: bus, DraftOwner: func(*http.Request) string { return "reader" }}
	router := chi.NewRouter()
	m.Mount(router)
	// post 模拟设备甲主动授权的请求，返回原始响应。只有该路由具有项目能力，普通 call 模拟停用后的设备。
	post := func(path string, body any, status int) string {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "/practice/"+path, bytes.NewReader(data))
		req.Header.Set("X-Practice-Scope", sa)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatal(rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	post("lab/targets", map[string]any{"target": "real-1"}, 400)
	post("lab/targets", map[string]any{"target": "archived", "consent": true}, 409)
	res := post("lab/targets", map[string]any{"target": "real-1", "consent": true}, 200)
	if !strings.Contains(res, "读取一致") || strings.Contains(res, "无关任务") || strings.Contains(res, "私人路径") {
		t.Fatal(res)
	}
	id := uuid.NewString()
	course := domain.CacheCourse()
	src := domain.LabSource{Language: "go", Title: "缓存服务 · 架构复盘 · 独立", Files: []domain.LabFile{{Name: "main.go", Text: domain.CacheDriver}, {Name: "cache.go", Text: domain.CacheScaffold}}}
	var tasks []string
	for _, stage := range course {
		src.Cases = append(src.Cases, stage.Case)
		tasks = append(tasks, stage.Requirement)
	}
	src.Task = strings.Join(tasks, "\n")
	work := domain.CacheWork{Version: 1, Stage: 8, Mode: "独立", Target: "real-1", Reflection: "复盘甲"}
	cmd := map[string]any{"id": id, "project": id, "work": &work, "source": &src, "notes": "无运行成绩"}
	src.Cases[0].Check = false
	post("lab", cmd, 400)
	src.Cases[0].Check = true
	call(a, "lab", sa, cmd, 409)
	post("lab", cmd, 200)
	call(a, "lab", sa, cmd, 200)
	work.Reflection = "不可同号重写"
	call(a, "lab", sa, cmd, 409)
	run(a, b)
	left, right := uuid.NewString(), uuid.NewString()
	cmd["parents"] = []string{id}
	cmd["id"] = left
	work.Reflection = "失联保留"
	call(a, "lab", sa, cmd, 200)
	cmd["id"] = right
	work.Target = ""
	work.Reflection = "解除引用"
	call(b, "lab", sb, cmd, 200)
	if run(a, b, a, b) != 0 || run(a) != 0 {
		t.Fatal("实战分支未收敛")
	}
	heads := []string{left, right}
	slices.Sort(heads)
	cmd["parents"] = heads
	cmd["id"] = uuid.NewString()
	call(b, "lab", sb, cmd, 200)
	if run(b, a, b) != 0 || run(a) != 0 {
		t.Fatal("合并后重复上传")
	}
	// check 核对恢复设备的所有版本，无返回值。失效引用不能清除旧证据，手写复盘不能变成运行通过。
	check := func(d *testDevice) {
		rows, err := d.st.PracticeStore().LabRows(id, "")
		if err != nil || len(rows) != 4 || rows[0].Work.Target != "" || rows[3].Work.Target != "real-1" || !slices.Equal(rows[0].Parents, heads) || !reflect.DeepEqual(rows[0].Source, src) || rows[0].CacheAccepted() {
			t.Fatal("实战历史损坏", err)
		}
	}
	check(a)
	ad := newPracticeAdapter(t, a.st)
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		archive, err := ad.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := ad.ExportAll(archive, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if bytes.Contains(row.Payload, []byte("临时名称")) || bytes.Contains(row.Payload, []byte("读取一致")) {
				t.Fatal("项目临时数据进入归档")
			}
		}
		slices.Reverse(rows)
		d := newPracticeDevice(t, "stage-"+purpose, be)
		if _, err = newPracticeAdapter(t, d.st).RestoreSnapshot(ctx, rows, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		check(d)
	}
}

// TestPracticeLanguage 接收测试上下文，无返回值。两个工作区独立取词和作答，核对同步重放、归档与迟到记录、两种备份恢复及错误覆盖保护。
func TestPracticeLanguage(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "word-a", be), newPracticeDevice(t, "word-b", be)
	call, run := sourceHarness(t)
	sa, sb := call(a, "language", "", nil, 200).Scope, call(b, "language", "", nil, 200).Scope
	id := uuid.NewString()
	word := domain.LanguageEntry{ID: id, Root: id, Kind: "word", Word: "cache", Sentence: "Check the cache.", Source: "本地阅读 · 第 9 行", Meaning: "缓存"}
	call(a, "language", "another", word, 403)
	call(a, "language", sa, word, 200)
	call(a, "language", sa, word, 200)
	word.Meaning = "覆盖原义"
	call(a, "language", sa, word, 409)
	run(a, b)
	// 两端离线时独立保存，生词的操作号和句子均保持不变。修改标点、大小写不能视为新表达。
	left := domain.LanguageEntry{ID: uuid.NewString(), Root: id, Kind: "dictation", Answer: "Check a cache."}
	right := domain.LanguageEntry{ID: uuid.NewString(), Root: id, Kind: "writing", Answer: "CHECK the cache!"}
	call(a, "language", sa, left, 200)
	call(b, "language", sb, right, 409)
	right.Answer = "Our cache is small."
	call(b, "language", sb, right, 200)
	if run(a, b, a, b) != 0 || run(a) != 0 {
		t.Fatal("语言练习发生回环")
	}
	call(b, "language", sb, domain.LanguageEntry{ID: uuid.NewString(), Root: id, Kind: "archive"}, 200)
	left.ID = uuid.NewString()
	call(b, "language", sb, left, 409)
	call(a, "language", sa, left, 200)
	if run(b, a, b, a) != 0 || run(b) != 0 {
		t.Fatal("归档与离线记录未收敛")
	}
	// check 读取指定设备的学习自有记录，无返回值。同号重试不增加条数，归档不删除历史。
	check := func(d *testDevice) {
		rows, err := d.st.PracticeStore().LanguageRows(id, "")
		if err != nil || len(rows) != 5 {
			t.Fatal(err, rows)
		}
		if !slices.ContainsFunc(rows, func(e domain.LanguageEntry) bool { return e.Kind == "word" && e.Meaning == "缓存" }) {
			t.Fatal("原词条被覆盖")
		}
	}
	check(a)
	check(b)
	ad := newPracticeAdapter(t, a.st)
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		archive, err := ad.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := ad.ExportAll(archive, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		// 故意将原词条排在所有作答后，验证恢复过程不依赖实体到达顺序。
		for i, r := range rows {
			if r.EntityType == "language_entry" && r.EntityID == id {
				rows[i], rows[len(rows)-1] = rows[len(rows)-1], rows[i]
				break
			}
		}
		restored := newPracticeDevice(t, "word-"+purpose, be)
		if _, err = newPracticeAdapter(t, restored.st).RestoreSnapshot(ctx, rows, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		check(restored)
	}
}

// TestPracticeSubjectVersions 接收测试上下文，无返回值。模板分支、独立目标、训练及分项评价必须能在双端和两类归档中重建，否则中止。
func TestPracticeSubjectVersions(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "subject-a", be), newPracticeDevice(t, "subject-b", be)
	call, run := sourceHarness(t)
	sa, sb := call(a, "subjects", "", nil, 200).Scope, call(b, "subjects", "", nil, 200).Scope
	first := domain.SubjectStep{Name: "配方", Minutes: 15, Mode: "strict", Evidence: "写出常数项", Exercise: domain.Exercise{Kind: "blank", Prompt: "x²-6x+11=(x-3)²+c，求 c。", Key: "2", Hint: "展开平方", Reason: "11-9=2"}}
	second := first
	second.Name = "复核"
	second.Mode = "exam"
	plan := domain.SubjectPlan{Subject: "数学", Title: "二次函数", Criteria: "能独立配方", Minutes: 30, ReviewDays: 3, Rubric: []string{"推导", "准确"}, Steps: []domain.SubjectStep{first, second}}
	edition, goal, session, attempt := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	pack := map[string]any{"format": "practice-subject-v1", "plan": plan}
	call(a, "subjects?preview=1", sa, pack, 200)
	pack["script"] = "不允许的字段"
	call(a, "subjects?preview=1", sa, pack, 400)
	if rows := call(a, "subjects", "", nil, 200).Editions; rows == nil || len(rows) != 0 {
		t.Fatal("预检应保留空目录")
	}
	save := map[string]any{"action": "save", "id": edition, "plan": plan, "tags": []string{"代数"}}
	call(a, "subjects", "wrong", save, 403)
	call(a, "subjects", sa, save, 200)
	call(a, "subjects", sa, save, 200)
	learn := map[string]any{"action": "learn", "id": goal, "edition": edition, "title": "练习配方", "minutes": 30}
	call(a, "subjects", sa, learn, 200)
	call(a, "subjects", sa, learn, 200)
	learn["id"] = uuid.NewString()
	call(a, "subjects", sa, learn, 200)
	practice := map[string]any{"action": "practice", "id": session, "goal": goal, "edition": edition, "index": 1}
	call(a, "subjects", sa, practice, 409)
	practice["index"] = 0
	call(a, "subjects", sa, practice, 200)
	call(a, "subjects", sa, practice, 200)
	answer := domain.DrillCommand{ID: attempt, Action: "submit", Base: session, Raw: "good", Answer: "2", Marks: []int{3}}
	call(a, "training", sa, answer, 409)
	answer.Marks = []int{3, 4}
	call(a, "training", sa, answer, 200)
	run(a, b)
	// 两端从同一版分别收藏和归档。任何一端都不能自动迁移已开课目标或删除另一端的版本。
	call(a, "subjects", sa, map[string]any{"action": "save", "id": uuid.NewString(), "parent": edition, "plan": plan, "favorite": true}, 200)
	call(b, "subjects", sb, map[string]any{"action": "save", "id": uuid.NewString(), "parent": edition, "plan": plan, "archived": true}, 200)
	if run(a, b, a, b) != 0 || run(a) != 0 {
		t.Fatal("学科模板同步回环")
	}
	// check 接收待核对设备，无返回值。核验原始版本、两条分支和两次独立学习，缺失或串用证据立即失败。
	check := func(d *testDevice) {
		t.Helper()
		report := call(d, "subjects", "", nil, 200)
		if len(report.Editions) != 3 || len(report.Runs) != 2 {
			t.Fatalf("版本或实例丢失 %+v", report)
		}
		for _, r := range report.Runs {
			if len(r.Steps) != 2 {
				t.Fatal("未还原训练流程")
			}
			s := r.Steps[0]
			if r.ID == goal {
				if s.Count != 1 || s.Last != attempt || !slices.Equal(s.Marks, answer.Marks) || s.Due <= 0 || r.Steps[1].Reason != "" {
					t.Fatal("提交与解锁不一致", r)
				}
			} else if s.Count != 0 || len(s.Marks) > 0 || r.Steps[1].Reason == "" {
				t.Fatal("进度未隔离", r)
			}
		}
		board, err := d.st.PracticeStore().DrillBoard()
		item := board.Attempts[attempt]
		if err != nil || item == nil || !item.Previewed || !slices.Equal(item.Rubric, plan.Rubric) || !slices.Equal(item.Marks, answer.Marks) {
			t.Fatal("首练资格或分项记录异常", item, err)
		}
	}
	check(a)
	check(b)
	ad := newPracticeAdapter(t, a.st)
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		archive, err := ad.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := ad.ExportAll(archive, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		slices.Reverse(rows)
		restored := newPracticeDevice(t, "subject-"+purpose, be)
		if _, err = newPracticeAdapter(t, restored.st).RestoreSnapshot(ctx, rows, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		check(restored)
	}
	// 归档只影响后来的修订。继续原实例时首练限制应解除，考试要隐藏模板中的参考答案，并保留回到未交卷场次的入口。
	practice["id"] = uuid.NewString()
	call(a, "subjects", sa, practice, 200)
	answer.ID = uuid.NewString()
	answer.Base = practice["id"].(string)
	call(a, "training", sa, answer, 200)
	if item := call(a, "training", "", nil, 200).Attempts[answer.ID]; item == nil || item.Previewed {
		t.Fatal("同一题的独立再练仍受首练限制")
	}
	practice["id"] = uuid.NewString()
	practice["index"] = 1
	call(a, "subjects", sa, practice, 200)
	during := call(a, "subjects", "", nil, 200)
	if len(during.Editions) != 0 || !slices.ContainsFunc(during.Runs, func(r subjectRunReport) bool {
		return r.ID == goal && len(r.Steps) > 1 && slices.Contains(r.Steps[1].Open, practice["id"].(string))
	}) {
		t.Fatal("考试期间泄题或出现无法恢复的场次")
	}

}

// TestPracticeLibraryVersions 接收测试上下文，无业务返回。通过实际授权、双端并发与逆序归档核对版本、场次、作答及本机专属内容。
func TestPracticeLibraryVersions(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "library-a", be), newPracticeDevice(t, "library-b", be)
	call, run := sourceHarness(t)
	sa, sb := call(a, "library", "", nil, 200).Scope, call(b, "library", "", nil, 200).Scope
	// command 接收动作和父编号，返回明确关闭两项敏感授权的命令。新编号区分独立的学习场次。
	command := func(action, parent string) map[string]any {
		return map[string]any{"id": uuid.NewString(), "action": action, "parent": parent, "sync": false, "backup": false}
	}
	c := domain.LibraryContent{Title: "验证方法", Kind: "course", Units: []domain.LibraryUnit{{Prompt: "如何复核？", Reference: "代入原式。"}}}
	pack := c.Pack()
	call(a, "library?op=preview", sa, pack, 200)
	pack.Content.Title = "修改过的标题"
	call(a, "library?op=preview", sa, pack, 409)
	call(a, "library?op=export", sa, c, 200)
	save := command("save", "")
	save["content"] = c
	root := save["id"].(string)
	call(a, "library", "错误账号", save, 403)
	call(a, "library", sa, save, 200)
	call(a, "library", sa, save, 200)
	start := command("start", root)
	call(a, "library", sa, start, 200)
	run(a, b)
	for _, dev := range []struct {
		d       *testDevice
		scope   string
		archive bool
	}{{a, sa, false}, {b, sb, true}} {
		fork := command("save", root)
		fork["content"] = c
		fork["favorite"] = !dev.archive
		fork["archived"] = dev.archive
		call(dev.d, "library", dev.scope, fork, 200)
		answer := command("recall", start["id"].(string))
		answer["answer"] = "我的复述" + dev.scope
		answer["grade"] = 3
		answer["position"] = 1
		call(dev.d, "library", dev.scope, answer, 409)
		answer["position"] = 0
		call(dev.d, "library", dev.scope, answer, 200)
		call(dev.d, "library", dev.scope, answer, 200)
	}
	if run(a, b, a, b) != 0 || run(a) != 0 {
		t.Fatal("双端私有库出现同步回环")
	}
	// check 接收设备和敏感记录期望数，无返回值。保留双方同一单元的复述和两个版本，不能按最新时间覆盖。
	check := func(d *testDevice, wantPrivate int) {
		t.Helper()
		rows, err := d.st.PracticeStore().LibraryRows("")
		if err != nil {
			t.Fatal(err)
		}
		n, replies, versions := 0, 0, 0
		for _, r := range rows {
			if r.Private() {
				n++
				continue
			}
			if r.Action == "recall" && r.Parent == start["id"] {
				replies++
			}
			if r.Action == "save" && r.Parent == root {
				versions++
			}
		}
		if len(rows) != 6+wantPrivate || n != wantPrivate || replies != 2 || versions != 2 {
			t.Fatal("记录数量错误", len(rows), n, replies, versions)
		}
	}
	check(a, 0)
	check(b, 0)
	private := command("save", "")
	secret := c
	secret.Kind = "interview"
	secret.Title = "私人面试回答"
	private["content"] = secret
	call(a, "library", sa, private, 200)
	leak := command("save", private["id"].(string))
	leak["content"] = c
	call(a, "library", sa, leak, 409)
	study := command("start", private["id"].(string))
	call(a, "library", sa, study, 200)
	recall := command("recall", study["id"].(string))
	recall["answer"] = "私人面试复述"
	recall["grade"] = 4
	call(a, "library", sa, recall, 200)
	ad := newPracticeAdapter(t, a.st)
	if _, err := ad.ExportEntity(ctx, "library_record", recall["id"].(string), syncer.ExportOpts{}); err == nil {
		t.Fatal("单条导出绕过许可")
	}
	// archive 接收用途和授权，返回核验过的记录。同步与备份互不推导，连场次及私人编号也不可泄露。
	archive := func(purpose string, allowed bool) []syncer.ChangeRecord {
		t.Helper()
		frozen := ctx
		var err error
		if purpose != "sync" {
			frozen, err = ad.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
			if err != nil {
				t.Fatal(err)
			}
		}
		records, err := ad.ExportAll(frozen, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, r := range records {
			if r.EntityType == "library_record" {
				count++
			}
			if !allowed && (bytes.Contains(r.Payload, []byte("私人面试")) || bytes.Contains(r.Payload, []byte(private["id"].(string)))) {
				t.Fatal("私有库越权", purpose)
			}
		}
		if !allowed && count != 6 || allowed && count != 9 {
			t.Fatal(purpose, count)
		}
		slices.Reverse(records)
		return records
	}
	archive("sync", false)
	limited := archive("module_snapshot", false)
	if _, err := ad.RestoreSnapshot(ctx, limited, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	check(a, 3)
	for _, d := range []*testDevice{a, b} {
		if err := d.st.PracticeStore().SavePracticeLocalSettings(practice.PracticeLocalSettings{InterviewSync: true}); err != nil {
			t.Fatal(err)
		}
	}
	call(a, "library", sa, recall, 409)
	archive("sync", true)
	archive("full_backup", false)
	if run(a, b, a, b) != 0 || run(a) != 0 {
		t.Fatal("授权变化后私有库未收敛")
	}
	check(b, 3)
	if err := a.st.PracticeStore().SavePracticeLocalSettings(practice.PracticeLocalSettings{InterviewBackup: true}); err != nil {
		t.Fatal(err)
	}
	archive("sync", false)
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		rows := archive(purpose, true)
		restored := newPracticeDevice(t, "library-"+purpose, be)
		if _, err := newPracticeAdapter(t, restored.st).RestoreSnapshot(ctx, rows, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		check(restored, 3)
	}
}

// TestPracticeGrowthArchive 接收测试上下文，无返回值。两台隔离设备分别整理不同活动，验证过期预览、真实删除、偏好及两种备份，不触及本人数据。
func TestPracticeGrowthArchive(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "growth-a", be), newPracticeDevice(t, "growth-b", be)
	call, run := sourceHarness(t)
	sa, sb := call(a, "growth", "", nil, 200).Scope, call(b, "growth", "", nil, 200).Scope
	base := time.Now().UTC().Add(-time.Hour)
	st := a.st.PracticeStore()
	// create 接收代码和相对秒数，返回临时作答编号。显式时间保证跨年测试也能核对首末顺序。
	create := func(code string, n int) string {
		v, err := st.CreatePracticeAttempt(practice.PracticeAttempt{Slug: "two-sum", Grade: "good", Code: code, FinishedAt: base.Add(time.Duration(n) * time.Second)})
		if err != nil {
			t.Fatal(err)
		}
		return v.ID
	}
	first := create("机密代码一", 0)
	create("机密代码二", 1)
	filter := domain.GrowthScope{From: "1970-01-01", To: "9999-12-31", Kind: "attempt"}
	query := map[string]any{"action": "query", "filter": filter}
	page := call(a, "growth", sa, query, 200)
	if len(page.Growth) != 2 || page.Rhythm == nil {
		t.Fatal("未载入首末作答或激励", page.Growth)
	}
	cmd := map[string]any{"action": "compare", "filter": filter, "group": page.Growth[0].Group}
	call(a, "growth", "其他工作区", cmd, 403)
	pair := call(a, "growth", sa, cmd, 200)
	if pair.First.Text != "机密代码一" || pair.Latest.Text != "机密代码二" {
		t.Fatal("首末作答错配")
	}
	cmd = map[string]any{"action": "preview", "filter": filter, "mode": "attempts"}
	preview := call(a, "growth", sa, cmd, 200)
	create("机密代码三", 2)
	cmd["action"] = "remove"
	cmd["token"] = preview.Token
	call(a, "growth", sa, cmd, 409)
	if err := st.SavePracticeSettings(practice.PracticeSettings{WeeklyDays: 5, RestDays: 65, HideStreak: true}); err != nil {
		t.Fatal(err)
	}
	run(a, b)
	// remove 接收设备、身份、范围及操作类型，无返回值。必须先取得预览，确认后旧凭据不能重复使用。
	remove := func(d *testDevice, scope string, f domain.GrowthScope, mode string) {
		c := map[string]any{"action": "preview", "filter": f, "mode": mode}
		p := call(d, "growth", scope, c, 200)
		if p.Token == "" {
			t.Fatal("缺少预览凭据")
		}
		c["action"] = "remove"
		c["token"] = p.Token
		call(d, "growth", scope, c, 200)
		call(d, "growth", scope, c, 409)
	}
	for i, d := range []*testDevice{a, b} {
		scope := []string{sa, sb}[i]
		p := call(d, "growth", scope, query, 200)
		if len(p.Growth) != 3 || p.Rhythm != nil {
			t.Fatal("偏好或原记录不一致", i, p.Growth)
		}
		f := filter
		f.Key = p.Growth[i].Key
		remove(d, scope, f, "archive")
	}
	if run(a, b, a, b) != 0 || run(a) != 0 {
		t.Fatal("离线移除未收敛")
	}
	if len(call(a, "growth", sa, query, 200).Growth) != 1 {
		t.Fatal("移除标记丢失")
	}
	remove(a, sa, filter, "attempts")
	if run(a, b, a, b) != 0 || run(a) != 0 {
		t.Fatal("原记录删除回环")
	}
	// verify 接收设备，检查档案与原库是否各自按适用范围恢复。任何缺失均中止测试。
	verify := func(d *testDevice) {
		t.Helper()
		scope := call(d, "growth", "", nil, 200).Scope
		if len(call(d, "growth", scope, query, 200).Growth) != 0 {
			t.Fatal("已移除记录再次出现")
		}
		rows, err := d.st.PracticeStore().ListPracticeAttempts("")
		if err != nil || len(rows) != 2 || rows[0].ID == first || rows[1].ID == first {
			t.Fatal("算法删除影响了档案以外的作答", err, rows)
		}
		cfg, err := d.st.PracticeStore().GetPracticeSettings()
		if err != nil || !cfg.HideStreak || cfg.RestDays != 65 || cfg.WeeklyDays != 5 {
			t.Fatal("偏好未恢复", err, cfg)
		}
	}
	verify(b)
	ad := newPracticeAdapter(t, a.st)
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		frozen, err := ad.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if err != nil {
			t.Fatal(err)
		}
		records, err := ad.ExportAll(frozen, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		slices.Reverse(records)
		restored := newPracticeDevice(t, "growth-"+purpose, be)
		if _, err = newPracticeAdapter(t, restored.st).RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
			t.Fatal(err)
		}
		verify(restored)
	}
}

// TestPracticeSharedPackages 接收测试上下文，无返回值。两台设备真实导入六类正文，检查原子提交、重试、异地撤销及两种备份，失败即停止。
func TestPracticeSharedPackages(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "pack-a", be), newPracticeDevice(t, "pack-b", be)
	call, run := sourceHarness(t)
	sa, sb := call(a, "share", "", nil, 200).Scope, call(b, "share", "", nil, 200).Scope
	exercise := domain.Exercise{Kind: "blank", Prompt: "分享包独立题：5+3", Key: "8", Hint: "相加", Reason: "算术"}
	step := domain.SubjectStep{Name: "推导", Minutes: 15, Mode: "strict", Evidence: "说明依据", Exercise: exercise}
	plan := domain.SubjectPlan{Subject: "数学", Title: "分享学科", Criteria: "能独立计算", Minutes: 15, ReviewDays: 3, Rubric: []string{"准确"}, Steps: []domain.SubjectStep{step}}
	content := domain.LibraryContent{Title: "验证方法", Kind: "course", Units: []domain.LibraryUnit{{Prompt: "如何复核？", Reference: "代入原式。"}}}
	route := domain.PublicRouteOf(domain.Goal{Title: "分享路线", Subject: "中文", Minutes: 12, Criteria: "可复述", Status: "active", Nodes: []domain.Node{{ID: "x", Title: "先读", Minutes: 4, Concept: "主题", ConceptID: "topic"}, {ID: "y", Title: "再说", Minutes: 8, Requires: []string{"x"}}}})
	material := domain.MaterialState{Material: uuid.NewString(), Value: domain.MaterialValue{Title: "分享书目", Source: domain.MaterialSource{Format: "book", Page: 34}}}.PublicEntry(false)
	card := domain.PortableCard{Kind: "qa", Front: "分享问题", Back: "分享答案", Tags: []string{"计算"}}
	items := []domain.ShareItem{{Kind: "exercise", Exercise: &exercise}, {Kind: "library", Library: &content}, {Kind: "subject", Subject: &plan}, {Kind: "route", Route: &route}, {Kind: "material", Material: &material}, {Kind: "card", Card: &card}}
	for n := range items {
		items[n] = items[n].Identified()
	}
	raw, err := json.Marshal(domain.NewSharePack(items))
	if err != nil {
		t.Fatal(err)
	}
	cmd := map[string]any{"action": "preview", "deck": practice.DefaultPracticeDeckID, "document": string(raw)}
	call(a, "share", "wrong", cmd, 403)
	for _, bad := range []string{string(raw) + "{}", strings.Replace(string(raw), "分享问题", "篡改", 1), strings.Replace(string(raw), `"items":`, `"items":[],"items":`, 1), strings.Replace(string(raw), `"attachments":[]`, `"attachments":["../private"]`, 1)} {
		code := 409
		if strings.HasSuffix(bad, "{}") || strings.Contains(bad, `"items":[]`) {
			code = 400
		}
		call(a, "share", sa, map[string]any{"action": "preview", "document": bad}, code)
	}
	view := call(a, "share", sa, cmd, 200).Share.Review
	var decisions []domain.ShareChoice
	for _, r := range view.Rows {
		if r.Status != "new" {
			t.Fatal(r)
		}
		decisions = append(decisions, domain.ShareChoice{Key: r.Key, Mode: "copy"})
	}
	cmd["action"] = "import"
	cmd["choices"] = decisions
	cmd["token"] = "expired"
	call(a, "share", sa, cmd, 409)
	if len(call(a, "share", "", nil, 200).Receipts) != 0 {
		t.Fatal("预检写入了回执")
	}
	cmd["token"] = view.Token
	result := call(a, "share", sa, cmd, 200).Share
	if result.Receipt == nil || result.Receipt.Count != 6 || len(result.Receipt.Refs) != 6 {
		t.Fatal(result)
	}
	if !call(a, "share", sa, cmd, 200).Share.Replayed {
		t.Fatal("中断重试重复写入")
	}
	// 第二台离线提交相同决定，第三台只接收同步。三端均须保留同一组保护点且后续上传为空。
	c := newPracticeDevice(t, "pack-c", be)
	if remote := call(b, "share", sb, cmd, 200).Share; remote.Replayed || !reflect.DeepEqual(remote.Receipt, result.Receipt) {
		t.Fatal("离线导入未生成同一保护点")
	}
	if run(a, b, a, b, c) < 1 || run(a, b, c) != 0 || run(a) != 0 || run(b) != 0 {
		t.Fatal("导入未收敛")
	}
	// verify 接收设备及期望保护点数，检查所有引用和已撤销内容，失败终止，无返回值。
	verify := func(d *testDevice, n int) {
		t.Helper()
		state := call(d, "share", "", nil, 200)
		if len(state.Receipts) != n {
			t.Fatal("保护点数", len(state.Receipts))
		}
		var selected []string
		for _, r := range state.Sources {
			if strings.HasPrefix(r.Title, "分享") || r.Title == content.Title {
				selected = append(selected, r.Key)
			}
		}
		if n == 2 {
			if len(selected) != 0 {
				t.Fatal("撤销后仍可选", selected)
			}
			return
		}
		if len(selected) != 6 {
			t.Fatal("缺少分享源", state.Sources)
		}
		doc := call(d, "share", state.Scope, map[string]any{"action": "export", "selected": selected}, 200).Document
		if strings.Contains(doc, `"page":34`) || strings.Contains(doc, result.Receipt.ID) {
			t.Fatal("包含私人定位或保护点")
		}
		v := call(d, "share", state.Scope, map[string]any{"action": "preview", "document": doc, "deck": practice.DefaultPracticeDeckID}, 200).Share.Review
		for _, r := range v.Rows {
			if r.Status == "new" {
				t.Fatal("导回后重复创建", r)
			}
		}
	}
	verify(b, 1)
	verify(c, 1)
	undo := map[string]any{"action": "undo", "receipt": result.Receipt.ID}
	for _, purpose := range []string{"module_snapshot", "full_backup"} {
		ad := newPracticeAdapter(t, a.st)
		frozen, e := ad.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
		if e != nil {
			t.Fatal(e)
		}
		records, e := ad.ExportAll(frozen, syncer.ExportOpts{})
		if e != nil {
			t.Fatal(e)
		}
		slices.Reverse(records)
		restored := newPracticeDevice(t, "share-"+purpose, be)
		// 模拟传播中只缺题外的模板根。不能先清空本机再发现保护点残缺，失败后完整归档仍能恢复。
		var incomplete []syncer.ChangeRecord
		for _, record := range records {
			if record.EntityID != domain.ShareRoot("subject", items[2].Key) {
				incomplete = append(incomplete, record)
			}
		}
		if _, e = newPracticeAdapter(t, restored.st).RestoreSnapshot(ctx, incomplete, syncer.ApplyOpts{}); e == nil {
			t.Fatal("接受了缺少学科根的分享归档")
		}
		if _, e = newPracticeAdapter(t, restored.st).RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); e != nil {
			t.Fatal(e)
		}
		verify(restored, 1)
		// 先在已还原设备上开练，再尝试整包撤销。前面已生成的路线和书目逆操作也必须随事务回滚。
		scope := call(restored, "library", "", nil, 200).Scope
		call(restored, "library", scope, map[string]any{"action": "start", "id": uuid.NewString(), "parent": domain.ShareRoot("library", items[1].Key), "sync": false, "backup": false}, 200)
		call(restored, "share", scope, undo, 409)
		verify(restored, 1)
	}
	call(b, "share", sb, undo, 200)
	if !call(b, "share", sb, undo, 200).Share.Replayed {
		t.Fatal("撤销重试未识别")
	}
	if run(b, a, b, a) != 0 || run(b) != 0 {
		t.Fatal("撤销回环")
	}
	verify(a, 2)
	if !call(a, "share", sa, cmd, 200).Share.Replayed {
		t.Fatal("重试复活被撤销的导入")
	}
}
