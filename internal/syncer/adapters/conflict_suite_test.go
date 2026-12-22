package adapters_test

import (
	"bytes"
	"context"
	"encoding/json"
	deploystore "github.com/tp-life/dashbord/modules/deploy/store"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dashbord/internal/store"
	"dashbord/internal/syncer/adapters"
	hostmodel "github.com/tp-life/dashbord/modules/hostkit/model"
	modhot "github.com/tp-life/dashbord/modules/hot"
	modnotes "github.com/tp-life/dashbord/modules/notes"
	modschedule "github.com/tp-life/dashbord/modules/schedule"
	"github.com/tp-life/workbench/syncer"

	"github.com/go-chi/chi/v5"
)

func newFullTestDevice(t *testing.T, be syncer.Backend, name string, mods map[string]bool, includeCreds bool) *testDevice {
	t.Helper()
	dev := newTestDevice(t, be, name, mods)
	cfg, _ := dev.st.GetSyncSettings()
	cfg.SyncCredentials = includeCreds
	_, _ = dev.st.SaveSyncSettings(cfg)

	dev.eng.Register(newProjectsAdapter(dev.st))
	dev.eng.Register(deploystore.NewHostsAdapter(dev.st.DeployStore()))
	dev.eng.Register(adapters.NewTailscaleAdapter(dev.st))
	dev.eng.Register(adapters.NewPreferencesAdapter(dev.st))
	dev.eng.Register(adapters.NewPluginsAdapter(dev.st))
	dev.eng.Register(newWarningsAdapter(dev.st))
	dev.eng.Register(newHotAdapter(dev.st))
	dev.eng.Register(newPracticeAdapter(dev.st))
	dev.eng.Register(newCodelabAdapter(dev.st))
	dev.eng.Register(newDevtoolsAdapter(dev.st))
	return dev
}

