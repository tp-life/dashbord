package adapters_test

import (
	"context"
	"testing"
	"time"

	"dashbord/internal/store"
	moddevtools "github.com/tp-life/dashbord/modules/devtools"
	"github.com/tp-life/workbench/syncer"
)

func newDevtoolsDevice(t *testing.T, id string, be syncer.Backend, includeCreds bool) *testDevice {
	t.Helper()
	dev := newTestDevice(t, be, id, map[string]bool{store.SyncModDevtools: true})
	cfg, _ := dev.st.GetSyncSettings()
	cfg.SyncCredentials = includeCreds
	_, _ = dev.st.SaveSyncSettings(cfg)
	dev.eng.Register(newDevtoolsAdapter(dev.st))
	return dev
}

func TestDevtoolsSync_FullSuite(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	// Credentials sync OFF on both devices initially!
	devA := newDevtoolsDevice(t, "mac-a", be, false)
	devB := newDevtoolsDevice(t, "linux-b", be, false)

	// 1. Collection, folder, request, env, secret var created on A
	col, err := devA.st.DevtoolsStore().SaveDevtoolsCollection(moddevtools.DevtoolsCollection{
		Name: "User Service",
		Auth: moddevtools.DevtoolsAuth{Type: "bearer", Secret: "col-secret-A"},
	})
	if err != nil {
		t.Fatal(err)
	}
	folder, err := devA.st.DevtoolsStore().SaveDevtoolsFolder(moddevtools.DevtoolsFolder{CollectionID: col.ID, Name: "Auth"})
	if err != nil {
		t.Fatal(err)
	}
	req, err := devA.st.DevtoolsStore().SaveDevtoolsRequest(moddevtools.DevtoolsRequest{
		CollectionID: col.ID,
		FolderID:     folder.ID,
		Name:         "Login",
		Method:       "POST",
		URL:          "{{base}}/login",
		Headers:      []moddevtools.DevtoolsKV{{Key: "X-App", Value: "v1", Enabled: true}},
		Body:         moddevtools.DevtoolsRequestBody{Mode: "json", Raw: `{"u":"a"}`},
		Auth:         moddevtools.DevtoolsAuth{Type: "bearer", Secret: "req-secret-A"},
	})
	if err != nil {
		t.Fatal(err)
	}
	env, _ := devA.st.DevtoolsStore().SaveDevtoolsEnv(moddevtools.DevtoolsEnv{Name: "Prod"})
	secVar, _ := devA.st.DevtoolsStore().SaveDevtoolsVar(moddevtools.DevtoolsVar{
		Scope: "env", ScopeID: env.ID, Key: "api_token", Value: "secret-on-A", Secret: true, Enabled: true,
	})
	// Local history on A must NEVER leak to B
	_ = devA.st.DevtoolsStore().AddDevtoolsHistory(moddevtools.DevtoolsHistoryEntry{Method: "POST", URL: "http://localhost/login", StatusCode: 200})

	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)

	// Verify B received collection/folder/request/var WITHOUT secret values!
	varB, err := devB.st.DevtoolsStore().GetDevtoolsVar(secVar.ID, true)
	if err != nil || !varB.Secret || !varB.HasSecret || varB.Value != "" {
		t.Fatalf("secret var leaked or missing has_secret on B: %+v %v", varB, err)
	}
	reqB, err := devB.st.DevtoolsStore().GetDevtoolsRequest(req.ID, true)
	if err != nil || reqB.Auth.Secret != "" || !reqB.Auth.HasSecret {
		t.Fatalf("request auth secret leaked on B: %+v %v", reqB, err)
	}
	if histB, _ := devB.st.DevtoolsStore().ListDevtoolsHistory(10); len(histB) != 0 {
		t.Fatalf("local history leaked to B: %d", len(histB))
	}

	// 2. B sets its own local secret on secVar; A updates secVar's enabled flag -> remote apply MUST preserve B's local secret!
	_ = devB.st.DevtoolsStore().SetDevtoolsSecret(secVar.ID, "var_value", "local-secret-B")
	secVarA, _ := devA.st.DevtoolsStore().GetDevtoolsVar(secVar.ID, true)
	secVarA.Key = "api_token_v2"
	_, _ = devA.st.DevtoolsStore().SaveDevtoolsVar(*secVarA)
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)

	varB2, _ := devB.st.DevtoolsStore().GetDevtoolsVar(secVar.ID, true)
	if varB2.Key != "api_token_v2" || varB2.Value != "local-secret-B" {
		t.Fatalf("remote apply clobbered B's local secret: %+v", varB2)
	}

	// 3. Offline concurrent edits to different parts of same request: A edits Headers, B edits Body
	time.Sleep(2 * time.Millisecond)
	rA, _ := devA.st.DevtoolsStore().GetDevtoolsRequest(req.ID, true)
	rA.Headers = []moddevtools.DevtoolsKV{{Key: "X-App", Value: "v2-from-A", Enabled: true}}
	_, _ = devA.st.DevtoolsStore().SaveDevtoolsRequest(*rA)

	time.Sleep(2 * time.Millisecond)
	rB, _ := devB.st.DevtoolsStore().GetDevtoolsRequest(req.ID, true)
	rB.Body = moddevtools.DevtoolsRequestBody{Mode: "json", Raw: `{"u":"b-merged"}`}
	_, _ = devB.st.DevtoolsStore().SaveDevtoolsRequest(*rB)

	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)

	mergedA, _ := devA.st.DevtoolsStore().GetDevtoolsRequest(req.ID, false)
	mergedB, _ := devB.st.DevtoolsStore().GetDevtoolsRequest(req.ID, false)
	if len(mergedA.Headers) != 1 || mergedA.Headers[0].Value != "v2-from-A" || mergedA.Body.Raw != `{"u":"b-merged"}` {
		t.Fatalf("devA request merge mismatch: %+v", mergedA)
	}
	if len(mergedB.Headers) != 1 || mergedB.Headers[0].Value != "v2-from-A" || mergedB.Body.Raw != `{"u":"b-merged"}` {
		t.Fatalf("devB request merge mismatch: %+v", mergedB)
	}

	// 4. Child request arrives BEFORE its parent folder (ApplyRemote out-of-order test)
	adapterB := newDevtoolsAdapter(devB.st)
	f2, _ := devA.st.DevtoolsStore().SaveDevtoolsFolder(moddevtools.DevtoolsFolder{CollectionID: col.ID, Name: "LateFolder"})
	r2, _ := devA.st.DevtoolsStore().SaveDevtoolsRequest(moddevtools.DevtoolsRequest{CollectionID: col.ID, FolderID: f2.ID, Name: "ChildFirst", Method: "GET", URL: "https://x"})
	adapterA := newDevtoolsAdapter(devA.st)
	r2Rec, _ := adapterA.ExportEntity(ctx, "request", r2.ID, syncer.ExportOpts{})
	f2Rec, _ := adapterA.ExportEntity(ctx, "folder", f2.ID, syncer.ExportOpts{})
	if _, err := adapterB.ApplyRemote(ctx, *r2Rec, nil, syncer.ApplyOpts{}); err != nil {
		t.Fatalf("child request before folder failed: %v", err)
	}
	if _, err := adapterB.ApplyRemote(ctx, *f2Rec, nil, syncer.ApplyOpts{}); err != nil {
		t.Fatalf("late folder apply failed: %v", err)
	}
	gotR2, err := devB.st.DevtoolsStore().GetDevtoolsRequest(r2.ID, false)
	if err != nil || gotR2.FolderID != f2.ID {
		t.Fatalf("child request lost folder link: %+v %v", gotR2, err)
	}

	// Converge & verify 0-byte second sync
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)
	repA, err := devA.eng.RunSync(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := repA.Modules[store.SyncModDevtools]; ok && (s.Pushed != 0 || s.Pulled != 0) {
		t.Fatalf("expected 0-byte second sync on A, got pushed=%d pulled=%d", s.Pushed, s.Pulled)
	}

	// 5. Snapshot restore roundtrip before deletion
	snap, _ := adapterA.ExportAll(ctx, syncer.ExportOpts{})
	devC := newDevtoolsDevice(t, "dev-c", syncer.NewMemoryBackend(), false)
	adC := newDevtoolsAdapter(devC.st)
	res, err := adC.RestoreSnapshot(ctx, snap, syncer.ApplyOpts{})
	if err != nil || res.Skipped != 0 || res.Restored == 0 {
		t.Fatalf("snapshot restore failed: %+v %v", res, err)
	}
	if reqsC, _ := devC.st.DevtoolsStore().ListDevtoolsRequests(col.ID); len(reqsC) != 2 {
		t.Fatalf("snapshot restore lost requests: %d", len(reqsC))
	}

	// 6. Delete collection cascades tombstones cleanly leaving zero residue on B
	_ = devA.st.DevtoolsStore().DeleteDevtoolsCollection(col.ID)
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	if colsB, _ := devB.st.DevtoolsStore().ListDevtoolsCollections(false); len(colsB) != 0 {
		t.Fatalf("collection residue on B: %d", len(colsB))
	}
	if foldersB, _ := devB.st.DevtoolsStore().ListDevtoolsFolders(""); len(foldersB) != 0 {
		t.Fatalf("folder residue on B: %d", len(foldersB))
	}
	if reqsB, _ := devB.st.DevtoolsStore().ListDevtoolsRequests(""); len(reqsB) != 0 {
		t.Fatalf("request residue on B: %d", len(reqsB))
	}
}
