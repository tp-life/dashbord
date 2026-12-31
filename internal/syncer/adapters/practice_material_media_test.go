// 媒体资料同步验收。模拟两台独立设备，使用虚构的文件版本和时间区间，不读取真实文件或借用媒体提供方的私有存储。
package adapters_test

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// TestPracticeMaterialMedia 接收测试上下文，无返回值。验证跨端定位、引用回执、离线竞争与两种备份还原，出现多写、误覆盖或回环立即失败。
func TestPracticeMaterialMedia(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "media-a", be), newPracticeDevice(t, "media-b", be)
	call, run := sourceHarness(t)
	scope := call(a, "materials?protect=1", "", nil, 200).Access.Scope
	other := call(b, "materials?protect=1", "", nil, 200).Access.Scope
	// read 接收单台设备，返回资料及完整历史，投影异常立即停止。各次写事务和同步均已返回，顺序读不需要另加锁。
	read := func(d *testDevice) domain.MaterialState {
		t.Helper()
		view, err := application.ReadMaterials(d.st.PracticeStore())
		if err != nil || len(view.Items) != 1 {
			t.Fatal("媒体资料投影异常", err)
		}
		return view.Items[0]
	}
	id := uuid.NewString()
	version := strings.Repeat("a", 64)
	cmd := domain.MaterialCommand{ID: id, Material: id, Value: domain.MaterialValue{
		Title: "音视频课程", Source: domain.MaterialSource{Format: "course", StartMS: 5000, EndMS: 80000},
		Progress: domain.MaterialProgress{State: "new"},
	}}
	// 首次登记沿用旧协议，零值不得产生虚构版本。重复导出要与历史摘要兼容。
	raw, err := json.Marshal(cmd)
	if err != nil || strings.Contains(string(raw), `"point"`) || strings.Contains(string(raw), `"outline"`) {
		t.Fatal("普通资料编码发生改变", err)
	}
	call(a, "materials", "", cmd, 200)
	cmd.ID, cmd.Parents = uuid.NewString(), []string{id}
	cmd.Value.Outline = &domain.MediaOutline{Version: version, Chapters: []domain.MediaChapter{
		{ID: "unit1", Title: "复述练习", StartMS: 60000, EndMS: 61000},
		{ID: "unit2", Title: "后续内容", StartMS: 61000, EndMS: 80000},
	}}
	cmd.Value.Progress = domain.MaterialProgress{State: "reading", Point: domain.PlaybackPoint{AtMS: 60250, Version: version, Note: "听写难点"}}
	call(a, "materials", "", cmd, 403)
	call(a, "materials", other, cmd, 403)
	call(a, "materials", scope, cmd, 200)
	call(a, "materials", scope, cmd, 200)
	clip := domain.MediaClip{Version: version, Chapter: "unit1", StartMS: 60000, EndMS: 61000, Track: strings.Repeat("b", 64), Cue: 61}
	card := domain.MaterialCardDraft{ID: uuid.NewString(), Material: id, Parents: []string{cmd.ID}, Deck: "default", Front: "如何理解这一段？", Back: "独立复述", Clip: clip}
	call(a, "materials/card", "", card, 403)
	call(a, "materials/card", other, card, 403)
	// 用户不能通过篡改范围、版本或段号绕过引用范围，任何失败都不得残留卡片或修订。
	for _, bad := range []domain.MediaClip{
		{Version: version, Chapter: "unit2", StartMS: 60000, EndMS: 61000},
		{Version: version, Chapter: "unit1", StartMS: 60000, EndMS: 61001},
		{Version: version, Chapter: "gone", StartMS: 60000, EndMS: 61000},
		{Version: version, StartMS: 1, EndMS: 6000}, {Version: version, StartMS: 6000, EndMS: 80001},
		{Version: version, StartMS: 6000, EndMS: 6000}, {Version: version, StartMS: 6000, EndMS: 8000, Cue: 61},
		{Version: strings.Repeat("d", 64), StartMS: 6000, EndMS: 8000},
	} {
		rejected := card
		rejected.Clip = bad
		call(a, "materials/card", scope, rejected, 409)
	}
	call(a, "materials/card", scope, card, 200)
	call(a, "materials/card", scope, card, 200)
	card.Clip.Cue++
	call(a, "materials/card", scope, card, 409)
	card.ID = uuid.NewString()
	call(a, "materials/card", scope, card, 409)
	if run(a, b, a, b) != 0 || !reflect.DeepEqual(read(a), read(b)) {
		t.Fatal("片段首次同步异常")
	}
	base := read(b)
	if len(base.History) != 3 || len(base.Citations) != 1 || base.Value.Progress.Point != cmd.Value.Progress.Point {
		t.Fatal("重复写入或未同步停点", base)
	}
	// 在同一选区发布一道训练题。完整原件由浏览器保管，服务端只检查工作区、版本、范围和互斥的定位方式。
	q := domain.DrillCommand{Action: "exercise", ID: uuid.NewString(), Exercise: &domain.Exercise{Kind: "blank", Prompt: "片段中的起始序号是多少？", Key: "61", Hint: "看位置", Reason: "第六十一句"},
		Variation: &domain.Variation{Origin: id, Head: base.Heads[0], Step: "数据", Difficulty: "基础", Minutes: 2, Reading: &domain.ReadingLines{Clip: clip}}}
	call(a, "training", "", q, 403)
	q.Variation.Reading.From = 1
	call(a, "training", scope, q, 409)
	q.Variation.Reading.From = 0
	q.Variation.Reading.Clip.EndMS = 80001
	call(a, "training", scope, q, 409)
	q.Variation.Reading.Clip = clip
	call(a, "training", scope, q, 200)
	call(a, "training", scope, q, 200)
	if run(a, b, a, b) != 0 || call(b, "training", "", nil, 200).Refs[q.ID].Status != "current" {
		t.Fatal("片段训练题未同步")
	}
	// 同一父版本被两端离线修改。回听会主动向前移动，取较大时间或较新时钟都会丢失另一端笔记。
	cmd.ID, cmd.Parents = uuid.NewString(), base.Heads
	cmd.Value.Progress.Point.AtMS, cmd.Value.Progress.Point.Note = 59000, "重新听上一句"
	call(b, "materials", other, cmd, 200)
	cmd.ID = uuid.NewString()
	cmd.Value.Progress.Point.AtMS, cmd.Value.Progress.Point.Note = 70000, "下一章"
	call(a, "materials", scope, cmd, 200)
	if run(b, a, b, a) != 0 || !reflect.DeepEqual(read(a), read(b)) {
		t.Fatal("离线停点未收敛")
	}
	conflict := read(a)
	if conflict.Status != "conflict" || len(conflict.Heads) != 2 {
		t.Fatal("个人进度被静默覆盖")
	}
	cmd.ID, cmd.Parents = uuid.NewString(), conflict.Heads
	cmd.Value.Progress.Point = domain.PlaybackPoint{}
	call(b, "materials", other, cmd, 200)
	if run(b, a, b, a) != 0 || !reflect.DeepEqual(read(a), read(b)) {
		t.Fatal("清除停点后产生同步回环")
	}
	want := read(a)
	if want.Status != "active" || want.Value.Progress.Point != (domain.PlaybackPoint{}) || !slices.ContainsFunc(want.History, func(r domain.MaterialRevision) bool {
		// 历史判断接收单条修订，返回原片段定位是否仍完整。清除个人进度不得顺带解除卡片引用。
		return r.Citation != nil && r.Citation.Clip == clip
	}) {
		t.Fatal("清除停点影响了卡片引用")
	}
	// 清除停点后仍能独立作答。发布者已经见过答案，跨设备提交也须记为辅助且不能改写观看进度。
	start := domain.DrillCommand{ID: uuid.NewString(), Action: "start", Set: &domain.DrillSet{Title: "片段自测", Mode: "strict", Scene: "音视频学习", Items: []string{q.ID}}}
	call(b, "training", other, start, 200)
	answer := domain.DrillCommand{ID: uuid.NewString(), Action: "submit", Base: start.ID, Answer: "61", Raw: "good"}
	call(b, "training", other, answer, 200)
	if run(b, a, b, a) != 0 || !reflect.DeepEqual(read(a), want) {
		t.Fatal("提交自测改变了观看进度或导致回环")
	}
	// check 接收验收设备，验证正式题、定位与辅助证据均保留，无返回值，任一缺失即中止。
	check := func(d *testDevice) {
		t.Helper()
		board := call(d, "training", "", nil, 200)
		attempt := board.Attempts[answer.ID]
		if attempt == nil || !attempt.Previewed || attempt.Status != "assisted" || !reflect.DeepEqual(attempt.Question.Variation, q.Variation) || board.Refs[q.ID].Status != "changed" {
			t.Fatal("片段题定位或首练辅助记录丢失", attempt, board.Refs)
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
		// 倒序还原，验证片段引用可以先于父修订到达，恢复后的设备不需要本机文件才能复习卡片。
		slices.Reverse(records)
		d := newPracticeDevice(t, "media-"+purpose, be)
		if _, err = newPracticeAdapter(t, d.st).RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil || !reflect.DeepEqual(read(d), want) {
			t.Fatal("恢复丢失片段或历史", purpose, err)
		}
		check(d)
		cards, err := d.st.PracticeStore().ListPracticeCards("", "")
		if err != nil || len(cards) != 1 || cards[0].Back != card.Back {
			t.Fatal("恢复未保留唯一卡片", purpose, err)
		}
	}
}