func TestUpdateNoteNoOpDoesNotBumpTimestampOrOutbox(t *testing.T) {
	be := syncer.NewMemoryBackend()
	dev := newTestDevice(t, be, "Mac-A", map[string]bool{store.SyncModNotes: true})
	ctx := context.Background()

	n, err := dev.st.NotesStore().CreateNote(modnotes.Note{Title: "稳定笔记", Content: "原始正文"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dev.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	before, _ := dev.st.NotesStore().GetNote(n.ID)
	time.Sleep(20 * time.Millisecond)

	// Re-saving exact same title and content MUST be a complete no-op!
	sameTitle := "稳定笔记"
	sameContent := "原始正文"
	after, err := dev.st.NotesStore().UpdateNote(n.ID, modnotes.NotePatch{Title: &sameTitle, Content: &sameContent})
	if err != nil {
		t.Fatal(err)
	}
	if !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("no-op UpdateNote bumped updated_at: before=%v after=%v", before.UpdatedAt, after.UpdatedAt)
	}
	outbox, _ := dev.st.ListSyncOutbox(store.SyncModNotes)
	if len(outbox) != 0 {
		t.Fatalf("no-op UpdateNote polluted sync_outbox: %+v", outbox)
	}
	st, _ := dev.st.GetSyncState(store.SyncModNotes, "note", n.ID)
	if st != nil && st.LocalDirty {
		t.Fatalf("no-op UpdateNote marked sync_state LocalDirty=true")
	}
}

func TestNotesFakeDirtyFastForwardZeroConflict(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModNotes: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	n, err := devA.st.NotesStore().CreateNote(modnotes.Note{Title: "无冲突测试", Content: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)

	// Simulate an erroneous LocalDirty=true on B without actually changing content!
	devB.st.RecordSyncChange(store.SyncModNotes, "note", n.ID, false)

	// Meanwhile A genuinely edits the note and syncs.
	v2 := "来自 Mac-A 的真实更新 v2"
	if _, err := devA.st.NotesStore().UpdateNote(n.ID, modnotes.NotePatch{Content: &v2}); err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)

	// B syncs: three-way hash check sees localHash == base.BaseHash -> clean fast-forward, ZERO conflict!
	repB, err := devB.eng.RunSync(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if repB.Modules[store.SyncModNotes].Conflicts != 0 {
		t.Fatalf("expected 0 conflicts when local content hash matches base, got %d", repB.Modules[store.SyncModNotes].Conflicts)
	}
	gotB, _ := devB.st.NotesStore().GetNote(n.ID)
	if gotB.Content != v2 {
		t.Fatalf("expected B to fast-forward to %q, got %q", v2, gotB.Content)
	}
	listB, _ := devB.st.NotesStore().ListAllNotesForSync()
	if len(listB) != 1 {
		t.Fatalf("expected exactly 1 note on B (no fake conflict copy), got %d", len(listB))
	}
}

func TestNotesTrueConflictNewerLocalWinsAndBothPushedDeterministic(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModNotes: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	n, err := devA.st.NotesStore().CreateNote(modnotes.Note{Title: "设计文档", Content: "初始内容"})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)

	// A edits FIRST (earlier HLC) and pushes.
	bodyA := "Mac-A 较早的离线修改"
	_, _ = devA.st.NotesStore().UpdateNote(n.ID, modnotes.NotePatch{Content: &bodyA})
	_, _ = devA.eng.RunSync(ctx, nil)

	time.Sleep(25 * time.Millisecond)

	// B edits LATER (newer real HLC) while offline, then syncs!
	bodyB := "Mac-B 更新的离线修改"
	_, _ = devB.st.NotesStore().UpdateNote(n.ID, modnotes.NotePatch{Content: &bodyB})
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)

	// Newer edit (Mac-B) MUST keep the main note on BOTH devices!
	mainA, _ := devA.st.NotesStore().GetNote(n.ID)
	mainB, _ := devB.st.NotesStore().GetNote(n.ID)
	if mainA.Content != bodyB || mainB.Content != bodyB {
		t.Fatalf("expected newer edit (B) to win main note on both devices: A=%q B=%q", mainA.Content, mainB.Content)
	}
	// Both devices have main + 1 conflict copy with identical content & title.
	listA, _ := devA.st.NotesStore().ListAllNotesForSync()
	listB, _ := devB.st.NotesStore().ListAllNotesForSync()
	if len(listA) != 2 || len(listB) != 2 {
		t.Fatalf("expected 2 notes on both devices, got A=%d B=%d", len(listA), len(listB))
	}

	// Zero-ping-pong verification.
	be.ResetStats()
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes uploaded after convergence, got %d", be.UploadedBytes)
	}
}

