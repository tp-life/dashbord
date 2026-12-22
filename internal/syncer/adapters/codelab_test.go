package adapters_test

import (
	"context"
	"testing"

	"dashbord/internal/store"
	modcodelab "github.com/tp-life/dashbord/modules/codelab"
	"github.com/tp-life/workbench/syncer"
)

func newCodelabDevice(t *testing.T, id string, be syncer.Backend) *testDevice {
	t.Helper()
	dev := newTestDevice(t, be, id, map[string]bool{store.SyncModCodelab: true})
	dev.eng.Register(newCodelabAdapter(dev.st))
	return dev
}

func TestCodelabSync_MultiDevice(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	devA := newCodelabDevice(t, "mac-a", be)
	devB := newCodelabDevice(t, "linux-b", be)

	// 1. Repo & route CRUD on A, with machine-local path that must NOT leak to B!
	repo, err := devA.st.CodelabStore().SaveCodelabRepo(modcodelab.CodelabRepo{
		RemoteURL:   "https://github.com/etcd-io/raft",
		DisplayName: "etcd-io/raft",
		Ref:         "v3.5.14",
		Commit:      "abc1234",
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = devA.st.CodelabStore().SaveCodelabRepoLocal(modcodelab.CodelabRepoLocal{
		RepoID:   repo.ID,
		LocalDir: "/Users/alice/codelab/etcd-io/raft",
		Source:   "clone",
	})
	_ = devA.st.CodelabStore().SaveCodelabLocalSettings(modcodelab.CodelabLocalSettings{CloneRoot: "/Users/alice/codelab"})

	route, err := devA.st.CodelabStore().SaveCodelabRoute(modcodelab.CodelabRoute{
		RepoID: repo.ID,
		Commit: "abc1234",
		Goal:   "搞懂 Raft 日志复制",
		Steps: []modcodelab.CodelabRouteStep{
			{File: "raft.go", Symbol: "raft.Step", Question: "消息如何路由？", EstMin: 15},
			{File: "log.go", Symbol: "raftLog.append", Question: "日志如何追加？", EstMin: 15},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = devA.st.CodelabStore().SaveCodelabMark(modcodelab.CodelabMark{RepoID: repo.ID, Commit: "abc1234", File: "raft.go", Line: 42, Content: "关键状态机入口"})
	_, _ = devA.st.CodelabStore().AddCodelabQA(modcodelab.CodelabQA{RepoID: repo.ID, File: "raft.go", StartLine: 40, EndLine: 55, Question: "为什么要区分 Ready?", Answer: "解耦状态机和IO"})

	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// 2. Device B sees repo as uncloned (no local_dir leaked!)
	repoB, err := devB.st.CodelabStore().GetCodelabRepo(repo.ID)
	if err != nil || repoB.DisplayName != "etcd-io/raft" || repoB.Commit != "abc1234" {
		t.Fatalf("devB missing repo: %+v %v", repoB, err)
	}
	if repoB.LocalDir != "" || repoB.Cloned {
		t.Fatalf("local_dir leaked to devB: %+v", repoB)
	}
	locB, _ := devB.st.CodelabStore().GetCodelabLocalSettings()
	if locB.CloneRoot != "" {
		t.Fatalf("codelab_local leaked to devB: %+v", locB)
	}

	// 3. Both devices complete the same step offline -> deterministic UUIDv5 prevents duplicate progress rows!
	_, _ = devA.st.CodelabStore().SaveCodelabProgress(modcodelab.CodelabProgress{RouteID: route.ID, StepIndex: 0, Notes: "A 的心得"})
	_, _ = devB.st.CodelabStore().SaveCodelabProgress(modcodelab.CodelabProgress{RouteID: route.ID, StepIndex: 0, Notes: ""})
	_, _ = devA.st.CodelabStore().MarkCodelabFileRead(repo.ID, "abc1234", "raft.go")
	_, _ = devB.st.CodelabStore().MarkCodelabFileRead(repo.ID, "abc1234", "raft.go")

	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)

	progsA, _ := devA.st.CodelabStore().ListCodelabProgress(route.ID)
	progsB, _ := devB.st.CodelabStore().ListCodelabProgress(route.ID)
	if len(progsA) != 1 || len(progsB) != 1 {
		t.Fatalf("expected 1 deterministic progress row on both devices, got A=%d B=%d", len(progsA), len(progsB))
	}
	readsB, _ := devB.st.CodelabStore().ListCodelabFilesRead(repo.ID, "abc1234")
	if len(readsB) != 1 {
		t.Fatalf("expected 1 deterministic file_read row, got %d", len(readsB))
	}

	// 4. Second sync uploads 0 bytes (No Re-Emit)
	repB, err := devB.eng.RunSync(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := repB.Modules[store.SyncModCodelab]; ok && (s.Pushed != 0 || s.Pulled != 0) {
		t.Fatalf("expected 0-byte second sync on B, got pushed=%d pulled=%d", s.Pushed, s.Pulled)
	}

	// 5. Snapshot restore roundtrip preserves routes, progress, marks, and QA
	adA := newCodelabAdapter(devA.st)
	snap, err := adA.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	devC := newCodelabDevice(t, "dev-c", syncer.NewMemoryBackend())
	adC := newCodelabAdapter(devC.st)
	res, err := adC.RestoreSnapshot(ctx, snap, syncer.ApplyOpts{})
	if err != nil || res.Skipped != 0 || res.Restored == 0 {
		t.Fatalf("snapshot restore failed: %+v %v", res, err)
	}
	if marksC, _ := devC.st.CodelabStore().ListCodelabMarks(repo.ID, ""); len(marksC) != 1 {
		t.Fatalf("snapshot restore lost marks: %d", len(marksC))
	}
	if qasC, _ := devC.st.CodelabStore().ListCodelabQA(repo.ID); len(qasC) != 1 {
		t.Fatalf("snapshot restore lost QA: %d", len(qasC))
	}
}

func TestCodelabSync_Quiz(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	a, b := newCodelabDevice(t, "mac-a", be), newCodelabDevice(t, "linux-b", be)
	run := func(devs ...*testDevice) {
		t.Helper()
		for _, d := range devs {
			if _, err := d.eng.RunSync(ctx, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	quizOf := func(d *testDevice, id string) *modcodelab.CodelabQuiz {
		q, err := d.st.CodelabStore().GetCodelabQuiz(id)
		if err != nil {
			t.Fatal(err)
		}
		return q
	}
	repo, _ := a.st.CodelabStore().SaveCodelabRepo(modcodelab.CodelabRepo{RemoteURL: "https://example.test/o/r"})
	route, _ := a.st.CodelabStore().SaveCodelabRoute(modcodelab.CodelabRoute{RepoID: repo.ID, Goal: "g", Steps: []modcodelab.CodelabRouteStep{{File: "a.go"}}})
	_, _ = a.st.CodelabStore().SaveCodelabProgress(modcodelab.CodelabProgress{RouteID: route.ID})
	q, err := a.st.CodelabStore().SaveCodelabQuiz(modcodelab.CodelabQuiz{RepoID: repo.ID, File: "a.go", CreatedAt: 100, Items: []modcodelab.CodelabQuizItem{{Question: "q1"}, {Question: "q2"}}})
	if err != nil {
		t.Fatal(err)
	}
	run(a, b)

	// Each device answers another question offline: both answers stay.
	qa, qb := *quizOf(a, q.ID), *quizOf(b, q.ID)
	qa.Items[0].Answer, qa.Items[0].GradedAt = "from a", 200
	qb.Items[1].Answer, qb.Items[1].GradedAt = "from b", 300
	_, _ = a.st.CodelabStore().SaveCodelabQuiz(qa)
	_, _ = b.st.CodelabStore().SaveCodelabQuiz(qb)
	run(a, b, a)
	for _, d := range []*testDevice{a, b} {
		if got := quizOf(d, q.ID); got.Items[0].Answer != "from a" || got.Items[1].Answer != "from b" {
			t.Fatalf("%+v", got)
		}
	}
	for _, d := range []*testDevice{b, a} {
		rep, err := d.eng.RunSync(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if s := rep.Modules[store.SyncModCodelab]; s.Pushed != 0 || s.Pulled != 0 {
			t.Fatalf("second sync moved data: %+v", s)
		}
	}

	// A quiz regenerated on one device replaces the old one everywhere, even against an older edit.
	_, _ = a.st.CodelabStore().SaveCodelabQuiz(modcodelab.CodelabQuiz{RepoID: repo.ID, File: "a.go", CreatedAt: 500, Items: []modcodelab.CodelabQuizItem{{Question: "new"}}})
	old := *quizOf(b, q.ID)
	old.Items[0].GradedAt = 600
	_, _ = b.st.CodelabStore().SaveCodelabQuiz(old)
	run(a, b, a)
	for _, d := range []*testDevice{a, b} {
		if got := quizOf(d, q.ID); len(got.Items) != 1 || got.Items[0].Question != "new" {
			t.Fatalf("%+v", got)
		}
	}

	// Snapshot round trip.
	ad := newCodelabAdapter(a.st)
	snap, err := ad.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	_ = a.st.CodelabStore().SyncDeleteCodelabRepo(repo.ID)
	if _, err := ad.RestoreSnapshot(ctx, snap, syncer.ApplyOpts{LocalDeviceID: "mac-a"}); err != nil {
		t.Fatal(err)
	}
	if got := quizOf(a, q.ID); len(got.Items) != 1 {
		t.Fatalf("%+v", got)
	}

	// Deleting the repository removes its quiz and step progress on the other device too.
	if err := a.st.CodelabStore().DeleteCodelabRepo(repo.ID); err != nil {
		t.Fatal(err)
	}
	run(a, b, a)
	if _, err := b.st.CodelabStore().GetCodelabQuiz(q.ID); err == nil {
		t.Fatal("quiz survived its repository")
	}
	if ps, _ := b.st.CodelabStore().ListCodelabProgress(""); len(ps) != 0 {
		t.Fatalf("%+v", ps)
	}
	recs, _ := newCodelabAdapter(b.st).ExportAll(ctx, syncer.ExportOpts{})
	for _, r := range recs {
		if r.EntityType != "settings" {
			t.Fatalf("left over: %+v", r)
		}
	}
}
