package assets_test

import (
	"dashbord/modules/assets"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// listKeys fetches one page of the list and returns its object keys and the total.
func listKeys(t *testing.T, router *chi.Mux, query string) ([]string, int) {
	t.Helper()
	code, out, rec := call(router, "GET", "/api/assets/items?"+query, nil)
	if code != 200 {
		t.Fatalf("GET items?%s: %d %s", query, code, rec.Body.String())
	}
	var keys []string
	for _, it := range out["items"].([]any) {
		keys = append(keys, it.(map[string]any)["object_key"].(string))
	}
	return keys, int(out["total"].(float64))
}

func seedSource(t *testing.T, st *assets.Store) assets.AssetSource {
	t.Helper()
	src, err := st.CreateAssetSource(assets.AssetSource{Name: "本机素材", Kind: assets.AssetSourceLocal})
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func seedAssets(t *testing.T, st *assets.Store, sourceID string, assets ...assets.Asset) []string {
	t.Helper()
	ids := make([]string, 0, len(assets))
	for _, a := range assets {
		a.SourceID = sourceID
		saved, _, err := st.UpsertAsset(a, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, saved.ID)
	}
	return ids
}

// Paging through a list must show every item exactly once, whatever the sort order.
func TestListPagesCoverEveryItemOnce(t *testing.T) {
	_, router, st, _ := newTestModule(t)
	src := seedSource(t, st)
	var batch []assets.Asset
	for i := 0; i < 330; i++ {
		// Equal sizes and creation times: only the tie-breaker keeps the order stable.
		batch = append(batch, assets.Asset{ObjectKey: fmt.Sprintf("clips/%03d.png", (i*37)%330), Kind: assets.AssetKindImage, SizeBytes: 10, Title: "同名"})
	}
	seedAssets(t, st, src.ID, batch...)

	for _, sort := range []string{"created_desc", "updated_desc", "size_desc", "duration_desc", "rating_desc", "title_asc"} {
		seen := map[string]bool{}
		for offset := 0; offset < 330; offset += 120 {
			keys, total := listKeys(t, router, fmt.Sprintf("sort=%s&limit=120&offset=%d", sort, offset))
			if total != 330 {
				t.Fatalf("%s: total = %d", sort, total)
			}
			for _, k := range keys {
				if seen[k] {
					t.Fatalf("%s: %s listed twice", sort, k)
				}
				seen[k] = true
			}
		}
		if len(seen) != 330 {
			t.Fatalf("%s: saw %d of 330", sort, len(seen))
		}
	}

	// Refreshing a long list asks for a large page; it must not shrink to the default size.
	if keys, _ := listKeys(t, router, "limit=300"); len(keys) != 300 {
		t.Fatalf("limit=300 returned %d items", len(keys))
	}
	if keys, _ := listKeys(t, router, "limit=100000"); len(keys) != 330 {
		t.Fatalf("an oversized limit returned %d items", len(keys))
	}
	if keys, _ := listKeys(t, router, "limit=-1"); len(keys) > 60 {
		t.Fatalf("a negative limit returned %d items", len(keys))
	}
}

func TestListDirectFolderAndLiteralPrefix(t *testing.T) {
	_, router, st, _ := newTestModule(t)
	src := seedSource(t, st)
	var batch []assets.Asset
	for i := 0; i < 210; i++ { // enough newer files in a subfolder to push the direct ones off the first page
		batch = append(batch, assets.Asset{ObjectKey: fmt.Sprintf("a_b/sub/%03d.png", i), Kind: assets.AssetKindImage})
	}
	batch = append(batch,
		assets.Asset{ObjectKey: "a_b/cover.png", Kind: assets.AssetKindImage, SizeBytes: 5},
		assets.Asset{ObjectKey: "a_b/intro.mp4", Kind: assets.AssetKindVideo, SizeBytes: 9},
		assets.Asset{ObjectKey: "axb/other.png", Kind: assets.AssetKindImage},
		assets.Asset{ObjectKey: "A_B/upper.png", Kind: assets.AssetKindImage},
		assets.Asset{ObjectKey: "中文 目录/图.png", Kind: assets.AssetKindImage},
		assets.Asset{ObjectKey: "中文 目录/深/图.png", Kind: assets.AssetKindImage},
		assets.Asset{ObjectKey: "root.png", Kind: assets.AssetKindImage},
	)
	seedAssets(t, st, src.ID, batch...)
	base := "source_id=" + src.ID

	check := func(query, want string) {
		t.Helper()
		keys, total := listKeys(t, router, base+"&"+query)
		if got := strings.Join(keys, " | "); got != want || total != len(keys) {
			t.Fatalf("%s:\n got %q (total %d)\nwant %q", query, got, total, want)
		}
	}
	check("direct=1&prefix=a_b/&sort=size_desc", "a_b/intro.mp4 | a_b/cover.png")
	check("direct=1&prefix=a_b/&kind=image", "a_b/cover.png")
	check("direct=1", "root.png")
	check("direct=1&prefix="+url.QueryEscape("中文 目录/"), "中文 目录/图.png")
	if _, total := listKeys(t, router, base+"&prefix=a_b/"); total != 212 {
		t.Fatalf("prefix a_b/ matched %d items, want 212 (no wildcard, case-sensitive)", total)
	}
}

func TestListSearchTakesWildcardsLiterally(t *testing.T) {
	_, router, st, _ := newTestModule(t)
	src := seedSource(t, st)
	seedAssets(t, st, src.ID,
		assets.Asset{ObjectKey: "p/one.png", Title: "折扣50%封面"},
		assets.Asset{ObjectKey: "p/two.png", Title: "折扣500封面"},
		assets.Asset{ObjectKey: "p/three.png", Title: "无关"},
	)
	if keys, _ := listKeys(t, router, "q="+url.QueryEscape("50%")); strings.Join(keys, " ") != "p/one.png" {
		t.Fatalf("searching 50%% found %v", keys)
	}
	if keys, _ := listKeys(t, router, "q="+url.QueryEscape("折扣5_0")); len(keys) != 0 {
		t.Fatalf("_ acted as a wildcard: %v", keys)
	}
}

// The colour filter compares in Go, so it has to look at every candidate, not only the newest ones.
func TestListColorFilterReachesOldItems(t *testing.T) {
	_, router, st, _ := newTestModule(t)
	src := seedSource(t, st)
	var batch []assets.Asset
	for i := 0; i < 520; i++ {
		batch = append(batch, assets.Asset{ObjectKey: fmt.Sprintf("z/%03d.png", i), DominantColor: "#0000ff", SizeBytes: 100})
	}
	for i := 0; i < 5; i++ { // smallest, so they sort last
		batch = append(batch, assets.Asset{ObjectKey: fmt.Sprintf("red/%d.png", i), DominantColor: "#f01010", SizeBytes: int64(5 - i)})
	}
	seedAssets(t, st, src.ID, batch...)
	q := "sort=size_desc&color=" + url.QueryEscape("#ff0000")
	keys, total := listKeys(t, router, q+"&limit=2&offset=2")
	if total != 5 || strings.Join(keys, " ") != "red/2.png red/3.png" {
		t.Fatalf("second colour page: %v, total %d", keys, total)
	}
	if keys, total := listKeys(t, router, q+"&limit=2&offset=8"); len(keys) != 0 || total != 5 {
		t.Fatalf("page past the end: %v, total %d", keys, total)
	}
}

// Collections are exported and credited in full, not just the first page.
func TestCollectionExportIncludesEveryItem(t *testing.T) {
	_, router, st, _ := newTestModule(t)
	src := seedSource(t, st)
	var batch []assets.Asset
	for i := 0; i < 230; i++ {
		batch = append(batch, assets.Asset{ObjectKey: fmt.Sprintf("c/%03d.png", i), AttributionText: fmt.Sprintf("作者 %03d", i)})
	}
	ids := seedAssets(t, st, src.ID, batch...)
	coll, err := st.CreateAssetCollection(assets.AssetCollection{Name: "大素材包"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.BatchUpdateAssets(ids, "add_collection", nil, coll.ID, ""); err != nil {
		t.Fatal(err)
	}
	_, out, _ := call(router, "GET", "/api/assets/collections/"+coll.ID+"/manifest", nil)
	if n := out["count"].(float64); n != 230 {
		t.Errorf("manifest lists %v of 230 items", n)
	}
	_, out, _ = call(router, "GET", "/api/assets/collections/"+coll.ID+"/credits", nil)
	if n := strings.Count(out["text"].(string), "作者 "); n != 230 {
		t.Errorf("credits list %d of 230 items", n)
	}
}
