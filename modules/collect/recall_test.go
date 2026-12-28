// 验证浏览器召回的统计边界，避免把笔记正文和弱引用标识回传给扩展。
package collect

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// TestRecallLinks 验证笔记计数与回收站过滤。t 为测试上下文，无返回值，查询或响应不符合约定时报错。
func TestRecallLinks(t *testing.T) {
	_, st := openTestCollectStore(t)
	const raw = "https://example.org/page"
	it, _, err := st.CreateCollectItem(CollectItemInput{Kind: CollectKindLink, Title: "收藏", URL: raw})
	if err != nil {
		t.Fatal(err)
	}
	if err = st.AddCollectDerivedNote(it.ID, "private-note"); err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	(&Module{st: st}).handleLookup(recorder, httptest.NewRequest("GET", "/lookup?recall=1&url="+raw, nil))
	result := recorder.Body.String()
	if recorder.Code != 200 || !strings.Contains(result, `"linked_notes":1`) || strings.Contains(result, "private-note") {
		t.Fatal(result)
	}
	if err = st.DeleteCollectItem(it.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := st.CountLinkedNotesByURL(raw); err != nil || n != 0 {
		t.Fatalf("回收站仍参与计数 %d %v", n, err)
	}
}
