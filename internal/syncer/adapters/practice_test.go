package adapters_test

import (
	"context"
	"testing"
	"time"

	"github.com/tp-life/workbench/syncer"

	"dashbord/internal/store"
	"dashbord/modules/practice"
)

// newPracticeDevice 输入测试上下文 t、设备编号 id 和内核后端 be，返回已迁移设备。装配失败终止测试。
func newPracticeDevice(t *testing.T, id string, be syncer.Backend) *testDevice {
	t.Helper()
	dev := newTestDevice(t, be, id, map[string]bool{store.SyncModPractice: true})
	dev.eng.Register(newPracticeAdapter(t, dev.st))
	return dev
}

// TestPracticeSync_FullSuite 输入 t（*testing.T），无返回值。双端合并、授权、备份或回放不一致时失败。
func TestPracticeSync_FullSuite(t *testing.T) {
	remote := syncer.NewMemoryBackend()
	devA := newPracticeDevice(t, "dev-a", remote)
	devB := newPracticeDevice(t, "dev-b", remote)
	ctx := context.Background()

	// 1. Attempt bidirectional sync + weak reference (slug not in devB's practice_problems catalog)
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	att1, err := devA.st.PracticeStore().CreatePracticeAttempt(practice.PracticeAttempt{
		Slug:       "remote-only-slug",
		Mode:       "daily",
		FinishedAt: t1,
		Grade:      "good",
		Passed:     true,
		Code:       "func solve() {}",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Also save machine-local Go path on A: must NOT leak to B!
	_ = devA.st.PracticeStore().SavePracticeLocalSettings(practice.PracticeLocalSettings{GoBinaryPath: "/opt/dev-a/go"})

	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	gotB, err := devB.st.PracticeStore().GetPracticeAttempt(att1.ID)
	if err != nil || gotB.Slug != "remote-only-slug" || gotB.Grade != "good" {
		t.Fatalf("devB missing synced attempt with weak slug ref: %+v %v", gotB, err)
	}
	localB, _ := devB.st.PracticeStore().GetPracticeLocalSettings()
	if localB.GoBinaryPath != "" {
		t.Fatalf("machine-local go path leaked across sync: %q", localB.GoBinaryPath)
	}

	// 2. Offline concurrent attempts & card reviews -> identical SM-2 schedule after sync
	card, err := devA.st.PracticeStore().SavePracticeCard(practice.PracticeCard{
		DeckID:     practice.DefaultPracticeDeckID,
		Kind:       "qa",
		Front:      "What is Raft?",
		Back:       "Consensus algorithm",
		SourceKind: "note",
		SourceID:   "non-existent-note-id", // weak cross-module reference
		Status:     "active",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)

	// Offline on A and B simultaneously:
	_, _ = devA.st.PracticeStore().CreatePracticeAttempt(practice.PracticeAttempt{Slug: "remote-only-slug", FinishedAt: t1.Add(24 * time.Hour), Grade: "good"})
	_, _ = devB.st.PracticeStore().CreatePracticeAttempt(practice.PracticeAttempt{Slug: "remote-only-slug", FinishedAt: t1.Add(48 * time.Hour), Grade: "easy"})
	_, _ = devA.st.PracticeStore().AddPracticeCardReview(practice.PracticeCardReview{CardID: card.ID, Grade: "good", ReviewedAt: t1.Add(24 * time.Hour)})
	_, _ = devB.st.PracticeStore().AddPracticeCardReview(practice.PracticeCardReview{CardID: card.ID, Grade: "hard", ReviewedAt: t1.Add(48 * time.Hour)})

	// 3. Offline concurrent card field edits: A edits Front, B edits Back + Status
	time.Sleep(2 * time.Millisecond)
	cardA, _ := devA.st.PracticeStore().GetPracticeCard(card.ID)
	cardA.Front = "What is Raft consensus?"
	_, _ = devA.st.PracticeStore().SavePracticeCard(*cardA)

	time.Sleep(2 * time.Millisecond)
	cardB, _ := devB.st.PracticeStore().GetPracticeCard(card.ID)
	cardB.Back = "Leader-based consensus algorithm with log replication"
	cardB.Status = "mastered"
	_, _ = devB.st.PracticeStore().SavePracticeCard(*cardB)

	// 4. Draft conflict: both edit offline -> LocalDirty preserved on B until pushed
	_ = devA.st.PracticeStore().SavePracticeDraft("two-sum", "code-from-A")
	_ = devB.st.PracticeStore().SavePracticeDraft("two-sum", "code-from-B")

	// 5. Answer verified wins over unverified
	_ = devA.st.PracticeStore().SavePracticeAnswer(practice.PracticeAnswer{Slug: "two-sum", Code: "unverified", Verified: false})
	_ = devB.st.PracticeStore().SavePracticeAnswer(practice.PracticeAnswer{Slug: "two-sum", Code: "verified-solution", Verified: true})

	// 面试原文的设备授权独立于普通练习。只在本用例的两台临时设备上明确开启，并保留各自路径。
	for _, device := range []*testDevice{devA, devB} {
		cfg, err := device.st.PracticeStore().GetPracticeLocalSettings()
		if err != nil || cfg.InterviewSync {
			t.Fatal("面试同步默认设置异常", err)
		}
		cfg.InterviewSync = true
		if err = device.st.PracticeStore().SavePracticeLocalSettings(cfg); err != nil {
			t.Fatal(err)
		}
	}
	iv, _ := devA.st.PracticeStore().SavePracticeInterview(practice.PracticeInterview{Kind: "algo", Topic: "two-sum", Status: "active"})
	_, _ = devA.st.PracticeStore().AddInterviewMessage(practice.InterviewMessage{InterviewID: iv.ID, Role: "user", Content: "msg-A"})
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devB.st.PracticeStore().AddInterviewMessage(practice.InterviewMessage{InterviewID: iv.ID, Role: "assistant", Content: "msg-B"})

	// Converge both devices
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)

	// Verify identical SM-2 replay on attempts & card reviews
	attsA, _ := devA.st.PracticeStore().ListPracticeAttempts("remote-only-slug")
	attsB, _ := devB.st.PracticeStore().ListPracticeAttempts("remote-only-slug")
	if len(attsA) != 3 || len(attsB) != 3 {
		t.Fatalf("expected 3 attempts on both devices, got %d and %d", len(attsA), len(attsB))
	}
	toEvs := func(atts []practice.PracticeAttempt) []practice.ReviewEvent {
		out := make([]practice.ReviewEvent, len(atts))
		for i, a := range atts {
			out[i] = practice.ReviewEvent{ID: a.ID, At: a.FinishedAt, Grade: a.Grade}
		}
		return out
	}
	sa, sb := practice.ReplaySM2(toEvs(attsA)), practice.ReplaySM2(toEvs(attsB))
	if sa.Reps != sb.Reps || sa.Lapses != sb.Lapses || sa.Interval != sb.Interval || sa.Ease != sb.Ease || sa.DueAt == nil || sb.DueAt == nil || !sa.DueAt.Equal(*sb.DueAt) {
		t.Fatalf("SM-2 schedules diverged: A=%+v B=%+v", sa, sb)
	}

	// Verify card field-level merge converged on both devices
	mA, _ := devA.st.PracticeStore().GetPracticeCard(card.ID)
	mB, _ := devB.st.PracticeStore().GetPracticeCard(card.ID)
	if mA.Front != "What is Raft consensus?" || mA.Back != "Leader-based consensus algorithm with log replication" || mA.Status != "mastered" {
		t.Fatalf("devA card merge mismatch: %+v", mA)
	}
	if mB.Front != mA.Front || mB.Back != mA.Back || mB.Status != mA.Status || mB.SourceID != "non-existent-note-id" {
		t.Fatalf("devB card merge mismatch: %+v", mB)
	}

	// Verify verified answer won
	ansA, _ := devA.st.PracticeStore().GetPracticeAnswer("two-sum")
	ansB, _ := devB.st.PracticeStore().GetPracticeAnswer("two-sum")
	if !ansA.Verified || !ansB.Verified || ansA.Code != "verified-solution" {
		t.Fatalf("expected verified answer to win: A=%+v B=%+v", ansA, ansB)
	}

	// Verify interview messages merged
	msgsA, _ := devA.st.PracticeStore().ListInterviewMessages(iv.ID)
	msgsB, _ := devB.st.PracticeStore().ListInterviewMessages(iv.ID)
	if len(msgsA) != 2 || len(msgsB) != 2 {
		t.Fatalf("expected 2 interview messages on both devices, got %d and %d", len(msgsA), len(msgsB))
	}

	// 7. Second sync uploads 0 records (No Re-Emit)
	repA, err := devA.eng.RunSync(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := repA.Modules[store.SyncModPractice]; ok && (s.Pushed != 0 || s.Pulled != 0) {
		t.Fatalf("expected 0-byte second sync on A, got pushed=%d pulled=%d", s.Pushed, s.Pulled)
	}

	// 8. Delete card deletes its reviews on both devices; delete custom deck moves cards to default
	deck2, _ := devA.st.PracticeStore().SavePracticeDeck(practice.PracticeDeck{Name: "TempDeck"})
	c2, _ := devA.st.PracticeStore().SavePracticeCard(practice.PracticeCard{DeckID: deck2.ID, Front: "Stay alive", Back: "Yes"})
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)

	_ = devA.st.PracticeStore().DeletePracticeCard(card.ID)
	_ = devA.st.PracticeStore().DeletePracticeDeck(deck2.ID)
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)

	if _, err := devB.st.PracticeStore().GetPracticeCard(card.ID); err == nil {
		t.Fatal("deleted card still exists on B")
	}
	if revsB, _ := devB.st.PracticeStore().ListPracticeCardReviews(card.ID); len(revsB) != 0 {
		t.Fatalf("reviews of deleted card still exist on B: %d", len(revsB))
	}
	movedB, err := devB.st.PracticeStore().GetPracticeCard(c2.ID)
	if err != nil || movedB.DeckID != practice.DefaultPracticeDeckID {
		t.Fatalf("card from deleted deck should move to default on B: %+v %v", movedB, err)
	}

	// 9. Snapshot restore roundtrip
	adapterA := newPracticeAdapter(t, devA.st)
	snap, err := adapterA.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	devC := newPracticeDevice(t, "dev-c", syncer.NewMemoryBackend())
	adapterC := newPracticeAdapter(t, devC.st)
	res, err := adapterC.RestoreSnapshot(ctx, snap, syncer.ApplyOpts{})
	if err != nil || res.Skipped != 0 || res.Restored == 0 {
		t.Fatalf("snapshot restore failed: %+v %v", res, err)
	}
	if msgsC, _ := devC.st.PracticeStore().ListInterviewMessages(iv.ID); len(msgsC) != 2 {
		t.Fatalf("snapshot restore lost interview child messages: %d", len(msgsC))
	}
	if c2C, err := devC.st.PracticeStore().GetPracticeCard(c2.ID); err != nil || c2C.Front != "Stay alive" {
		t.Fatalf("snapshot restore lost card: %+v %v", c2C, err)
	}
}

// The AI review arrives after the attempt was saved (and possibly synced).
func TestPracticeSync_AttemptReviewWrittenLater(t *testing.T) {
	remote := syncer.NewMemoryBackend()
	devA := newPracticeDevice(t, "dev-a", remote)
	devB := newPracticeDevice(t, "dev-b", remote)
	ctx := context.Background()
	run := func(d *testDevice) {
		t.Helper()
		if _, err := d.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}
	review := func(d *testDevice, id string) string {
		t.Helper()
		a, err := d.st.PracticeStore().GetPracticeAttempt(id)
		if err != nil {
			t.Fatal(err)
		}
		return a.AIReview
	}
	att, err := devA.st.PracticeStore().CreatePracticeAttempt(practice.PracticeAttempt{Slug: "two-sum", Grade: "good", Code: "x"})
	if err != nil {
		t.Fatal(err)
	}
	run(devA)
	run(devB)
	if err := devA.st.PracticeStore().SetPracticeAttemptReview(att.ID, "O(n)"); err != nil {
		t.Fatal(err)
	}
	// Meanwhile B pushes a newer record that still has no review.
	devB.st.RecordSyncChange(store.SyncModPractice, "attempt", att.ID, false)
	run(devB)
	run(devA)
	if got := review(devA, att.ID); got != "O(n)" {
		t.Fatalf("review wiped on A: %q", got)
	}
	run(devA)
	run(devB)
	if got := review(devB, att.ID); got != "O(n)" {
		t.Fatalf("review missing on B: %q", got)
	}
}

// A grade taken back leaves a tombstone, and the chosen source of the daily picks travels with the
// settings even when the list it names is missing on the other device.
func TestPracticeSync_UndoReviewAndRecommendSource(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	a, b := newPracticeDevice(t, "dev-a", be), newPracticeDevice(t, "dev-b", be)
	run := func(devs ...*testDevice) {
		t.Helper()
		for _, d := range devs {
			if _, err := d.eng.RunSync(ctx, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	card, err := a.st.PracticeStore().SavePracticeCard(practice.PracticeCard{Front: "q", Back: "a"})
	if err != nil {
		t.Fatal(err)
	}
	rev, err := a.st.PracticeStore().AddPracticeCardReview(practice.PracticeCardReview{CardID: card.ID, Grade: "again"})
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := a.st.PracticeStore().GetPracticeSettings()
	cfg.RecommendSource = "list-unknown-to-b"
	if err := a.st.PracticeStore().SavePracticeSettings(cfg); err != nil {
		t.Fatal(err)
	}
	run(a, b)
	if got, _ := b.st.PracticeStore().GetPracticeSettings(); got.RecommendSource != cfg.RecommendSource {
		t.Fatalf("source not synced: %+v", got)
	}

	// Offline: A takes the grade back while B reviews the card again. Only A's grade goes away.
	if err := a.st.PracticeStore().DeletePracticeCardReview(rev.ID); err != nil {
		t.Fatal(err)
	}
	kept, _ := b.st.PracticeStore().AddPracticeCardReview(practice.PracticeCardReview{CardID: card.ID, Grade: "good"})
	run(a, b, a)
	for _, d := range []*testDevice{a, b} {
		revs, _ := d.st.PracticeStore().ListPracticeCardReviews(card.ID)
		if len(revs) != 1 || revs[0].ID != kept.ID {
			t.Fatalf("got %+v", revs)
		}
	}
	for _, d := range []*testDevice{b, a} {
		rep, err := d.eng.RunSync(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if s := rep.Modules[store.SyncModPractice]; s.Pushed != 0 || s.Pulled != 0 {
			t.Fatalf("second sync moved data: %+v", s)
		}
	}

	snap, err := newPracticeAdapter(t, a.st).ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range snap {
		if r.EntityType == "list" {
			t.Fatalf("built-in list exported: %+v", r)
		}
	}
	c := newPracticeDevice(t, "dev-c", syncer.NewMemoryBackend())
	if _, err := newPracticeAdapter(t, c.st).RestoreSnapshot(ctx, snap, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.st.PracticeStore().GetPracticeSettings(); got.RecommendSource != cfg.RecommendSource {
		t.Fatalf("source lost in snapshot: %+v", got)
	}
}
