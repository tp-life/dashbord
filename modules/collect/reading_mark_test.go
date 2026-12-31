// 收藏定位协议验收。只创建本模块的临时数据，以总线身份样本验证权限、版本与最小披露。
package collect

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tp-life/workbench/broker"
)

// TestSnapshotLocations 接收测试上下文，无返回值。非法查询取得内容、归属不唯一仍开放、正文变更未失效时终止。
// 使用临时数据库顺序提交收藏写入，模拟查询之间发生的删除和恢复，测试本身无需额外事务或锁。
func TestSnapshotLocations(t *testing.T) {
	_, st := openTestCollectStore(t)
	m := &Module{st: st}
	ctx := t.Context()
	caller := broker.Caller{Internal: true, Kind: "builtin", ID: "practice"}
	for _, other := range []broker.Caller{{Internal: true, Kind: "extension", ID: "practice"}, {Internal: true, Kind: "builtin", ID: "other"}, {Kind: "builtin", ID: "practice"}} {
		// 没有数据库的模块仍须在读取前拒绝非法身份。
		if _, err := (&Module{}).readingLocations(ctx, other, locationQuery{Action: "find"}); !errors.Is(err, broker.ErrCapabilityDenied) {
			t.Fatal("未拒绝错误身份", err)
		}
	}
	if _, err := m.readingLocations(ctx, caller, locationQuery{Action: "find", Excerpt: true}); !errors.Is(err, broker.ErrCapabilityDenied) {
		t.Fatal("搜索接受了摘录许可")
	}
	const url = "https://example.invalid/private"
	const title = "定位示例"
	exact := strings.Repeat("摘", 520)
	// add 接收收藏输入并返回已持久化的 UUID，失败即终止。通过常规写接口规范锚点，避免绕开数据约束。
	add := func(in CollectItemInput) string {
		t.Helper()
		in.URL = url
		in.Note = "隐藏批注"
		it, dup, err := st.CreateCollectItem(in)
		if err != nil || dup {
			t.Fatal("创建独立条目", err)
		}
		return it.ID
	}
	// page 接收快照正文，返回归属链接号。测试数据不下载外站，任一写入失败即中止。
	page := func(body string) string {
		t.Helper()
		id := add(CollectItemInput{Kind: "link", Title: title})
		if err := st.SaveCollectSnapshot(id, body); err != nil {
			t.Fatal(err)
		}
		return id
	}
	mark := add(CollectItemInput{Kind: "text", Content: exact, Meta: map[string]any{"highlight": map[string]any{"exact": exact, "prefix": "选文前缀"}}})
	add(CollectItemInput{Kind: "text", Content: "媒体摘录", Meta: map[string]any{"highlight": map[string]any{"exact": "媒体摘录", "timestamp_s": 0}}})
	add(CollectItemInput{Kind: "text", Content: "普通摘抄"})
	// inspect 接收是否预览及预期可见性，返回单项或空值。归属未决或在回收站时必须隐藏所有定位信息。
	inspect := func(preview, visible bool) locationOption {
		t.Helper()
		out, err := m.readingLocations(ctx, caller, locationQuery{Action: "inspect", Mark: mark, Excerpt: preview})
		if err != nil || visible && len(out.Items) != 1 || !visible && len(out.Items) != 0 {
			t.Fatal("可见性不符", err, len(out.Items))
		}
		if !visible {
			return locationOption{}
		}
		return out.Items[0]
	}
	inspect(true, false)
	parent := page("<p>选文前缀" + exact + "</p>")
	out, err := m.readingLocations(ctx, caller, locationQuery{Action: "find", Query: "示例"})
	if err != nil || len(out.Items) != 2 {
		t.Fatal("应只返回快照和真正的网页划线", out, err)
	}
	raw, err := json.Marshal(out)
	if err != nil || strings.ContainsAny(string(raw), "摘隐") || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "stamp") || strings.Contains(string(raw), "target") {
		t.Fatal("检索泄漏原件数据")
	}
	first := inspect(false, true)
	if first.Excerpt != "" || first.Target != parent || len(first.Stamp) != 64 || inspect(true, true).Excerpt != strings.Repeat("摘", 500) {
		t.Fatal("按次选段或版本不符")
	}
	if _, err := st.UpdateCollectItem(parent, CollectItemPatch{Title: strPtr("个人别名")}); err != nil || inspect(false, true).Stamp != first.Stamp {
		t.Fatal("别名导致版本失效", err)
	}
	duplicate := page("重复网址的另一个版本")
	inspect(true, false)
	if err := st.DeleteCollectItem(duplicate); err != nil {
		t.Fatal(err)
	}
	if inspect(false, true).Stamp != first.Stamp {
		t.Fatal("排除重复归属后标记未恢复")
	}
	for _, id := range []string{mark, parent} {
		if err := st.DeleteCollectItem(id); err != nil {
			t.Fatal(err)
		}
		inspect(true, false)
		if err := st.RestoreCollectItem(id); err != nil {
			t.Fatal(err)
		}
		if inspect(false, true).Stamp != first.Stamp {
			t.Fatal("恢复原件后版本异常")
		}
	}
	if err := st.SaveCollectSnapshot(parent, "新版内容"); err != nil {
		t.Fatal(err)
	}
	if inspect(false, true).Stamp == first.Stamp {
		t.Fatal("正文变化未更新版本")
	}
	// 模拟从学习页面核对完成到阅读器实际加载之间的改版，旧链接不得读取替换后的正文。
	payload, _ := json.Marshal(map[string]string{"mark": mark, "stamp": first.Stamp})
	w := httptest.NewRecorder()
	m.handleReadingLocation(w, httptest.NewRequest("POST", "/collect/reading-location", strings.NewReader(string(payload))))
	if w.Code != 409 || strings.Contains(w.Body.String(), "新版内容") || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("页面使用旧版本读取了新原件", w.Code)
	}
}
