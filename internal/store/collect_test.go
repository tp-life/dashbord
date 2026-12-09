package store_test

import (
	"strings"
	"testing"

	"dashbord/internal/store"
)

func TestNormalizeCollectURL(t *testing.T) {
	cases := map[string]string{
		"https://WWW.Example.com/a/b/?utm_source=x&utm_medium=y&b=2&a=1#top": "https://example.com/a/b?a=1&b=2",
		"http://example.com/":                                                 "https://example.com",
		"https://example.com:443/x":                                           "https://example.com/x",
		"https://www.bilibili.com/video/BV1xx/?spm_id_from=333&vd_source=abc": "https://bilibili.com/video/BV1xx",
		"https://m.youtube.com/watch?v=abc&si=zzz":                            "https://youtube.com/watch?v=abc",
	}
	for in, want := range cases {
		if got := store.NormalizeCollectURL(in); got != want {
			t.Errorf("NormalizeCollectURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeTagNameAndID(t *testing.T) {
	if got := store.NormalizeTagName("  ＧＯ　Lang "); got != "go lang" {
		t.Fatalf("got %q", got)
	}
	if store.CollectTagID("#Go") != store.CollectTagID("go") {
		t.Fatal("tag IDs must ignore case and #")
	}
}

func TestCollectStoreLifecycle(t *testing.T) {
	st := openTestStore(t)
	// Validation: text needs provenance; note ≤ 500 chars.
	if _, _, err := st.CreateCollectItem(store.CollectItemInput{Kind: "text", Content: "无出处"}); err == nil {
		t.Fatal("text without source must fail")
	}
	if _, _, err := st.CreateCollectItem(store.CollectItemInput{Kind: "link", URL: "https://x.dev", Note: strings.Repeat("字", 501)}); err == nil {
		t.Fatal("note over 500 runes must fail")
	}
	it, _, err := st.CreateCollectItem(store.CollectItemInput{Kind: "link", URL: "https://x.dev/?utm_source=a", Title: "深度学习入门教程", Tags: []string{"AI"}})
	if err != nil {
		t.Fatal(err)
	}
	if dup, _ := st.FindCollectByURL("https://www.x.dev"); len(dup) != 1 || dup[0].ID != it.ID {
		t.Fatalf("duplicate lookup: %+v", dup)
	}
	if res, _, _ := st.ListCollectItems(store.CollectFilter{Q: "学习入"}); len(res) != 1 {
		t.Fatalf("trigram FTS: %d", len(res))
	}
	if res, _, _ := st.ListCollectItems(store.CollectFilter{Q: "深度"}); len(res) != 1 {
		t.Fatalf("short query LIKE fallback: %d", len(res))
	}
	var f store.CollectFilter
	store.ParseCollectQuery("tag:ai kind:link site:x.dev", &f)
	if res, _, _ := st.ListCollectItems(f); len(res) != 1 {
		t.Fatalf("prefix query: %+v %d", f, len(res))
	}
	_ = st.SaveCollectSnapshot(it.ID, "<p>body</p>")
	_ = st.AddCollectDerivedNote(it.ID, "n1")
	if err := st.DeleteCollectItem(it.ID); err != nil {
		t.Fatal(err)
	}
	if html, _ := st.GetCollectSnapshot(it.ID); html != "" {
		t.Fatal("snapshot not removed with item")
	}
	if links, _ := st.ListCollectNoteLinks(it.ID); len(links) != 0 {
		t.Fatal("note links not removed with item")
	}
	if res, _, _ := st.ListCollectItems(store.CollectFilter{Q: "学习入"}); len(res) != 0 {
		t.Fatal("fts row not removed")
	}
	// Tags survive item deletion; renaming to an existing name conflicts.
	other, _ := st.CreateCollectTag("ML", "")
	name := "ai"
	if _, err := st.UpdateCollectTag(other.ID, store.CollectTagPatch{Name: &name}); err != store.ErrCollectTagTaken {
		t.Fatalf("expected ErrCollectTagTaken, got %v", err)
	}
	if _, err := st.MergeCollectTag(other.ID, store.CollectTagID("ai")); err != nil {
		t.Fatal(err)
	}
	// Blob reference counting.
	sha := strings.Repeat("cd", 32)
	_ = st.RegisterCollectBlob(store.CollectBlob{SHA256: sha, Name: "a.bin", Size: 3})
	f2, _, err := st.CreateCollectItem(store.CollectItemInput{Kind: "file", FileSHA256: sha})
	if err != nil || f2.Title != "a.bin" {
		t.Fatalf("file item: %+v %v", f2, err)
	}
	if !st.CollectBlobReferenced(sha) {
		t.Fatal("blob should be referenced")
	}
	_ = st.DeleteCollectItem(f2.ID)
	if st.CollectBlobReferenced(sha) {
		t.Fatal("blob should be unreferenced")
	}
	// Embeds index.
	st.RebuildCollectNoteEmbeds("note-x", `a <div data-collect="abcdefgh-1234"></div>`)
	if ids := store.CollectIDsInMarkdown(`<div data-collect="abcdefgh-1234"></div>`); len(ids) != 1 {
		t.Fatal("embed parse")
	}
}
