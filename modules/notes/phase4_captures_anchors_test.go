package notes

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func applyAllMigrations(t *testing.T, st *Store) {
	t.Helper()
	for _, mig := range Migrations() {
		if mig.Version <= 1 {
			continue
		}
		if mig.UpSQL != "" {
			if _, err := st.db.Exec(mig.UpSQL); err != nil {
				t.Fatalf("migrate v%d sql: %v", mig.Version, err)
			}
		}
		if mig.UpFunc != nil {
			tx, _ := st.db.Begin()
			if err := mig.UpFunc(tx); err != nil {
				_ = tx.Rollback()
				t.Fatalf("migrate v%d func: %v", mig.Version, err)
			}
			_ = tx.Commit()
		}
	}
}

// TestPhase4AnchorsIgnoreCodeFencesAndSurviveMove 验证受控锚点忽略代码围栏且跨篇移动后实时引用自动重定位。
func TestPhase4AnchorsIgnoreCodeFencesAndSurviveMove(t *testing.T) {
	mod, st := openPhase0TestModule(t)
	applyAllMigrations(t, st)
	ctx := context.Background()

	// 代码围栏中的同形 HTML 注释绝不能被误识别为段落锚点。
	md := "```html\n<!-- notes-anchor:v1:fake12345678 -->\n```\n\n<!-- notes-anchor:v1:real12345678 -->\n真正被锚定的段落正文。"
	anchors := ParseAnchors(md)
	if len(anchors) != 1 || anchors[0].AnchorID != "real12345678" || anchors[0].Text != "真正被锚定的段落正文。" {
		t.Fatalf("unexpected parsed anchors: %+v", anchors)
	}

	// 同日五条闪记，只整理第二条（移动为新篇），其余四条不变，且原锚点跨篇移动后仍可被 ResolveReference 定位！
	var caps []*CaptureItem
	for i := 1; i <= 5; i++ {
		c, err := mod.Capture(CaptureReq{
			CaptureID:    fmt.Sprintf("cap-day-%d", i),
			Mode:         "flash",
			CapturedDate: "2026-12-28",
			Content:      fmt.Sprintf("第 %d 条闪记内容", i),
		})
		if err != nil {
			t.Fatalf("capture %d: %v", i, err)
		}
		caps = append(caps, c)
	}
	// 重复发送相同 capture_id 必须幂等返回同一条目，不重复写入。
	dup, err := mod.Capture(CaptureReq{CaptureID: "cap-day-2", Mode: "flash", CapturedDate: "2026-12-28", Content: "第 2 条闪记内容"})
	if err != nil || dup.ID != caps[1].ID {
		t.Fatalf("duplicate capture must be idempotent, got %+v err=%v", dup, err)
	}

	// 移动第二条闪记为新笔记，验证原位变为链接，其余 4 条仍留在每日笔记且为 pending。
	org, err := mod.OrganizeCapture(caps[1].ID, OrganizeReq{ActionKind: "move", TargetTitle: "项目资料"})
	if err != nil || org.TargetNoteID == "" {
		t.Fatalf("organize move: %+v err=%v", org, err)
	}
	pendingList, _ := st.ListCaptures("pending", "all", 50)
	if len(pendingList) != 4 {
		t.Fatalf("expected 4 remaining pending captures, got %d", len(pendingList))
	}

	// 实时引用拿着旧页面 ID（每日笔记）+ 锚点 ID 解析，自动跨篇重定位到移动后的新篇“项目资料”！
	resolved := st.ResolveReference(ctx, caps[1].AnchorID, caps[1].NoteID, nil)
	if resolved.Status != "ok" || resolved.NoteID != org.TargetNoteID || !strings.Contains(resolved.Content, "第 2 条闪记内容") {
		t.Fatalf("expected live ref to follow moved anchor to %s, got %+v", org.TargetNoteID, resolved)
	}

	// 给目标加锁后，实时引用必须返回 locked 且不泄露正文！
	if err := mod.LockNoteForTest(org.TargetNoteID, "pass1234"); err != nil {
		t.Fatalf("lock target: %v", err)
	}
	resolvedLocked := st.ResolveReference(ctx, caps[1].AnchorID, org.TargetNoteID, nil)
	if resolvedLocked.Status != "locked" || resolvedLocked.Content != "" {
		t.Fatalf("locked target must hide content, got %+v", resolvedLocked)
	}

	// 循环引用检测。
	cycle := st.ResolveReference(ctx, caps[1].AnchorID, org.TargetNoteID, []string{caps[1].AnchorID})
	if cycle.Status != "cycle" {
		t.Fatalf("expected cycle status, got %+v", cycle)
	}
}

// TestPhase4ExtractDeterminismAndReopenEpoch 验证双端同目标提取确定性 ID 收敛与 reopen_epoch 保护。
func TestPhase4ExtractDeterminismAndReopenEpoch(t *testing.T) {
	mod, st := openPhase0TestModule(t)
	applyAllMigrations(t, st)

	c, err := mod.Capture(CaptureReq{
		CaptureID:    "cap-extract-1",
		Mode:         "flash",
		CapturedDate: "2026-12-28",
		Content:      "可复用思考片段",
	})
	if err != nil {
		t.Fatalf("capture: %v", err)
	}
	// 默认提取保留原文。
	r1, err := mod.OrganizeCapture(c.ID, OrganizeReq{ActionKind: "extract", TargetTitle: "专题笔记"})
	if err != nil {
		t.Fatalf("extract 1: %v", err)
	}
	// 同目标再次提取得到完全相同的确定性目标页面 ID。
	r2, err := mod.OrganizeCapture(c.ID, OrganizeReq{ActionKind: "extract", TargetTitle: "专题笔记"})
	if err != nil || r2.TargetNoteID != r1.TargetNoteID {
		t.Fatalf("same-target extract must converge to same note ID: r1=%s r2=%s err=%v", r1.TargetNoteID, r2.TargetNoteID, err)
	}
	// 异目标提取产生第二个独立结果。
	r3, err := mod.OrganizeCapture(c.ID, OrganizeReq{ActionKind: "extract", TargetTitle: "另一专题"})
	if err != nil || r3.TargetNoteID == r1.TargetNoteID {
		t.Fatalf("different-target extract must keep second result: r1=%s r3=%s err=%v", r1.TargetNoteID, r3.TargetNoteID, err)
	}

	// 重新放入收件箱推进 reopen_epoch，旧代次（epoch=0）的远端 done 事件不得再次移出！
	reopened, err := mod.OrganizeCapture(c.ID, OrganizeReq{ActionKind: "reopen"})
	if err != nil || reopened.Capture.Status != "pending" || reopened.Capture.ReopenEpoch != 1 {
		t.Fatalf("reopen failed: %+v err=%v", reopened, err)
	}
	if err := st.SyncUpsertCapture(CaptureItem{
		ID:          c.ID,
		NoteID:      c.NoteID,
		AnchorID:    c.AnchorID,
		Status:      "done",
		ReopenEpoch: 0,
	}); err != nil {
		t.Fatalf("stale sync upsert: %v", err)
	}
	after, _ := st.GetCapture(c.ID)
	if after.Status != "pending" || after.ReopenEpoch != 1 {
		t.Fatalf("stale done must NOT override reopened capture: %+v", after)
	}
}
