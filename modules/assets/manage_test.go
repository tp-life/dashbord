package assets_test

import (
	"dashbord/modules/assets"
	"fmt"
	"strings"
	"testing"
)

func TestCollectionOrderMovesAndExports(t *testing.T) {
	_, router, st, _ := newTestModule(t)
	src := seedSource(t, st)
	var batch []assets.Asset
	for i := 0; i < 6; i++ {
		batch = append(batch, assets.Asset{ObjectKey: fmt.Sprintf("%d.png", i), AttributionText: fmt.Sprintf("作者%d", i)})
	}
	ids := seedAssets(t, st, src.ID, batch...)
	coll, _ := st.CreateAssetCollection(assets.AssetCollection{Name: "集"})
	if err := st.AddAssetsToCollection(coll.ID, ids); err != nil {
		t.Fatal(err)
	}
	if err := st.TrashAsset(ids[3]); err != nil { // hidden members must not block anything
		t.Fatal(err)
	}
	order := func() string {
		t.Helper()
		var got []string
		for offset := 0; offset < 6; offset += 2 { // read it page by page like the UI
			keys, total := listKeys(t, router, fmt.Sprintf("collection_id=%s&sort=collection&limit=2&offset=%d", coll.ID, offset))
			if total != 5 {
				t.Fatalf("total %d", total)
			}
			got = append(got, keys...)
		}
		return strings.ReplaceAll(strings.Join(got, ""), ".png", "")
	}
	if got := order(); got != "01245" {
		t.Fatalf("order of adding: %s", got)
	}
	for _, step := range []struct {
		ids    []string
		before string
		want   string
	}{
		{[]string{ids[4]}, ids[1], "04125"},
		{[]string{ids[2], ids[0]}, "", "41520"}, // several at once keep the given sequence
		{[]string{ids[5]}, "first", "54120"},
		{[]string{ids[5]}, ids[5], "54120"},
		{[]string{"not-a-member"}, "first", "54120"},
	} {
		code, _, rec := call(router, "POST", "/api/assets/collections/"+coll.ID+"/items/move", map[string]any{"asset_ids": step.ids, "before": step.before})
		if got := order(); code != 200 || got != step.want {
			t.Fatalf("move %v before %q: %d %s, order %s want %s", step.ids, step.before, code, rec.Body.String(), got, step.want)
		}
	}
	if code, _, _ := call(router, "POST", "/api/assets/collections/"+coll.ID+"/items/move", map[string]any{"asset_ids": []string{ids[0]}, "before": "gone"}); code != 400 || order() != "54120" {
		t.Fatalf("unknown target: %d", code)
	}
	// The export numbers files in the same order.
	_, out, _ := call(router, "GET", "/api/assets/collections/"+coll.ID+"/manifest?layout=flat_numbered", nil)
	md := out["markdown"].(string)
	last := -1
	for _, n := range "54120" {
		at := strings.Index(md, string(n)+".png")
		if at <= last {
			t.Fatalf("manifest order wrong at %c:\n%s", n, md)
		}
		last = at
	}
}

func TestSidebarCollectionOrder(t *testing.T) {
	_, router, st, _ := newTestModule(t)
	id := map[string]string{}
	for _, n := range []string{"a", "b", "c", "p"} {
		c, err := st.CreateAssetCollection(assets.AssetCollection{Name: n, Pinned: n == "p"})
		if err != nil {
			t.Fatal(err)
		}
		id[n] = c.ID
	}
	order := func() (s string) {
		list, _ := st.ListAssetCollections()
		for _, c := range list {
			s += c.Name
		}
		return s
	}
	for _, step := range [][3]string{{"c", "a", ""}, {"b", "c", ""}, {"a", "", ""}} {
		if code, _, rec := call(router, "POST", "/api/assets/collections/"+id[step[0]]+"/move", map[string]any{"before": id[step[1]]}); code != 200 {
			t.Fatalf("%v: %s", step, rec.Body.String())
		}
	}
	if got := order(); got != "pbca" {
		t.Fatalf("order %s", got)
	}
	if code, _, _ := call(router, "POST", "/api/assets/collections/"+id["a"]+"/move", map[string]any{"before": id["p"]}); code != 400 {
		t.Fatal("moving in front of a pinned collection must fail")
	}
}

