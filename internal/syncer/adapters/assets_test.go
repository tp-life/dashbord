package adapters_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/syncer"

	"dashbord/internal/store"
	modassets "dashbord/modules/assets"
)

func newAssetsPair(t *testing.T, syncCreds bool) (*testDevice, *testDevice, *syncer.MemoryBackend) {
	t.Helper()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModAssets: true}
	devA := newTestDevice(t, be, "Mac-A", mods)
	devB := newTestDevice(t, be, "Linux-B", mods)
	for _, d := range []*testDevice{devA, devB} {
		if err := d.st.SyncLegacyModuleSchemaBaseline(); err != nil {
			t.Fatal(err)
		}
		wb, err := d.st.WorkbenchStore()
		if err != nil {
			t.Fatal(err)
		}
		if err := wb.MigrateModule("assets", modassets.Migrations()); err != nil {
			t.Fatal(err)
		}
		cfg, _ := d.st.GetSyncSettings()
		cfg.SyncCredentials = syncCreds
		if _, err := d.st.SaveSyncSettings(cfg); err != nil {
			t.Fatal(err)
		}
		d.eng.Register(newAssetsAdapter(d.st))
	}
	return devA, devB, be
}

func assertZeroAssetsResync(t *testing.T, devs ...*testDevice) {
	t.Helper()
	for _, d := range devs {
		rep, err := d.eng.RunSync(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if m := rep.Modules[store.SyncModAssets]; m.Pushed != 0 {
			t.Fatalf("expected 0-byte second sync for assets, got %+v", m)
		}
	}
}

func TestAssetsBidirectionalCRUDCredentialsAndZeroByteResync(t *testing.T) {
	devA, devB, _ := newAssetsPair(t, false) // credentials OFF

	// Create S3 source with secret + local volume with machine-local path on A.
	s3Src, err := devA.st.AssetsStore().CreateAssetSource(modassets.AssetSource{
		Name:            "R2 桶",
		Kind:            modassets.AssetSourceS3,
		Provider:        "r2",
		Endpoint:        "https://acc.r2.cloudflarestorage.com",
		Bucket:          "media",
		AccessKey:       "ak-1",
		SecretKey:       "top-secret-A",
		AllowedPrefixes: []string{"assets/"},
		IsDefault:       true,
	})
	if err != nil {
		t.Fatal(err)
	}
	locSrc, err := devA.st.AssetsStore().CreateAssetSource(modassets.AssetSource{
		Name:          "NAS 剪辑盘",
		Kind:          modassets.AssetSourceLocal,
		LocalRootPath: "/Volumes/NAS/Footage",
	})
	if err != nil {
		t.Fatal(err)
	}

	grp, err := devA.st.AssetsStore().CreateAssetTagGroup("情绪", "#f59e0b", 0)
	if err != nil {
		t.Fatal(err)
	}
	tag1, err := devA.st.AssetsStore().CreateAssetTag("燃", grp.ID, "#ef4444", 0)
	if err != nil {
		t.Fatal(err)
	}
	a1, _, err := devA.st.AssetsStore().UpsertAsset(modassets.Asset{
		SourceID:    s3Src.ID,
		ObjectKey:   "assets/intro.mp4",
		Kind:        modassets.AssetKindVideo,
		SizeBytes:   123456,
		Width:       1920,
		Height:      1080,
		DurationMs:  12000,
		LicenseType: modassets.AssetLicenseCC0,
		Note:        "片头航拍",
	}, []string{tag1.ID})
	if err != nil {
		t.Fatal(err)
	}
	coll, err := devA.st.AssetsStore().CreateAssetCollection(modassets.AssetCollection{
		Name:      "EP01 素材包",
		ProjectID: "missing-project-weak-ref", // cross-module weak reference
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := devA.st.AssetsStore().AddAssetsToCollection(coll.ID, []string{a1.ID}); err != nil {
		t.Fatal(err)
	}
	mk1, err := devA.st.AssetsStore().CreateAssetMarker(modassets.AssetMarker{
		AssetID: a1.ID, StartMs: 1500, EndMs: 4000, Label: "卡点1", Note: "重音切换",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := devA.st.AssetsStore().CreateAssetSavedFilter(modassets.AssetSavedFilter{
		Name: "竖屏视频", Query: map[string]any{"kind": "video", "aspect": "9:16"},
	}); err != nil {
		t.Fatal(err)
	}

	runSyncs(t, devA, devB)

	// Verify B received metadata, did NOT receive SecretKey, and did NOT receive A's local path.
	s3B, err := devB.st.AssetsStore().GetAssetSource(s3Src.ID, true)
	if err != nil || s3B.Name != "R2 桶" || s3B.SecretKey != "" {
		t.Fatalf("S3 source on B should omit secret when SyncCredentials=false: %+v err=%v", s3B, err)
	}
	locB, err := devB.st.AssetsStore().GetAssetSource(locSrc.ID, false)
	if err != nil || locB.LocalRootPath != "" {
		t.Fatalf("local source on B must not inherit A's LocalRootPath: %+v err=%v", locB, err)
	}
	// B binds its own local path and its own secret locally.
	if err := devB.st.AssetsStore().SaveAssetLocalBinding(modassets.AssetLocalBinding{
		SourceID: locSrc.ID, LocalRootPath: "/mnt/nas/footage",
	}); err != nil {
		t.Fatal(err)
	}
	a1B, err := devB.st.AssetsStore().GetAsset(a1.ID)
	if err != nil || a1B.Note != "片头航拍" || len(a1B.TagIDs) != 1 || a1B.MarkerCount != 1 {
		t.Fatalf("asset on B: %+v err=%v", a1B, err)
	}
	// Verify FTS search on B finds synced marker text.
	if res, total, err := devB.st.AssetsStore().ListAssets(modassets.AssetQuery{Q: "重音切换"}); err != nil || total != 1 || res[0].ID != a1.ID {
		t.Fatalf("FTS search on B failed: total=%d err=%v", total, err)
	}

	// Zero-byte second sync on both devices!
	assertZeroAssetsResync(t, devA, devB)

	// Verify B's local binding survived untouched after resync.
	locBAgain, _ := devB.st.AssetsStore().GetAssetSource(locSrc.ID, false)
	if locBAgain.LocalRootPath != "/mnt/nas/footage" {
		t.Fatalf("B local path lost: %q", locBAgain.LocalRootPath)
	}

	// Verify deleting marker on B propagates to A.
	if err := devB.st.AssetsStore().DeleteAssetMarker(mk1.ID); err != nil {
		t.Fatal(err)
	}
	runSyncs(t, devB, devA)
	if mks, _ := devA.st.AssetsStore().ListAssetMarkers(a1.ID); len(mks) != 0 {
		t.Fatalf("expected marker deleted on A, got %+v", mks)
	}
	assertZeroAssetsResync(t, devA, devB)
}

func TestAssetsOfflineConcurrencyFieldAndSetMerge(t *testing.T) {
	devA, devB, _ := newAssetsPair(t, true) // credentials ON

	src, err := devA.st.AssetsStore().CreateAssetSource(modassets.AssetSource{
		Name: "COS", Kind: modassets.AssetSourceS3, Provider: "cos",
		Endpoint: "https://cos.ap-shanghai.myqcloud.com", Bucket: "b1", AccessKey: "ak", SecretKey: "sk-synced",
	})
	if err != nil {
		t.Fatal(err)
	}
	tBase, _ := devA.st.AssetsStore().CreateAssetTag("基础", "", "", 0)
	tA, _ := devA.st.AssetsStore().CreateAssetTag("夜景", "", "", 0)
	tB, _ := devA.st.AssetsStore().CreateAssetTag("航拍", "", "", 0)

	asset, _, err := devA.st.AssetsStore().UpsertAsset(modassets.Asset{
		SourceID: src.ID, ObjectKey: "clips/city.mp4", Kind: modassets.AssetKindVideo, Title: "原标题", Note: "原备注",
	}, []string{tBase.ID})
	if err != nil {
		t.Fatal(err)
	}

	runSyncs(t, devA, devB)

	// Verify secret synced when SyncCredentials=true.
	srcB, err := devB.st.AssetsStore().GetAssetSource(src.ID, true)
	if err != nil || srcB.SecretKey != "sk-synced" {
		t.Fatalf("expected synced secret on B, got %q err=%v", srcB.SecretKey, err)
	}

	// Concurrent offline edits: A updates title + adds tag tA; B updates note + adds tag tB; both add independent markers.
	newTitle := "赛博夜景"
	tagsA := []string{tBase.ID, tA.ID}
	if _, err := devA.st.AssetsStore().UpdateAsset(asset.ID, modassets.AssetPatch{Title: &newTitle, TagIDs: &tagsA}); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.st.AssetsStore().CreateAssetMarker(modassets.AssetMarker{AssetID: asset.ID, StartMs: 1000, Label: "A打点"}); err != nil {
		t.Fatal(err)
	}

	newNote := "60帧慢动作很稳"
	tagsB := []string{tBase.ID, tB.ID}
	if _, err := devB.st.AssetsStore().UpdateAsset(asset.ID, modassets.AssetPatch{Note: &newNote, TagIDs: &tagsB}); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.st.AssetsStore().CreateAssetMarker(modassets.AssetMarker{AssetID: asset.ID, StartMs: 5000, Label: "B打点"}); err != nil {
		t.Fatal(err)
	}

	runSyncs(t, devA, devB, devA)

	gotA, _ := devA.st.AssetsStore().GetAsset(asset.ID)
	gotB, _ := devB.st.AssetsStore().GetAsset(asset.ID)
	for name, g := range map[string]modassets.Asset{"A": gotA, "B": gotB} {
		if g.Title != "赛博夜景" || g.Note != "60帧慢动作很稳" || len(g.TagIDs) != 3 || g.MarkerCount != 2 {
			t.Fatalf("concurrent merge on %s failed: title=%q note=%q tags=%v markers=%d", name, g.Title, g.Note, g.TagIDs, g.MarkerCount)
		}
	}
	assertZeroAssetsResync(t, devA, devB)
}

func TestAssetsOfflineDualScanDeterminismAndSnapshotRoundtrip(t *testing.T) {
	devA, devB, _ := newAssetsPair(t, false)

	src, err := devA.st.AssetsStore().CreateAssetSource(modassets.AssetSource{
		Name: "OSS", Kind: modassets.AssetSourceS3, Provider: "oss",
		Endpoint: "https://oss-cn-hangzhou.aliyuncs.com", Bucket: "b", AccessKey: "ak", SecretKey: "sk-local-a",
	})
	if err != nil {
		t.Fatal(err)
	}
	runSyncs(t, devA, devB)

	// Both devices scan the same OSS object independently offline -> deterministic UUIDv5 ID matches!
	aA, _, err := devA.st.AssetsStore().UpsertAsset(modassets.Asset{SourceID: src.ID, ObjectKey: "covers/ep01.png", Kind: modassets.AssetKindImage, SizeBytes: 4096}, nil)
	if err != nil {
		t.Fatal(err)
	}
	aB, _, err := devB.st.AssetsStore().UpsertAsset(modassets.Asset{SourceID: src.ID, ObjectKey: "covers/ep01.png", Kind: modassets.AssetKindImage, SizeBytes: 4096}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if aA.ID != aB.ID {
		t.Fatalf("deterministic asset IDs must match: %s vs %s", aA.ID, aB.ID)
	}
	runSyncs(t, devA, devB, devA)
	if _, total, _ := devA.st.AssetsStore().ListAssets(modassets.AssetQuery{}); total != 1 {
		t.Fatalf("expected 1 converged asset, got %d", total)
	}

	// Snapshot & restore roundtrip: preserves local secret when IncludeCredentials=false and rebuilds FTS.
	adapterA := newAssetsAdapter(devA.st)
	recs, err := adapterA.ExportAll(context.Background(), syncer.ExportOpts{IncludeCredentials: false})
	if err != nil {
		t.Fatal(err)
	}
	res, err := adapterA.RestoreSnapshot(context.Background(), recs, syncer.ApplyOpts{IncludeCredentials: false})
	if err != nil || res.Restored != len(recs) {
		t.Fatalf("restore snapshot: %+v err=%v", res, err)
	}
	restoredSrc, err := devA.st.AssetsStore().GetAssetSource(src.ID, true)
	if err != nil || restoredSrc.SecretKey != "sk-local-a" {
		t.Fatalf("expected preserved local secret after restore, got %q err=%v", restoredSrc.SecretKey, err)
	}
	if found, total, _ := devA.st.AssetsStore().ListAssets(modassets.AssetQuery{Q: "ep01"}); total != 1 || len(found) != 1 {
		t.Fatalf("FTS after snapshot restore failed: total=%d", total)
	}
}

func TestAssetsDuplicateMergeSyncsCleanlyWithZeroByteResync(t *testing.T) {
	devA, devB, be := newAssetsPair(t, false)
	ctx := context.Background()

	src, _ := devA.st.AssetsStore().CreateAssetSource(modassets.AssetSource{
		Name: "统一桶", Kind: modassets.AssetSourceS3, Endpoint: "https://oss.example", Bucket: "b", AccessKey: "ak", SecretKey: "sk",
	})
	t1, _ := devA.st.AssetsStore().CreateAssetTag("主标签", "", "", 0)
	t2, _ := devA.st.AssetsStore().CreateAssetTag("副标签", "", "", 0)
	dupHash := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	a1, _, _ := devA.st.AssetsStore().UpsertAsset(modassets.Asset{
		SourceID: src.ID, ObjectKey: "a.mp4", Kind: modassets.AssetKindVideo, Title: "主片", Filename: "a.mp4", SizeBytes: 500, SHA256: dupHash,
	}, []string{t1.ID})
	a2, _, _ := devA.st.AssetsStore().UpsertAsset(modassets.Asset{
		SourceID: src.ID, ObjectKey: "b.mp4", Kind: modassets.AssetKindVideo, Title: "副本", Filename: "b.mp4", SizeBytes: 500, SHA256: dupHash,
	}, []string{t2.ID})
	coll, _ := devA.st.AssetsStore().CreateAssetCollection(modassets.AssetCollection{Name: "项目包"})
	_ = devA.st.AssetsStore().AddAssetsToCollection(coll.ID, []string{a2.ID})
	mk, _ := devA.st.AssetsStore().CreateAssetMarker(modassets.AssetMarker{AssetID: a2.ID, StartMs: 1000, Label: "打点"})

	// Initial sync so B has the pre-merge state
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Device A merges a2 into a1 (soft-trash)
	if _, _, err := devA.st.AssetsStore().MergeDuplicateAssets(a1.ID, []string{a2.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Verify Device B converged completely
	keptB, err := devB.st.AssetsStore().GetAsset(a1.ID)
	if err != nil || len(keptB.TagIDs) != 2 {
		t.Fatalf("device B kept asset missing unioned tags: %+v err=%v", keptB, err)
	}
	dupB, err := devB.st.AssetsStore().GetAsset(a2.ID)
	if err != nil || dupB.TrashedAt == nil {
		t.Fatalf("device B duplicate should be trashed: %+v err=%v", dupB, err)
	}
	markersB, _ := devB.st.AssetsStore().ListAssetMarkers(a1.ID)
	if len(markersB) != 1 || markersB[0].ID != mk.ID {
		t.Fatalf("device B marker not migrated to kept asset: %+v", markersB)
	}
	collItemsB, _ := devB.st.AssetsStore().ListAssetCollectionItems(coll.ID)
	if len(collItemsB) != 1 || collItemsB[0].AssetID != a1.ID {
		t.Fatalf("device B collection membership not migrated: %+v", collItemsB)
	}

	// Second sync must upload 0 bytes!
	be.ResetStats()
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes on second sync after duplicate merge, got %d", be.UploadedBytes)
	}
}

// scanAssetsOn scans a source through the module of one device.
func scanAssetsOn(t *testing.T, d *testDevice, sourceID string) {
	t.Helper()
	r := chi.NewRouter()
	modassets.NewWithStore(d.st.AssetsStore(), t.TempDir()).Mount(r)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/assets/sources/"+sourceID+"/scan", strings.NewReader(`{}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("scan: %d %s", rec.Code, rec.Body.String())
	}
}

// Two machines hold the same local volume with different mtimes: scanning on either must not touch the
// synced rows of the other.
func TestAssetsLocalVolumeScansDoNotPingPong(t *testing.T) {
	devA, devB, _ := newAssetsPair(t, false)
	src, err := devA.st.AssetsStore().CreateAssetSource(modassets.AssetSource{Name: "剪辑盘", Kind: modassets.AssetSourceLocal})
	if err != nil {
		t.Fatal(err)
	}
	runSyncs(t, devA, devB)
	for i, d := range []*testDevice{devA, devB} {
		root := t.TempDir()
		p := filepath.Join(root, "clip.bin")
		if err := os.WriteFile(p, []byte("same bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
		mtime := time.Date(2026, 1, 1+i, 0, 0, 0, 0, time.UTC)
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		if err := d.st.AssetsStore().SaveAssetLocalBinding(modassets.AssetLocalBinding{SourceID: src.ID, LocalRootPath: root}); err != nil {
			t.Fatal(err)
		}
		scanAssetsOn(t, d, src.ID) // both offline
	}
	runSyncs(t, devA, devB, devA)
	if cs, err := devA.st.ListSyncConflicts(false); err != nil || len(cs) != 0 {
		t.Fatalf("identical files must not conflict: %+v err=%v", cs, err)
	}
	for range 2 {
		scanAssetsOn(t, devA, src.ID)
		scanAssetsOn(t, devB, src.ID)
		assertZeroAssetsResync(t, devA, devB, devA)
	}
}

func TestAssetsIgnoreListSync(t *testing.T) {
	devA, devB, _ := newAssetsPair(t, false)
	src, err := devA.st.AssetsStore().CreateAssetSource(modassets.AssetSource{Name: "剪辑盘", Kind: modassets.AssetSourceLocal})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, key := range []string{"both.bin", "a.bin", "gone.bin"} {
		a, _, err := devA.st.AssetsStore().UpsertAsset(modassets.Asset{SourceID: src.ID, ObjectKey: key, SizeBytes: 1}, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids[key] = a.ID
	}
	runSyncs(t, devA, devB)
	ignored := func(d *testDevice) map[string]bool {
		t.Helper()
		list, err := d.st.AssetsStore().ListAssetIgnoredKeys(src.ID)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]bool{}
		for _, k := range list {
			m[k.ObjectKey] = true
		}
		return m
	}

	// Offline on both: the same file, plus one only on A.
	for d, keys := range map[*testDevice][]string{devA: {"both.bin", "a.bin"}, devB: {"both.bin"}} {
		for _, key := range keys {
			if err := d.st.AssetsStore().HardDeleteAsset(ids[key], true); err != nil {
				t.Fatal(err)
			}
		}
	}
	runSyncs(t, devA, devB, devA)
	for name, d := range map[string]*testDevice{"A": devA, "B": devB} {
		if got := ignored(d); len(got) != 2 || !got["both.bin"] || !got["a.bin"] {
			t.Fatalf("ignore list on %s: %v", name, got)
		}
		if _, total, _ := d.st.AssetsStore().ListAssets(modassets.AssetQuery{}); total != 1 {
			t.Fatalf("assets on %s: %d", name, total)
		}
	}
	if cs, err := devA.st.ListSyncConflicts(false); err != nil || len(cs) != 0 {
		t.Fatalf("same decision on both devices must not conflict: %+v err=%v", cs, err)
	}
	assertZeroAssetsResync(t, devA, devB)

	// Snapshot round trip keeps the list.
	ad := newAssetsAdapter(devB.st)
	recs, err := ad.ExportAll(context.Background(), syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := ad.RestoreSnapshot(context.Background(), recs, syncer.ApplyOpts{}); err != nil || res.Restored != len(recs) {
		t.Fatalf("restore: %+v err=%v", res, err)
	}
	if got := ignored(devB); len(got) != 2 {
		t.Fatalf("ignore list after restore: %v", got)
	}
	assertZeroAssetsResync(t, devA, devB)

	// Restoring on B reaches A; deleting the source clears the rest everywhere.
	if n, err := devB.st.AssetsStore().UnignoreAssetKeys(src.ID, []string{ids["a.bin"]}); err != nil || n != 1 {
		t.Fatalf("unignore: %d %v", n, err)
	}
	runSyncs(t, devB, devA)
	if got := ignored(devA); len(got) != 1 || !got["both.bin"] {
		t.Fatalf("ignore list on A after restore on B: %v", got)
	}
	if err := devA.st.AssetsStore().DeleteAssetSource(src.ID, true); err != nil {
		t.Fatal(err)
	}
	runSyncs(t, devA, devB)
	if got := ignored(devB); len(got) != 0 {
		t.Fatalf("ignore list must go with its source: %v", got)
	}
	assertZeroAssetsResync(t, devA, devB)
}

func TestAssetsTagRenameAndSourcePurgeSync(t *testing.T) {
	devA, devB, _ := newAssetsPair(t, false)
	src, err := devA.st.AssetsStore().CreateAssetSource(modassets.AssetSource{Name: "剪辑盘", Kind: modassets.AssetSourceLocal})
	if err != nil {
		t.Fatal(err)
	}
	other, _ := devA.st.AssetsStore().CreateAssetSource(modassets.AssetSource{Name: "别的盘", Kind: modassets.AssetSourceLocal})
	grp, _ := devA.st.AssetsStore().CreateAssetTagGroup("情绪", "#111111", 0)
	tag, _ := devA.st.AssetsStore().CreateAssetTag("燃", grp.ID, "#ef4444", 0)
	a, _, _ := devA.st.AssetsStore().UpsertAsset(modassets.Asset{SourceID: src.ID, ObjectKey: "a.mp4", SizeBytes: 1}, []string{tag.ID})
	keep, _, _ := devA.st.AssetsStore().UpsertAsset(modassets.Asset{SourceID: other.ID, ObjectKey: "k.mp4", SizeBytes: 1}, nil)
	coll, _ := devA.st.AssetsStore().CreateAssetCollection(modassets.AssetCollection{Name: "集"})
	_ = devA.st.AssetsStore().AddAssetsToCollection(coll.ID, []string{a.ID, keep.ID})
	mk, _ := devA.st.AssetsStore().CreateAssetMarker(modassets.AssetMarker{AssetID: a.ID, StartMs: 1, Label: "点"})
	runSyncs(t, devA, devB)

	// A renames the tag and its group while B, offline, edits the same asset.
	if _, err := devA.st.AssetsStore().UpdateAssetTagGroup(grp.ID, "氛围", "#111111", 0); err != nil {
		t.Fatal(err)
	}
	hot, err := devA.st.AssetsStore().UpdateAssetTag(tag.ID, "热血", modassets.AssetTagGroupID("氛围"), "#ef4444", 0)
	if err != nil {
		t.Fatal(err)
	}
	note := "B 的备注"
	if _, err := devB.st.AssetsStore().UpdateAsset(a.ID, modassets.AssetPatch{Note: &note}); err != nil {
		t.Fatal(err)
	}
	runSyncs(t, devA, devB, devA, devB)
	for name, d := range map[string]*testDevice{"A": devA, "B": devB} {
		got, err := d.st.AssetsStore().GetAsset(a.ID)
		if err != nil || got.Note != note || len(got.TagIDs) != 1 || got.TagIDs[0] != hot.ID {
			t.Fatalf("asset on %s: %+v %v", name, got, err)
		}
		tags, _ := d.st.AssetsStore().ListAssetTags()
		if len(tags) != 1 || tags[0].Name != "热血" || tags[0].GroupID != modassets.AssetTagGroupID("氛围") {
			t.Fatalf("tags on %s: %+v", name, tags)
		}
	}
	assertZeroAssetsResync(t, devA, devB)

	// Deleting a source with its index also removes its markers and collection entries on B.
	if err := devA.st.AssetsStore().DeleteAssetSource(src.ID, true); err != nil {
		t.Fatal(err)
	}
	runSyncs(t, devA, devB)
	if _, err := devB.st.AssetsStore().GetAsset(a.ID); err == nil {
		t.Fatal("asset must be gone on B")
	}
	if list, _ := devB.st.AssetsStore().ListAssetMarkers(a.ID); len(list) != 0 {
		t.Fatalf("marker %s left on B: %+v", mk.ID, list)
	}
	if items, _ := devB.st.AssetsStore().ListAssetCollectionItems(coll.ID); len(items) != 1 || items[0].AssetID != keep.ID {
		t.Fatalf("collection on B: %+v", items)
	}
	assertZeroAssetsResync(t, devA, devB)
}

func TestAssetsCollectionOrderAndSavedFilterEditSync(t *testing.T) {
	devA, devB, _ := newAssetsPair(t, false)
	src, _ := devA.st.AssetsStore().CreateAssetSource(modassets.AssetSource{Name: "盘", Kind: modassets.AssetSourceLocal})
	var ids []string
	for _, k := range []string{"0.mp4", "1.mp4", "2.mp4", "3.mp4"} {
		a, _, err := devA.st.AssetsStore().UpsertAsset(modassets.Asset{SourceID: src.ID, ObjectKey: k, SizeBytes: 1}, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, a.ID)
	}
	coll, _ := devA.st.AssetsStore().CreateAssetCollection(modassets.AssetCollection{Name: "集"})
	other, _ := devA.st.AssetsStore().CreateAssetCollection(modassets.AssetCollection{Name: "另一个"})
	_ = devA.st.AssetsStore().AddAssetsToCollection(coll.ID, ids[:3])
	filter, _ := devA.st.AssetsStore().CreateAssetSavedFilter(modassets.AssetSavedFilter{Name: "旧名", Query: map[string]any{"q": "海"}})
	runSyncs(t, devA, devB)

	// Offline: A reorders, B adds a member and archives nothing else; both edits survive.
	if err := devA.st.AssetsStore().MoveCollectionItems(coll.ID, []string{ids[2]}, modassets.OrderFirst); err != nil {
		t.Fatal(err)
	}
	if err := devA.st.AssetsStore().MoveAssetCollection(other.ID, coll.ID); err != nil {
		t.Fatal(err)
	}
	if err := devB.st.AssetsStore().AddAssetsToCollection(coll.ID, ids[3:]); err != nil {
		t.Fatal(err)
	}
	name := "新名"
	if _, err := devB.st.AssetsStore().UpdateAssetSavedFilter(filter.ID, modassets.AssetSavedFilterPatch{Name: &name, Query: map[string]any{"q": "海边"}}); err != nil {
		t.Fatal(err)
	}
	runSyncs(t, devA, devB, devA, devB)

	orders := map[string]string{}
	for dev, d := range map[string]*testDevice{"A": devA, "B": devB} {
		items, _ := d.st.AssetsStore().ListAssetCollectionItems(coll.ID)
		for _, it := range items {
			orders[dev] += it.AssetID + " "
		}
		if len(items) != 4 {
			t.Fatalf("members on %s: %+v", dev, items)
		}
		filters, _ := d.st.AssetsStore().ListAssetSavedFilters()
		if len(filters) != 1 || filters[0].Name != "新名" || filters[0].Query["q"] != "海边" {
			t.Fatalf("filters on %s: %+v", dev, filters)
		}
	}
	if orders["A"] != orders["B"] {
		t.Fatalf("orders differ:\nA %s\nB %s", orders["A"], orders["B"])
	}

	// With nothing concurrent the exact order and flags arrive.
	if err := devB.st.AssetsStore().MoveCollectionItems(coll.ID, []string{ids[3], ids[0]}, modassets.OrderFirst); err != nil {
		t.Fatal(err)
	}
	c, _ := devB.st.AssetsStore().GetAssetCollection(coll.ID)
	c.CoverAssetID, c.Pinned, c.Archived = ids[0], true, true
	if _, err := devB.st.AssetsStore().UpdateAssetCollection(coll.ID, c); err != nil {
		t.Fatal(err)
	}
	runSyncs(t, devB, devA)
	items, _ := devA.st.AssetsStore().ListAssetCollectionItems(coll.ID)
	if items[0].AssetID != ids[3] || items[1].AssetID != ids[0] {
		t.Fatalf("order on A: %+v", items)
	}
	if got, _ := devA.st.AssetsStore().GetAssetCollection(coll.ID); got.CoverAssetID != ids[0] || !got.Pinned || !got.Archived {
		t.Fatalf("collection on A: %+v", got)
	}
	assertZeroAssetsResync(t, devA, devB)

	ad := newAssetsAdapter(devA.st)
	recs, err := ad.ExportAll(context.Background(), syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ad.RestoreSnapshot(context.Background(), recs, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if after, _ := devA.st.AssetsStore().ListAssetCollectionItems(coll.ID); len(after) != 4 || after[0].AssetID != ids[3] || after[1].AssetID != ids[0] {
		t.Fatalf("order after restore: %+v", after)
	}
	assertZeroAssetsResync(t, devA, devB)
}