func TestEditWinsOverConcurrentDeleteAcrossModules(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModSchedule: true, store.SyncModProjects: true, store.SyncModPractice: true}
	devA := newFullTestDevice(t, be, "Mac-A", mods, false)
	devB := newFullTestDevice(t, be, "Mac-B", mods, false)
	ctx := context.Background()

	// Seed 1 schedule event + 1 practice draft on A -> sync to B.
	start := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	ev, err := devA.st.ScheduleStore().CreateScheduleEvent(modschedule.ScheduleEvent{Title: "评审会", StartAt: start, EndAt: start.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if err := devA.st.PracticeStore().SavePracticeDraft("two-sum", "func twoSum() { /* v1 */ }"); err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)

	// Scenario 1: A deletes event offline, B edits event offline (even earlier!) -> Edit MUST win!
	evEdit, _ := devB.st.ScheduleStore().GetScheduleEvent(ev.ID)
	evEdit.Title = "评审会（已更新议程）"
	if _, err := devB.st.ScheduleStore().UpdateScheduleEvent(ev.ID, *evEdit); err != nil {
		t.Fatal(err)
	}
	time.Sleep(15 * time.Millisecond)
	if err := devA.st.ScheduleStore().DeleteScheduleEvent(ev.ID); err != nil {
		t.Fatal(err)
	}

	// Scenario 2: B deletes practice draft offline, A edits practice draft offline -> Edit MUST win!
	if err := devB.st.PracticeStore().SyncDeletePracticeDraft("two-sum"); err != nil {
		t.Fatal(err)
	}
	devB.st.RecordSyncChange(store.SyncModPractice, "draft", "two-sum", true)
	if err := devA.st.PracticeStore().SavePracticeDraft("two-sum", "func twoSum() { /* v2 edited on A */ }"); err != nil {
		t.Fatal(err)
	}

	// Sync A -> B -> A.
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)

	// Both devices MUST retain the edited event AND the edited draft!
	gotEvA, errA := devA.st.ScheduleStore().GetScheduleEvent(ev.ID)
	gotEvB, errB := devB.st.ScheduleStore().GetScheduleEvent(ev.ID)
	if errA != nil || errB != nil || gotEvA.Title != "评审会（已更新议程）" || gotEvB.Title != "评审会（已更新议程）" {
		t.Fatalf("Edit-Wins failed for schedule event: errA=%v errB=%v A=%+v B=%+v", errA, errB, gotEvA, gotEvB)
	}
	gotDraftA, errDA := devA.st.PracticeStore().GetPracticeDraft("two-sum")
	gotDraftB, errDB := devB.st.PracticeStore().GetPracticeDraft("two-sum")
	if errDA != nil || errDB != nil || !strings.Contains(gotDraftA.Code, "v2 edited on A") || gotDraftA.Code != gotDraftB.Code {
		t.Fatalf("Edit-Wins failed for practice draft: errA=%v errB=%v A=%+v B=%+v", errDA, errDB, gotDraftA, gotDraftB)
	}

	// Conflict Center on B MUST have delete_vs_edit records for both!
	confsB, _ := devB.st.ListSyncConflicts(true)
	foundEvConf, foundDraftConf := false, false
	for _, c := range confsB {
		if c.Module == store.SyncModSchedule && c.EntityID == ev.ID && c.Kind == "delete_vs_edit" {
			foundEvConf = true
		}
		if c.Module == store.SyncModPractice && c.EntityID == "two-sum" && c.Kind == "delete_vs_edit" {
			foundDraftConf = true
		}
	}
	if !foundEvConf || !foundDraftConf {
		t.Fatalf("expected delete_vs_edit conflicts on B, got %+v", confsB)
	}

	// Zero-ping-pong verification.
	be.ResetStats()
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes uploaded after Edit-Wins convergence, got %d", be.UploadedBytes)
	}
}

func TestBothPushedConcurrentFieldMergeHotSource(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModHot: true, store.SyncModTailscale: true}
	devA := newFullTestDevice(t, be, "Mac-A", mods, false)
	devB := newFullTestDevice(t, be, "Mac-B", mods, false)
	ctx := context.Background()

	// Seed hot source on A -> sync to B.
	if _, err := devA.st.HotStore().UpsertHotSource(modhot.HotSourceConfig{ID: "hn", Enabled: true, Sort: 1, IntervalS: 300}); err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)

	// Offline concurrent edits on different fields: A changes Enabled=false, B changes IntervalS=600.
	if _, err := devA.st.HotStore().UpsertHotSource(modhot.HotSourceConfig{ID: "hn", Enabled: false, Sort: 1, IntervalS: 300}); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.st.HotStore().UpsertHotSource(modhot.HotSourceConfig{ID: "hn", Enabled: true, Sort: 1, IntervalS: 600}); err != nil {
		t.Fatal(err)
	}

	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)

	srcA, _ := devA.st.HotStore().GetHotSource("hn")
	srcB, _ := devB.st.HotStore().GetHotSource("hn")
	if srcA.Enabled != false || srcA.IntervalS != 600 || srcB.Enabled != false || srcB.IntervalS != 600 {
		t.Fatalf("hot source field merge lost non-overlapping edit: A=%+v B=%+v", srcA, srcB)
	}
}

