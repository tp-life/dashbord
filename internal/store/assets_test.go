package store_test

import (
	"testing"

	"dashbord/internal/store"
	modassets "dashbord/modules/assets"
)

func openAssetsTestStore(t *testing.T) *modassets.Store {
	t.Helper()
	st := openTestStore(t)
	if err := st.SyncLegacyModuleSchemaBaseline(); err != nil {
		t.Fatal(err)
	}
	wb, err := st.WorkbenchStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := wb.MigrateModule("assets", modassets.Migrations()); err != nil {
		t.Fatal(err)
	}
	return st.AssetsStore()
}

var _ = (*store.Store)(nil)

func TestAssetsStoreCRUDAndFilters(t *testing.T) {
	st := openTestStore(t)
	if err := st.SyncLegacyModuleSchemaBaseline(); err != nil {
		t.Fatal(err)
	}
	wb, err := st.WorkbenchStore()
	if err != nil {
		t.Fatal(err)
	}
	if err := wb.MigrateModule("assets", modassets.Migrations()); err != nil {
		t.Fatal(err)
	}

	// 1. Sources & prefix whitelist
	src, err := st.AssetsStore().CreateAssetSource(modassets.AssetSource{
		Name:            "R2 素材桶",
		Kind:            modassets.AssetSourceS3,
		Provider:        "r2",
		Endpoint:        "https://acc.r2.cloudflarestorage.com",
		Region:          "auto",
		Bucket:          "media",
		AccessKey:       "ak1",
		SecretKey:       "sk-secret-1",
		AllowedPrefixes: []string{"assets", "videos/"},
		IsDefault:       true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !src.HasSecret || src.SecretKey != "" {
		t.Fatalf("public view should hide SecretKey: %+v", src)
	}
	if !src.AllowsKey("assets/2026/a.png") || !src.AllowsKey("videos/clip.mp4") || src.AllowsKey("other/secret.png") {
		t.Fatalf("prefix whitelist check failed for %+v", src.AllowedPrefixes)
	}
	dec, err := st.AssetsStore().GetAssetSource(src.ID, true)
	if err != nil || dec.SecretKey != "sk-secret-1" {
		t.Fatalf("decrypt secret failed: %q %v", dec.SecretKey, err)
	}
	// Updating with empty secret preserves existing secret.
	if _, err := st.AssetsStore().UpdateAssetSource(src.ID, modassets.AssetSource{
		Name:            "R2 素材桶 v2",
		Provider:        "r2",
		Endpoint:        dec.Endpoint,
		Bucket:          dec.Bucket,
		AccessKey:       dec.AccessKey,
		AllowedPrefixes: dec.AllowedPrefixes,
		IsDefault:       true,
	}); err != nil {
		t.Fatal(err)
	}
	dec, _ = st.AssetsStore().GetAssetSource(src.ID, true)
	if dec.SecretKey != "sk-secret-1" {
		t.Fatalf("expected preserved secret, got %q", dec.SecretKey)
	}

	// 2. Tag groups & deterministic tags
	grp, err := st.AssetsStore().CreateAssetTagGroup("情绪", "#f59e0b", 0)
	if err != nil {
		t.Fatal(err)
	}
	t1, err := st.AssetsStore().CreateAssetTag("赛博朋克", grp.ID, "#8b5cf6", 0)
	if err != nil {
		t.Fatal(err)
	}
	t2, err := st.AssetsStore().CreateAssetTag("  赛博朋克 ", grp.ID, "", 0)
	if err != nil || t1.ID != t2.ID {
		t.Fatalf("expected deterministic tag ID, got %s vs %s (%v)", t1.ID, t2.ID, err)
	}

	// 3. Upsert assets (deterministic UUIDv5)
	a1, created, err := st.AssetsStore().UpsertAsset(modassets.Asset{
		SourceID:      src.ID,
		ObjectKey:     "videos/night_drone.mp4",
		Kind:          modassets.AssetKindVideo,
		SizeBytes:     50 << 20,
		Width:         1920,
		Height:        1080,
		DurationMs:    18500,
		FPS:           60,
		DominantColor: "#112233",
		LicenseType:   modassets.AssetLicenseCC0,
		Note:          "雨夜航拍城市转场",
		Favorite:      true,
	}, []string{t1.ID})
	if err != nil || !created {
		t.Fatalf("upsert a1: created=%v err=%v", created, err)
	}
	if a1.AspectRatio != "16:9" {
		t.Fatalf("aspect ratio = %q, want 16:9", a1.AspectRatio)
	}
	// Re-scanning same object returns created=false and preserves tags & user title.
	a1Again, created2, err := st.AssetsStore().UpsertAsset(modassets.Asset{
		SourceID:  src.ID,
		ObjectKey: "videos/night_drone.mp4",
		SizeBytes: 50 << 20,
		ETag:      "etag-new",
	}, nil)
	if err != nil || created2 || a1Again.ID != a1.ID || len(a1Again.TagIDs) != 1 {
		t.Fatalf("rescan should merge cleanly: id=%s created=%v tags=%v err=%v", a1Again.ID, created2, a1Again.TagIDs, err)
	}

	// 4. Timecode markers & FTS search
	mk, err := st.AssetsStore().CreateAssetMarker(modassets.AssetMarker{
		AssetID: a1.ID,
		StartMs: 4200,
		EndMs:   8500,
		Label:   "霓虹推进卡点",
		Note:    "适合副歌切换",
	})
	if err != nil || mk.ID == "" {
		t.Fatalf("create marker: %v", err)
	}
	found, total, err := st.AssetsStore().ListAssets(modassets.AssetQuery{Q: "副歌切换", TagIDs: []string{t1.ID}, AspectRatio: "16:9"})
	if err != nil || total != 1 || len(found) != 1 || found[0].ID != a1.ID {
		t.Fatalf("search by marker + tag + aspect failed: total=%d len=%d err=%v", total, len(found), err)
	}

	// 5. Collections
	coll, err := st.AssetsStore().CreateAssetCollection(modassets.AssetCollection{Name: "12月AI测评素材包"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.AssetsStore().AddAssetsToCollection(coll.ID, []string{a1.ID}); err != nil {
		t.Fatal(err)
	}
	inColl, totalC, err := st.AssetsStore().ListAssets(modassets.AssetQuery{CollectionID: coll.ID})
	if err != nil || totalC != 1 || len(inColl) != 1 {
		t.Fatalf("list by collection: total=%d err=%v", totalC, err)
	}

	// 6. Trash & restore
	if err := st.AssetsStore().TrashAsset(a1.ID); err != nil {
		t.Fatal(err)
	}
	counts, _ := st.AssetsStore().GetAssetCounts()
	if counts.All != 0 || counts.Trashed != 1 {
		t.Fatalf("unexpected counts after trash: %+v", counts)
	}
	if err := st.AssetsStore().RestoreAsset(a1.ID); err != nil {
		t.Fatal(err)
	}
	counts, _ = st.AssetsStore().GetAssetCounts()
	if counts.All != 1 || counts.ByKind[modassets.AssetKindVideo] != 1 {
		t.Fatalf("unexpected counts after restore: %+v", counts)
	}

	// 7. Media cache (cache.db)
	if err := st.AssetsStore().UpsertAssetMediaCache(modassets.AssetMediaCache{
		AssetID:      a1.ID,
		Fingerprint:  "etag-new",
		ThumbRel:     "thumbs/a1.webp",
		SpriteRel:    "sprites/a1.webp",
		WaveformJSON: "[0.1,0.8,0.4]",
		ByteSize:     12000,
	}); err != nil {
		t.Fatal(err)
	}
	hydrated, err := st.AssetsStore().GetAsset(a1.ID)
	if err != nil || !hydrated.HasThumb || !hydrated.HasSprite || !hydrated.HasWaveform {
		t.Fatalf("expected cache flags hydrated: %+v err=%v", hydrated, err)
	}

	// 8. Rating filters (exact rating=0..5 and min_rating)
	a2, _, err := st.AssetsStore().UpsertAsset(modassets.Asset{
		SourceID:  src.ID,
		ObjectKey: "assets/rated5.png",
		Kind:      modassets.AssetKindImage,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r3, r5 := 3, 5
	if _, err := st.AssetsStore().UpdateAsset(a1.ID, modassets.AssetPatch{Rating: &r3}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AssetsStore().UpdateAsset(a2.ID, modassets.AssetPatch{Rating: &r5}); err != nil {
		t.Fatal(err)
	}
	a3, _, err := st.AssetsStore().UpsertAsset(modassets.Asset{
		SourceID:  src.ID,
		ObjectKey: "assets/unrated.png",
		Kind:      modassets.AssetKindImage,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = a3

	r0 := 0
	unrated, tot0, err := st.AssetsStore().ListAssets(modassets.AssetQuery{Rating: &r0})
	if err != nil || tot0 != 1 || len(unrated) != 1 || unrated[0].ID != a3.ID {
		t.Fatalf("exact rating=0 failed: total=%d len=%d err=%v", tot0, len(unrated), err)
	}
	only5, tot5, err := st.AssetsStore().ListAssets(modassets.AssetQuery{Rating: &r5})
	if err != nil || tot5 != 1 || len(only5) != 1 || only5[0].ID != a2.ID {
		t.Fatalf("exact rating=5 failed: total=%d len=%d err=%v", tot5, len(only5), err)
	}
	atLeast3, totMin3, err := st.AssetsStore().ListAssets(modassets.AssetQuery{MinRating: 3})
	if err != nil || totMin3 != 2 || len(atLeast3) != 2 {
		t.Fatalf("min_rating=3 failed: total=%d len=%d err=%v", totMin3, len(atLeast3), err)
	}
}

func TestAssetTagRenameMovesIdentity(t *testing.T) {
	st := openAssetsTestStore(t)
	src, err := st.CreateAssetSource(modassets.AssetSource{Name: "盘", Kind: modassets.AssetSourceLocal})
	if err != nil {
		t.Fatal(err)
	}
	g, _ := st.CreateAssetTagGroup("情绪", "#111111", 3)
	old, _ := st.CreateAssetTag("燃", g.ID, "#ef4444", 0)
	calm, _ := st.CreateAssetTag("平静", "", "#00ff00", 0)
	a, _, _ := st.UpsertAsset(modassets.Asset{SourceID: src.ID, ObjectKey: "a.mp4"}, []string{old.ID})
	both, _, _ := st.UpsertAsset(modassets.Asset{SourceID: src.ID, ObjectKey: "b.mp4"}, []string{old.ID, calm.ID})
	f, _ := st.CreateAssetSavedFilter(modassets.AssetSavedFilter{Name: "燃的", Query: map[string]any{"q": "x", "tag_ids": []string{old.ID, calm.ID}}})

	hot, err := st.UpdateAssetTag(old.ID, "热血", g.ID, "#ef4444", 2)
	if err != nil || hot.ID != modassets.AssetTagID("热血") || hot.Color != "#ef4444" || hot.GroupID != g.ID {
		t.Fatalf("rename: %+v %v", hot, err)
	}
	// Creating the old name again must not rename the tag back.
	again, _ := st.CreateAssetTag("燃", "", "", 0)
	if again.ID == hot.ID {
		t.Fatal("old name must be a new tag")
	}
	got, _ := st.GetAsset(a.ID)
	if len(got.TagIDs) != 1 || got.TagIDs[0] != hot.ID {
		t.Fatalf("asset tags: %v", got.TagIDs)
	}
	filterTags := func() []any {
		list, _ := st.ListAssetSavedFilters()
		if len(list) != 1 || list[0].ID != f.ID || list[0].Query["q"] != "x" {
			t.Fatalf("filters: %+v", list)
		}
		return list[0].Query["tag_ids"].([]any)
	}
	if ids := filterTags(); len(ids) != 2 || ids[0] != hot.ID {
		t.Fatalf("saved filter: %v", ids)
	}

	// Renaming to a name that exists merges; the existing tag keeps its look.
	merged, err := st.UpdateAssetTag(hot.ID, "平静", g.ID, "#ef4444", 0)
	if err != nil || merged.ID != calm.ID || merged.Color != "#00ff00" {
		t.Fatalf("merge: %+v %v", merged, err)
	}
	if got, _ = st.GetAsset(both.ID); len(got.TagIDs) != 1 || got.TagIDs[0] != calm.ID {
		t.Fatalf("merged tags: %v", got.TagIDs)
	}
	if ids := filterTags(); len(ids) != 1 || ids[0] != calm.ID {
		t.Fatalf("saved filter after merge: %v", ids)
	}

	// Case changes keep the tag; groups work the same way.
	mood, err := st.UpdateAssetTagGroup(g.ID, "氛围", "#222222", 1)
	if err != nil || mood.ID != modassets.AssetTagGroupID("氛围") {
		t.Fatalf("group rename: %+v %v", mood, err)
	}
	tags, _ := st.ListAssetTags()
	for _, tg := range tags {
		if tg.ID == calm.ID && tg.GroupID != mood.ID {
			t.Fatalf("tag left in the old group: %+v", tg)
		}
	}
	if _, err := st.UpdateAssetTag("missing", "x", "", "", 0); err == nil {
		t.Fatal("unknown tag must fail")
	}
}

func TestBatchUpdateAssetsCountsRealChanges(t *testing.T) {
	st := openAssetsTestStore(t)
	src, _ := st.CreateAssetSource(modassets.AssetSource{Name: "盘", Kind: modassets.AssetSourceLocal})
	tag, _ := st.CreateAssetTag("a", "", "", 0)
	coll, _ := st.CreateAssetCollection(modassets.AssetCollection{Name: "集"})
	var ids []string
	for _, k := range []string{"1", "2"} {
		a, _, _ := st.UpsertAsset(modassets.Asset{SourceID: src.ID, ObjectKey: k}, nil)
		ids = append(ids, a.ID)
	}
	if _, err := st.BatchUpdateAssets(ids[:1], "favorite", nil, "", ""); err != nil {
		t.Fatal(err)
	}
	ids = append(ids, "missing")
	for _, tc := range []struct {
		action string
		want   int
	}{
		{"favorite", 1}, {"favorite", 0}, {"unfavorite", 2},
		{"add_tags", 2}, {"add_tags", 0}, {"remove_tags", 2},
		{"add_collection", 2}, {"add_collection", 0}, {"remove_collection", 2},
		{"set_license", 2}, {"trash", 2}, {"trash", 0}, {"restore", 2},
	} {
		n, err := st.BatchUpdateAssets(ids, tc.action, []string{tag.ID}, coll.ID, modassets.AssetLicenseCC0)
		if err != nil || n != tc.want {
			t.Errorf("%s: affected %d, want %d (%v)", tc.action, n, tc.want, err)
		}
	}
	if _, err := st.BatchUpdateAssets(ids, "add_tags", []string{"nope"}, "", ""); err == nil {
		t.Error("unknown tag must fail")
	}
	if _, err := st.BatchUpdateAssets(ids, "add_collection", nil, "nope", ""); err == nil {
		t.Error("unknown collection must fail")
	}
}