// PATCH changes what it is given. Screens that only know part of an entity must not wipe the rest.
func TestPatchKeepsOtherFields(t *testing.T) {
	_, router, st, _ := newTestModule(t)
	grp, _ := st.CreateAssetTagGroup("情绪", "#111111", 3)
	tag, _ := st.CreateAssetTag("燃", grp.ID, "#ef4444", 4)
	coll, _ := st.CreateAssetCollection(assets.AssetCollection{
		Name: "集", Description: "说明", CoverAssetID: "cover", ProjectID: "proj", Pinned: true, ExportProfile: map[string]any{"layout": "flat"},
	})
	filter, _ := st.CreateAssetSavedFilter(assets.AssetSavedFilter{Name: "红", Query: map[string]any{"color": "#ff0000", "q": "海"}})

	patch := func(path string, body map[string]any) map[string]any {
		t.Helper()
		code, out, rec := call(router, "PATCH", "/api/assets"+path, body)
		if code != 200 {
			t.Fatalf("PATCH %s: %d %s", path, code, rec.Body.String())
		}
		return out
	}
	patch("/tag-groups/"+grp.ID, map[string]any{"color": "#222222"})
	if g, _ := st.GetAssetTagGroup(grp.ID); g.Name != "情绪" || g.Color != "#222222" || g.SortOrder != 3 {
		t.Errorf("group: %+v", g)
	}
	out := patch("/tags/"+tag.ID, map[string]any{"name": "热血"})
	if out["group_id"] != grp.ID || out["color"] != "#ef4444" || out["sort_order"].(float64) != 4 {
		t.Errorf("tag: %v", out)
	}
	patch("/collections/"+coll.ID, map[string]any{"archived": true})
	if c, _ := st.GetAssetCollection(coll.ID); !c.Archived || !c.Pinned || c.Description != "说明" || c.CoverAssetID != "cover" || c.ProjectID != "proj" || c.ExportProfile["layout"] != "flat" {
		t.Errorf("collection: %+v", c)
	}
	patch("/collections/"+coll.ID, map[string]any{"cover_asset_id": "", "pinned": false})
	if c, _ := st.GetAssetCollection(coll.ID); c.Pinned || c.CoverAssetID != "" || !c.Archived {
		t.Errorf("collection fields can be cleared: %+v", c)
	}
	patch("/saved-filters/"+filter.ID, map[string]any{"name": "红色的海"})
	patch("/saved-filters/"+filter.ID, map[string]any{"query": map[string]any{"q": "海边"}})
	list, _ := st.ListAssetSavedFilters()
	if len(list) != 1 || list[0].Name != "红色的海" || list[0].Query["q"] != "海边" || list[0].Query["color"] != nil {
		t.Errorf("filter: %+v", list)
	}
	for _, p := range []string{"/tags/x", "/tag-groups/x", "/collections/x", "/saved-filters/x"} {
		if code, _, _ := call(router, "PATCH", "/api/assets"+p, map[string]any{"name": "n"}); code != 404 {
			t.Errorf("PATCH %s: %d", p, code)
		}
	}
}

// Removing a source can leave its assets in the index; those must still be deletable.
func TestOrphanedAssetsCanBePurged(t *testing.T) {
	_, router, st, _ := newTestModule(t)
	src := seedSource(t, st)
	ids := seedAssets(t, st, src.ID, assets.Asset{ObjectKey: "a.png"}, assets.Asset{ObjectKey: "b.png"})
	if err := st.SetAssetRemoteMissing(ids[1], true); err != nil {
		t.Fatal(err)
	}
	if code, _, rec := call(router, "DELETE", "/api/assets/sources/"+src.ID, nil); code != 200 || !exists(st, ids[0]) {
		t.Fatalf("delete source: %d %s", code, rec.Body.String())
	}
	if err := st.TrashAsset(ids[0]); err != nil {
		t.Fatal(err)
	}
	if n, _, kept, failed := batchDelete(t, router, map[string]any{"ids": ids[:1], "only": "trashed", "delete_remote": true}); n != 1 || kept != 1 || len(failed) != 0 {
		t.Fatalf("trash: %d kept %d %v", n, kept, failed)
	}
	if n, _, _, failed := batchDelete(t, router, map[string]any{"ids": ids[1:], "only": "missing"}); n != 1 || len(failed) != 0 {
		t.Fatalf("missing: %d %v", n, failed)
	}
}

func TestMergeMovesCollectionCover(t *testing.T) {
	_, _, st, _ := newTestModule(t)
	src := seedSource(t, st)
	ids := seedAssets(t, st, src.ID, assets.Asset{ObjectKey: "a.png", SHA256: "s"}, assets.Asset{ObjectKey: "b.png", SHA256: "s"})
	coll, _ := st.CreateAssetCollection(assets.AssetCollection{Name: "集", CoverAssetID: ids[1]})
	if _, _, err := st.MergeDuplicateAssets(ids[0], ids[1:]); err != nil {
		t.Fatal(err)
	}
	if c, _ := st.GetAssetCollection(coll.ID); c.CoverAssetID != ids[0] {
		t.Fatalf("cover still points at the merged duplicate: %+v", c)
	}
}
