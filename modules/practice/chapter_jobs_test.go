// 工作台本机分章任务验收。使用独立模块库，模拟暂停、进程重建、输入变化以及恢复时清理临时授权。
package practice

import (
	"bytes"
	"strings"
	"testing"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// TestChapterJobs 接收测试上下文 t，无返回值。原文泄露、范围漂移、回执失效、误复用或重启后重复执行均报告失败。
func TestChapterJobs(t *testing.T) {
	for _, mode := range []string{"quick", "study", "deep"} {
		// 每档拆解使用独立测试库，以免一档的临时许可、故障触发器或版本修订干扰另一档。
		t.Run(mode, func(t *testing.T) { verifyChapterMode(t, mode) })
	}
}

// verifyChapterMode 接收测试上下文 t 与拆解档位 mode（字符串），无返回值。验证每档都能独立完成暂停、回滚、重启与增量重跑，异常立即终止当前子用例。
func verifyChapterMode(t *testing.T, mode string) {
	wb, s := openTestPracticeStore(t)
	ctx := t.Context()
	const now int64 = 1873000000
	material := uuid.NewString()
	v := domain.MaterialValue{Title: "并发研习", Source: domain.MaterialSource{Format: "markdown", Edition: "1"}, Progress: domain.MaterialProgress{State: "new"}}
	// save 接收资料命令，按生产工作单元保存，返回错误时终止测试，没有业务返回值。
	save := func(cmd domain.MaterialCommand) {
		t.Helper()
		// 回调接收一份事务仓储，返回写入的修订或错误，事务失败不保留同步意图。
		if _, err := localWrite(s, func(unit *Store) (domain.MaterialRevision, error) { return application.ChangeMaterial(unit, cmd, now) }); err != nil {
			t.Fatal(err)
		}
	}
	save(domain.MaterialCommand{ID: material, Material: material, Value: v})
	// apply 接收控制指令，返回操作后的任务。使用固定执行者，授权或存储错误触发断言。
	apply := func(c application.ChapterCommand) domain.ChapterJob {
		t.Helper()
		j, err := s.chapterWrite(ctx, "alice", c, now, false)
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	const text = "# 第一章\n通道是指通信机制。因为需要同步。然而要考虑阻塞。仅限本机片段甲\n~~~go\n# 伪章节\n~~~\n第二章 数据\n内容乙。\nChapter 3\n不处理的丙"
	preview := application.ChapterCommand{Action: "preview", Material: material, Mode: mode, Text: text}
	plan := apply(preview)
	if plan.Total != 3 || plan.Parts[1].Line != 6 {
		t.Fatal("分章不准确", plan)
	}
	if list, err := s.chapterList("alice", "", now); err != nil || len(list) != 0 {
		t.Fatal("预览写入任务", err)
	}
	cmd := preview
	cmd.Action, cmd.ID, cmd.Digest, cmd.Confirm, cmd.Picks = "start", uuid.NewString(), plan.Digest, true, []int{0, 1}
	j := apply(cmd)
	if j.Total != 2 || apply(cmd).ID != j.ID {
		t.Fatal("范围或回执不一致")
	}
	if _, err := s.chapterList("bob", j.ID, now); err == nil {
		t.Fatal("其他身份看到了原文")
	}
	if _, err := s.chapterList("alice", j.ID, j.Expires); err == nil {
		t.Fatal("过期后仍能读取")
	}
	if rows, err := s.chapterList("alice", "", now); err != nil || len(rows) != 1 || len(rows[0].Parts) > 0 {
		t.Fatal("目录包含原文或重复创建", err)
	}
	// advance 无参数，处理一个后台检查点，无返回值。每次都重新构造仓储，验证恢复不依赖内存游标。
	advance := func() {
		t.Helper()
		s = NewStore(wb)
		if ok, err := s.advanceChapter(ctx, now); err != nil || !ok {
			t.Fatal("后台分段未运行", err)
		}
	}
	advance()
	paused := apply(application.ChapterCommand{ID: j.ID, Action: "pause", Control: j.Control})
	if paused.Done != 1 || paused.Parts[0].Result == nil || paused.Parts[1].Result != nil {
		t.Fatal("暂停丢失检查点", paused)
	}
	// 快速档只取摘要，系统档增加练习，深度档再提炼争议。不能把另一档的结果当成本档检查点。
	first := paused.Parts[0].Result
	if first.Summary == "" || (mode != "quick") != (first.Concept == "通道" && first.Exercise != "") ||
		(mode == "deep") != (first.Contrast != "" && first.Project != "") {
		t.Fatal("拆解内容不符合档位", mode, first)
	}
	for _, other := range []string{"quick", "study", "deep"} {
		if other != mode {
			probe := preview
			probe.Mode = other
			if apply(probe).Reused != 0 {
				t.Fatal("复用了其他档位的检查点", mode, other)
			}
		}
	}
	if ok, err := s.advanceChapter(ctx, now); err != nil || ok {
		t.Fatal("暂停任务仍执行", err)
	}
	apply(application.ChapterCommand{ID: j.ID, Action: "resume", Control: paused.Control})
	if _, err := wb.DB().Exec(`CREATE TRIGGER reject_result BEFORE UPDATE ON practice_chapter_jobs WHEN json_extract(NEW.body,'$.state')='ready' BEGIN SELECT raise(ABORT,'parts'); END`); err != nil {
		t.Fatal(err)
	}
	advance()
	if _, err := wb.DB().Exec("DROP TRIGGER reject_result"); err != nil {
		t.Fatal(err)
	}
	failed := apply(cmd)
	if failed.State != "failed" || failed.Done != 1 || failed.Parts[1].Result != nil {
		t.Fatal("失败未回滚本章", failed)
	}
	apply(application.ChapterCommand{ID: j.ID, Action: "resume", Control: failed.Control})
	advance()
	if done := apply(cmd); done.State != "ready" || done.Done != 2 || done.Parts[1].Result == nil {
		t.Fatal("重启未完成", done)
	}
	preview.Text = strings.Replace(text, "内容乙", "新内容乙", 1)
	delta := apply(preview)
	if delta.Reused != 1 || !delta.Parts[0].Reused || delta.Parts[1].Reused || delta.Parts[2].Reused {
		t.Fatal("增量复用错误", delta)
	}
	cmd.ID, cmd.Text, cmd.Digest = uuid.NewString(), preview.Text, delta.Digest
	update := apply(cmd)
	// 用户清理后的重放必须被拒绝。保留的取消回执不能占用可见任务、正文或复用池。
	cancelled := cmd
	cancelled.ID = uuid.NewString()
	transient := apply(cancelled)
	apply(application.ChapterCommand{ID: transient.ID, Control: transient.Control, Action: "clear"})
	if _, err := s.chapterWrite(ctx, "alice", cancelled, now, false); err == nil {
		t.Fatal("迟到创建复活了已经清理的任务")
	}
	if _, err := s.chapterList("alice", transient.ID, now); err == nil {
		t.Fatal("清理后仍可访问正文")
	}
	if list, err := s.chapterList("alice", "", now); err != nil || len(list) != 2 {
		t.Fatal("取消回执出现在任务列表", err)
	}
	v.Source.Edition = "2"
	save(domain.MaterialCommand{ID: uuid.NewString(), Material: material, Parents: []string{material}, Value: v})
	advance()
	rows, err := s.chapterList("alice", update.ID, now)
	if err != nil || rows[0].State != "waiting" || rows[0].Done != 1 || apply(preview).Reused != 0 {
		t.Fatal("换版仍使用旧检查点", err)
	}
	if _, err = s.chapterWrite(ctx, "alice", cmd, now, false); err == nil {
		t.Fatal("旧预览跨版本执行")
	}
	// 恢复正式记录时旧任务的授权必须一起清除。任何同步或备份中的原文、任务号、执行者信息都视为隐私回归。
	adapter := NewPracticeAdapter(s)
	for _, purpose := range []string{"sync", "module_snapshot", "full_backup"} {
		scope := ctx
		if purpose != "sync" {
			scope, err = adapter.PrepareDeviceArchive(ctx, syncer.ExportOpts{}, purpose)
			if err != nil {
				t.Fatal(err)
			}
		}
		records, err := adapter.ExportAll(scope, syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range records {
			if bytes.Contains(r.Payload, []byte("仅限本机片段甲")) || bytes.Contains(r.Payload, []byte(j.ID)) || bytes.Contains(r.Payload, []byte("alice")) {
				t.Fatal("临时授权被导出", purpose)
			}
		}
		if purpose == "full_backup" {
			if _, err = adapter.RestoreSnapshot(ctx, records, syncer.ApplyOpts{}); err != nil {
				t.Fatal(err)
			}
			if list, err := s.chapterList("alice", "", now); err != nil || len(list) > 0 {
				t.Fatal("恢复后遗留授权", err)
			}
		}
	}
}