func TestConflictResolutionAPIKeepLocalUseRemoteAndSecretRedaction(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModHosts: true}
	devA := newFullTestDevice(t, be, "Mac-A", mods, true)
	devB := newFullTestDevice(t, be, "Mac-B", mods, true)
	ctx := context.Background()

	// A creates a host with secret password -> sync to B.
	h, err := devA.st.DeployStore().CreateHost(hostmodel.HostInput{
		Name: "prod-1", Host: "10.0.0.1", Port: 22, Username: "root",
		AuthType: "password", Password: "super-secret-password-A",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)

	// B edits offline earlier -> A edits offline later and pushes -> B pulls (A wins LWW, B's version saved in Conflict Center).
	if _, err := devB.st.DeployStore().UpdateHost(h.ID, hostmodel.HostInput{
		Name: "prod-1-from-B", Host: "10.0.0.1", Port: 2222, Username: "root",
		AuthType: "password", Password: "super-secret-password-B",
	}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(25 * time.Millisecond)
	if _, err := devA.st.DeployStore().UpdateHost(h.ID, hostmodel.HostInput{
		Name: "prod-1-from-A", Host: "10.0.0.1", Port: 22, Username: "root",
		AuthType: "password", Password: "super-secret-password-A2",
	}); err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)

	// Mount HTTP router on B and inspect GET /sync/conflicts.
	r := chi.NewRouter()
	devB.eng.Mount(r)

	req := httptest.NewRequest(http.MethodGet, "/sync/conflicts", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /sync/conflicts status=%d body=%s", rec.Code, rec.Body.String())
	}
	// Secret passwords MUST be redacted in UI API response!
	bodyStr := rec.Body.String()
	if strings.Contains(bodyStr, "super-secret-password") {
		t.Fatalf("conflict API leaked plaintext password in response: %s", bodyStr)
	}
	var listResp struct {
		Conflicts []syncer.ConflictView `json:"conflicts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil || len(listResp.Conflicts) != 1 {
		t.Fatalf("expected 1 host conflict, got err=%v len=%d", err, len(listResp.Conflicts))
	}
	cid := listResp.Conflicts[0].ID

	// GET detail endpoint.
	reqDet := httptest.NewRequest(http.MethodGet, "/sync/conflicts/"+cid, nil)
	recDet := httptest.NewRecorder()
	r.ServeHTTP(recDet, reqDet)
	if recDet.Code != http.StatusOK || strings.Contains(recDet.Body.String(), "super-secret-password") {
		t.Fatalf("GET /sync/conflicts/{id} failed or leaked secret: code=%d", recDet.Code)
	}

	// User on B chooses "keep_local" to restore B's overwritten version (prod-1-from-B, port 2222) and sync to A!
	resBody := bytes.NewBufferString(`{"action":"keep_local"}`)
	reqRes := httptest.NewRequest(http.MethodPost, "/sync/conflicts/"+cid+"/resolve", resBody)
	recRes := httptest.NewRecorder()
	r.ServeHTTP(recRes, reqRes)
	if recRes.Code != http.StatusOK {
		t.Fatalf("POST resolve failed: code=%d body=%s", recRes.Code, recRes.Body.String())
	}

	// Sync B -> A and verify BOTH devices now converge to prod-1-from-B (port 2222) with password intact!
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)

	gotA, _ := devA.st.DeployStore().GetHost(h.ID)
	gotB, _ := devB.st.DeployStore().GetHost(h.ID)
	if gotA.Name != "prod-1-from-B" || gotA.Port != 2222 || gotA.Password != "super-secret-password-B" {
		t.Fatalf("A did not converge after keep_local resolution: %+v", gotA)
	}
	if gotB.Name != "prod-1-from-B" || gotB.Port != 2222 || gotB.Password != "super-secret-password-B" {
		t.Fatalf("B mismatch after keep_local resolution: %+v", gotB)
	}

	// Zero-ping-pong verification.
	be.ResetStats()
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes uploaded after resolution convergence, got %d", be.UploadedBytes)
	}
}