// TestPracticeMaterialMediaOutline 接收测试上下文，无返回值。验证无停点课程的目录权限、改版保护与双设备离线校时。
// 两端分别提交本地事务后再交换修订，确保测试不会依赖写锁获取顺序或某台设备的系统时钟。
func TestPracticeMaterialMediaOutline(t *testing.T) {
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "outline-a", be), newPracticeDevice(t, "outline-b", be)
	call, run := sourceHarness(t)
	sa, sb := call(a, "materials?protect=1", "", nil, 200).Access.Scope, call(b, "materials?protect=1", "", nil, 200).Access.Scope
	// read 接收一台设备，返回课程聚合，无数据或投影失败时中止。读取在同步完成后进行，无需额外加锁。
	read := func(d *testDevice) domain.MaterialState {
		t.Helper()
		s, err := application.ReadMaterials(d.st.PracticeStore())
		if err != nil || len(s.Items) != 1 {
			t.Fatal("课程投影异常", err)
		}
		return s.Items[0]
	}
	version := strings.Repeat("e", 64)
	first := domain.MediaChapter{ID: "one", Title: "概览", StartMS: 500, EndMS: 1000}
	second := domain.MediaChapter{ID: "two", Title: "示范", StartMS: 1100, EndMS: 2000}
	id := uuid.NewString()
	cmd := domain.MaterialCommand{ID: id, Material: id, Value: domain.MaterialValue{Title: "课程", Progress: domain.MaterialProgress{State: "new"},
		Source:  domain.MaterialSource{Format: "video", StartMS: 500, EndMS: 2000},
		Outline: &domain.MediaOutline{Version: version, Chapters: []domain.MediaChapter{first, second}}}}
	call(a, "materials", "", cmd, 403)
	call(a, "materials", sb, cmd, 403)
	cmd.Value.Progress.Point = domain.PlaybackPoint{AtMS: 750, Version: strings.Repeat("b", 64)}
	call(a, "materials", sa, cmd, 409)
	cmd.Value.Progress.Point = domain.PlaybackPoint{}
	for _, bad := range []domain.MediaChapter{
		{ID: "one", Title: "重号", StartMS: 1000, EndMS: 2000},
		{ID: "two", Title: "重叠", StartMS: 999, EndMS: 2000},
		{ID: "two", Title: "越界", StartMS: 1000, EndMS: 2001},
	} {
		cmd.Value.Outline.Chapters[1] = bad
		call(a, "materials", sa, cmd, 409)
	}
	cmd.Value.Outline.Chapters[1] = second
	call(a, "materials", sa, cmd, 200)
	call(a, "materials", sa, cmd, 200)
	if run(a, b, a, b) != 0 || len(read(a).History) != 1 {
		t.Fatal("重复确认产生额外修订或回环")
	}
	cmd.ID, cmd.Parents = uuid.NewString(), []string{id}
	cmd.Value.Source.Edition = "新版"
	call(a, "materials", sa, cmd, 409)
	cmd.Value.Source.Edition = ""
	cmd.Value.Outline.Chapters[0].Title = "修订概览"
	call(a, "materials", sa, cmd, 200)
	cmd.ID = uuid.NewString()
	cmd.Value.Outline.Chapters[0] = first
	cmd.Value.Outline.Chapters[0].EndMS = 1090
	call(b, "materials", sb, cmd, 200)
	if run(b, a, b, a) != 0 || !reflect.DeepEqual(read(a), read(b)) {
		t.Fatal("两端目录未收敛")
	}
	base := read(a)
	if base.Status != "active" || base.Value.Outline.Chapters[0].Title != "修订概览" || base.Value.Outline.Chapters[0].EndMS != 1090 {
		t.Fatal("标题与边界未分别合并")
	}
	// 本地移除和另一端校时不可自动合并。确认清除后要同步空目录，旧目录仍可从历史核实。
	cmd.ID, cmd.Parents, cmd.Value = uuid.NewString(), base.Heads, base.Value
	cmd.Value.Outline = nil
	call(a, "materials", sa, cmd, 200)
	cmd.ID = uuid.NewString()
	cmd.Value.Outline = &domain.MediaOutline{Version: version, Chapters: slices.Clone(base.Value.Outline.Chapters)}
	cmd.Value.Outline.Chapters[1].StartMS = 1200
	call(b, "materials", sb, cmd, 200)
	if run(a, b, a, b) != 0 || read(b).Status != "conflict" || !reflect.DeepEqual(read(a), read(b)) {
		t.Fatal("删除与校时冲突丢失")
	}
	cmd.ID, cmd.Parents, cmd.Value.Outline = uuid.NewString(), read(b).Heads, nil
	call(b, "materials", sb, cmd, 200)
	if run(b, a, b, a) != 0 || read(a).Value.Outline != nil || read(a).Status != "active" || !reflect.DeepEqual(read(a), read(b)) {
		t.Fatal("清除目录产生回环或复活")
	}
}
