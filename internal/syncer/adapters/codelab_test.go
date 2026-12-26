package adapters_test

import (
	"context"
	"testing"

	"github.com/tp-life/workbench/syncer"

	"dashbord/internal/store"
	modcodelab "dashbord/modules/codelab"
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

func TestCodelabSync_GuideAndNarratedRoute(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	a := newCodelabDevice(t, "mac-a", be)
	b := newCodelabDevice(t, "linux-b", be)

	repo, err := a.st.CodelabStore().SaveCodelabRepo(modcodelab.CodelabRepo{
		RemoteURL:   "https://example.test/org/ts-app",
		DisplayName: "org/ts-app",
		Commit:      "sha-v2",
		Subdir:      "packages/core",
	})
	if err != nil {
		t.Fatal(err)
	}
	mp, err := a.st.CodelabStore().SaveCodelabMap(modcodelab.CodelabMap{
		RepoID:    repo.ID,
		Commit:    "sha-v2",
		OneLiner:  "Core TS runtime",
		SummaryMD: "## Overview",
		Mermaid:   "flowchart TD\n A --> B",
		Guide: &modcodelab.CodelabGuide{
			Subdir:    "packages/core",
			TechStack: []string{"TypeScript", "Vite"},
			EntryFiles: []modcodelab.GuideEntry{
				{Path: "packages/core/src/index.ts", Line: 1, Role: "Entry"},
			},
			Modules: []modcodelab.GuideModule{
				{Name: "Runtime", Role: "Schedules tasks", KeyFiles: []string{"packages/core/src/index.ts"}, SuggestedGoal: "Read runtime"},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	rt, err := a.st.CodelabStore().SaveCodelabRoute(modcodelab.CodelabRoute{
		RepoID: repo.ID,
		Commit: "sha-v2",
		Goal:   "Read runtime",
		Steps: []modcodelab.CodelabRouteStep{
			{
				Title:       "Bootstrap",
				File:        "packages/core/src/index.ts",
				Line:        1,
				EndLine:     25,
				Guide:       "Initializes scheduler",
				Transition:  "Start here",
				FocusPoints: []string{"Queue init", "Error hook"},
				Question:    "Why lazy init?",
				EstMin:      8,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.st.CodelabStore().SaveCodelabQuiz(modcodelab.CodelabQuiz{
		RepoID: repo.ID,
		Commit: "sha-v2",
		File:   "route:" + rt.ID,
		Items:  []modcodelab.CodelabQuizItem{{Question: "Explain bootstrap", KeyPoints: "Lazy init"}},
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := a.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := b.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Verify guide_json, narrated steps, and route quiz arrived intact on device B.
	gotMap, err := b.st.CodelabStore().GetCodelabMap(mp.ID)
	if err != nil || gotMap.Guide == nil || len(gotMap.Guide.Modules) != 1 || gotMap.Guide.Modules[0].Name != "Runtime" {
		t.Fatalf("device B map = %+v, err = %v", gotMap, err)
	}
	gotRoute, err := b.st.CodelabStore().GetCodelabRoute(rt.ID)
	if err != nil || len(gotRoute.Steps) != 1 || gotRoute.Steps[0].Title != "Bootstrap" || gotRoute.Steps[0].EndLine != 25 {
		t.Fatalf("device B route = %+v, err = %v", gotRoute, err)
	}
	gotQuiz, err := b.st.CodelabStore().GetCodelabQuiz(modcodelab.CodelabQuizID(repo.ID, "route:"+rt.ID))
	if err != nil || len(gotQuiz.Items) != 1 {
		t.Fatalf("device B route quiz = %+v, err = %v", gotQuiz, err)
	}

	// Zero-byte second sync (no re-emit loop).
	for _, d := range []*testDevice{a, b} {
		rep, err := d.eng.RunSync(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if s := rep.Modules[store.SyncModCodelab]; s.Pushed != 0 || s.Pulled != 0 {
			t.Fatalf("second sync moved data: %+v", s)
		}
	}

	// Snapshot round trip preserves guide_json.
	ad := newCodelabAdapter(b.st)
	snap, err := ad.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	_ = b.st.CodelabStore().SyncDeleteCodelabRepo(repo.ID)
	if _, err := ad.RestoreSnapshot(ctx, snap, syncer.ApplyOpts{LocalDeviceID: "linux-b"}); err != nil {
		t.Fatal(err)
	}
	restored, err := b.st.CodelabStore().GetCodelabMap(mp.ID)
	if err != nil || restored.Guide == nil || len(restored.Guide.EntryFiles) != 1 {
		t.Fatalf("restored map = %+v, err = %v", restored, err)
	}
}

func TestCodelabSync_ChatSessionsAndOfflineMerge(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	a := newCodelabDevice(t, "mac-a", be)
	b := newCodelabDevice(t, "linux-b", be)

	run := func(devs ...*testDevice) {
		for _, d := range devs {
			if _, err := d.eng.RunSync(ctx, nil); err != nil {
				t.Fatal(err)
			}
		}
	}

	repo, err := a.st.CodelabStore().SaveCodelabRepo(modcodelab.CodelabRepo{
		RemoteURL:   "https://example.test/org/chat-repo",
		DisplayName: "org/chat-repo",
		Commit:      "sha1",
	})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := a.st.CodelabStore().SaveCodelabChatSession(modcodelab.CodelabChatSession{
		RepoID: repo.ID,
		Commit: "sha1",
		Title:  "研究调度器",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.st.CodelabStore().AddCodelabChatMessage(modcodelab.CodelabChatMessage{
		SessionID: sess.ID,
		RepoID:    repo.ID,
		Role:      "user",
		Content:   "调度入口在哪里？",
		Scope:     &modcodelab.ChatScope{Mode: "repo"},
		CreatedAt: 100,
	}); err != nil {
		t.Fatal(err)
	}
	run(a, b)

	// Offline concurrent messages in the same session on A and B: both survive as a clean union.
	if _, err := a.st.CodelabStore().AddCodelabChatMessage(modcodelab.CodelabChatMessage{
		SessionID: sess.ID,
		RepoID:    repo.ID,
		Role:      "assistant",
		Content:   "在 `src/sched.ts:10`",
		Citations: []modcodelab.ChatCitation{{Path: "src/sched.ts", StartLine: 10, Label: "src/sched.ts:10"}},
		TraceSummary: []modcodelab.ExploreTrace{
			{Action: "read_file", Target: "src/sched.ts:1-40", Summary: "查看调度器"},
		},
		CreatedAt: 200,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.st.CodelabStore().AddCodelabChatMessage(modcodelab.CodelabChatMessage{
		SessionID: sess.ID,
		RepoID:    repo.ID,
		Role:      "user",
		Content:   "那重试策略呢？",
		Scope:     &modcodelab.ChatScope{Mode: "file", File: "src/sched.ts"},
		CreatedAt: 300,
	}); err != nil {
		t.Fatal(err)
	}
	run(a, b, a)

	for _, d := range []*testDevice{a, b} {
		msgs, err := d.st.CodelabStore().ListCodelabChatMessages(sess.ID)
		if err != nil || len(msgs) != 3 {
			t.Fatalf("device messages = %+v, err = %v", msgs, err)
		}
		if len(msgs[1].Citations) != 1 || len(msgs[1].TraceSummary) != 1 {
			t.Fatalf("citations/traces lost: %+v", msgs[1])
		}
	}

	// Zero-byte second sync (no re-emit loop).
	for _, d := range []*testDevice{a, b} {
		rep, err := d.eng.RunSync(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if s := rep.Modules[store.SyncModCodelab]; s.Pushed != 0 || s.Pulled != 0 {
			t.Fatalf("second sync moved data: %+v", s)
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
	if msgs, _ := a.st.CodelabStore().ListCodelabChatMessages(sess.ID); len(msgs) != 3 {
		t.Fatalf("snapshot restore lost chat messages: %+v", msgs)
	}

	// Deleting the session cascades tombstones to its messages on the other device.
	if err := a.st.CodelabStore().DeleteCodelabChatSession(sess.ID); err != nil {
		t.Fatal(err)
	}
	run(a, b, a)
	if msgs, _ := b.st.CodelabStore().ListCodelabChatMessages(sess.ID); len(msgs) != 0 {
		t.Fatalf("chat messages survived session delete: %+v", msgs)
	}
	if sessions, _ := b.st.CodelabStore().ListCodelabChatSessions(repo.ID); len(sessions) != 0 {
		t.Fatalf("chat session survived delete: %+v", sessions)
	}
}
