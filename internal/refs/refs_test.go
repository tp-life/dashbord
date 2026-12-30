// 反向引用回归测试使用临时存储和版本化消息样本核对可见范围。
package refs

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/tp-life/workbench/crypto"

	"dashbord/internal/search"
	"dashbord/internal/store"
)

// openTestStore 接收测试上下文，返回隔离的存储，密钥或建库失败时终止用例。
func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), cip)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// TestRebuildAndBidirectionalQuery 接收测试上下文，验证重建与双向解析，无返回值，查询异常或结果不符时失败。
func TestRebuildAndBidirectionalQuery(t *testing.T) {
	st := openTestStore(t)
	db := st.DB()
	now := time.Now().UTC().Format(time.RFC3339)

	// 项目、日程及笔记通过独立消息样本解析，不向其他模块插入关联测试数据。
	if _, err := db.Exec(`INSERT INTO books (id, file_sha256, format, file_name, size, title, author, status, added_at, updated_at)
		VALUES ('b1', 'sha1', 'epub', 'book.epub', 10, 'Designing Data-Intensive Apps', 'Martin', 'reading', ?, ?)`, now, now); err != nil {
		t.Fatalf("insert book: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO practice_cards (id, deck_id, kind, front, back, source_kind, source_id, created_at, updated_at)
		VALUES ('c1', '', 'qa', '什么是 HLC？', '混合逻辑时钟', 'book', 'b1', ?, ?)`, now, now); err != nil {
		t.Fatalf("insert card: %v", err)
	}

	idx := NewIndex(st)
	// 使用能力名（string）返回静态 JSON，未知能力令用例失败。测试覆盖真实索引与两个方向的元数据解析。
	idx.read = func(_ context.Context, id string) (json.RawMessage, error) {
		switch id {
		case "market-v2.references.v1":
			return json.RawMessage(`{"links":[]}`), nil
		case "projects.references.v1":
			return json.RawMessage(`[{"id":"p1","name":"Dashbord v4","ai_allowed":true,"note_id":"n1"}]`), nil
		case "notes.list.v1":
			return json.RawMessage(`{"notes":[{"id":"n1","title":"架构总览","locked":false,"ai_exclude":false}]}`), nil
		default:
			t.Fatalf("未知能力 %s", id)
			return nil, nil
		}
	}
	// 接收上下文、能力名和根对象，只给已关联的项目和笔记返回待办摘要。其他来源模拟未安装。
	idx.lookup = func(_ context.Context, capability string, target search.EntityRef) (json.RawMessage, error) {
		if capability == "schedule.references.v1" && (target.ID == "n1" || target.ID == "p1") {
			return json.RawMessage(`[{"kind":"todo","id":"t1","title":"实现反向引用","project_id":"p1","note_id":"n1"}]`), nil
		}
		return nil, context.Canceled
	}
	if !idx.NeedsRebuild(context.Background()) {
		t.Fatalf("expected NeedsRebuild=true before first build")
	}
	count, err := idx.RebuildAll(context.Background())
	if err != nil {
		t.Fatalf("RebuildAll: %v", err)
	}
	if count != 1 {
		t.Fatalf("只应持久化练习卡片的引用，实际为 %d", count)
	}
	if idx.NeedsRebuild(context.Background()) {
		t.Fatalf("expected NeedsRebuild=false after build")
	}

	// Query note n1: should have inbound from project p1 and todo t1.
	n1Rel, err := idx.QueryRelated(context.Background(), search.EntityRef{Module: "notes", Type: "note", ID: "n1"})
	if err != nil {
		t.Fatalf("QueryRelated n1: %v", err)
	}
	if len(n1Rel.Inbound) != 2 {
		t.Fatalf("expected 2 inbound edges for n1, got %+v", n1Rel.Inbound)
	}

	// Query project p1: outbound to n1, inbound from todo t1.
	p1Rel, err := idx.QueryRelated(context.Background(), search.EntityRef{Module: "projects", Type: "project", ID: "p1"})
	if err != nil {
		t.Fatalf("QueryRelated p1: %v", err)
	}
	if len(p1Rel.Outbound) != 1 || p1Rel.Outbound[0].Entity.ID != "n1" || p1Rel.Outbound[0].Title != "架构总览" {
		t.Fatalf("unexpected outbound for p1: %+v", p1Rel.Outbound)
	}
	if len(p1Rel.Inbound) != 1 || p1Rel.Inbound[0].Entity.ID != "t1" {
		t.Fatalf("unexpected inbound for p1: %+v", p1Rel.Inbound)
	}

	// Query book b1: inbound from practice card c1.
	b1Rel, err := idx.QueryRelated(context.Background(), search.EntityRef{Module: "books", Type: "book", ID: "b1"})
	if err != nil {
		t.Fatalf("QueryRelated b1: %v", err)
	}
	if len(b1Rel.Inbound) != 1 || b1Rel.Inbound[0].Entity.Module != "practice" || b1Rel.Inbound[0].Entity.ID != "c1" {
		t.Fatalf("unexpected inbound for b1: %+v", b1Rel.Inbound)
	}

	// Incremental note embed update & entity purge.
	if err := idx.UpdateNoteEmbeds(context.Background(), "n1", map[string][]string{"warning": {"w99"}}); err != nil {
		t.Fatalf("UpdateNoteEmbeds: %v", err)
	}
	wRel, err := idx.QueryRelated(context.Background(), search.EntityRef{Module: "warnings", Type: "warning", ID: "w99"})
	if err != nil || len(wRel.Inbound) != 1 || wRel.Inbound[0].Entity.ID != "n1" {
		t.Fatalf("expected n1 -> w99 embed edge, got %+v (err=%v)", wRel.Inbound, err)
	}
	if err := idx.DeleteEntity(context.Background(), search.EntityRef{Module: "notes", Type: "note", ID: "n1"}); err != nil {
		t.Fatalf("DeleteEntity: %v", err)
	}
	wRelAfter, _ := idx.QueryRelated(context.Background(), search.EntityRef{Module: "warnings", Type: "warning", ID: "w99"})
	if len(wRelAfter.Inbound) != 0 {
		t.Fatalf("expected edges purged after DeleteEntity, got %+v", wRelAfter.Inbound)
	}
}

// TestProjectNoteAuthorization 接收测试上下文，验证缺字段或受保护的笔记不能进入工具结果。
// 无返回值，错误放行或丢失明确允许的笔记时失败。
func TestProjectNoteAuthorization(t *testing.T) {
	idx := &Index{}
	// 返回 notes.list.v1 的局部协议样本，无外部调用或错误。
	idx.read = func(context.Context, string) (json.RawMessage, error) {
		return json.RawMessage(`{"notes":[
			{"id":"missing-lock","ai_exclude":false},
			{"id":"missing-exclusion","locked":false},
			{"id":"locked","locked":true,"ai_exclude":false},
			{"id":"excluded","locked":false,"ai_exclude":true},
			{"id":"allowed","locked":false,"ai_exclude":false}
		]}`), nil
	}
	if got := idx.notes(t.Context(), true); len(got) != 1 || got["allowed"].ID != "allowed" {
		t.Fatalf("工具授权结果异常 %v", got)
	}
}

// TestExternalMarketLinks 接收测试上下文，验证双向弱引用、笔记失效与提供者停用。断言失败终止测试，无返回值。
func TestExternalMarketLinks(t *testing.T) {
	idx := NewIndex(openTestStore(t))
	live, visible := true, true
	// 接受查询上下文与能力编号，按当前授权返回协议样本或取消错误。模拟不同步的提供者状态。
	idx.read = func(_ context.Context, id string) (json.RawMessage, error) {
		switch id {
		case "projects.references.v1":
			return json.RawMessage(`[]`), nil
		case "market-v2.references.v1":
			if !live {
				return nil, context.Canceled
			}
			return json.RawMessage(`{"links":[{"ref":"cn:sh600519","note_id":"n1"}]}`), nil
		case "notes.list.v1":
			if visible {
				return json.RawMessage(`{"notes":[{"id":"n1","title":"观察记录","locked":false,"ai_exclude":false}]}`), nil
			}
			return json.RawMessage(`{"notes":[]}`), nil
		default:
			t.Fatalf("未知能力 %s", id)
			return nil, nil
		}
	}
	// 输入期望的关系数，分别核对两个方向及已授权标题。解析出错或失效关联残留时终止测试。
	check := func(want int) {
		t.Helper()
		a, err := idx.QueryRelated(t.Context(), search.EntityRef{Module: "market", Type: "symbol", ID: "cn:sh600519"})
		if err != nil || len(a.Outbound) != want || want == 1 && a.Outbound[0].Title != "观察记录" {
			t.Fatalf("标的关联 %+v %v", a, err)
		}
		b, err := idx.QueryRelated(t.Context(), search.EntityRef{Module: "notes", Type: "note", ID: "n1"})
		if err != nil || len(b.Inbound) != want || want == 1 && b.Inbound[0].Entity.ID != "cn:sh600519" {
			t.Fatalf("笔记关联 %+v %v", b, err)
		}
	}
	check(1)
	visible = false
	check(0)
	visible, live = true, false
	check(0)
}

// TestLiveProjectLinks 接收 t（*testing.T），模拟旧缓存、不同所有者授权及解绑，无返回值。
// 如果未经核对的旧关系可见、拒绝一个来源导致全部结果丢失或失效后仍展示标题，则测试失败。
func TestLiveProjectLinks(t *testing.T) {
	st := openTestStore(t)
	idx := NewIndex(st)
	// 仅造本机索引样本，不读写任何业务表。单条写入在隔离的测试库完成，无并发或额外事务。
	_, err := st.CacheDB().ExecContext(t.Context(), `INSERT INTO entity_refs
        (src_module,src_type,src_id,dst_module,dst_type,dst_id,relation,context,updated_at)
        VALUES ('deploy','deployment','old','projects','project','p','belongs_project','过期数据','2026-01-01')`)
	if err != nil {
		t.Fatal(err)
	}
	project := search.EntityRef{Module: "projects", Type: "project", ID: "p"}
	instance := search.EntityRef{Module: "deploy", Type: "deployment", ID: "d"}
	enabled := true
	// 接收上下文与能力名（string），返回当前项目的最小 JSON 样本。未声明能力模拟缺席。
	idx.read = func(_ context.Context, id string) (json.RawMessage, error) {
		if id == "projects.references.v1" {
			return json.RawMessage(`[{"id":"p","name":"项目甲","ai_allowed":true}]`), nil
		}
		return nil, context.Canceled
	}
	// 输入上下文、能力名（string）及目标（search.EntityRef）。故意让素材返回另一项目，部署模拟停用。
	// 返回协议样本或取消错误，不访问真实所有者。未授权来源甚至不应收到查询。
	idx.lookup = func(ctx context.Context, id string, target search.EntityRef) (json.RawMessage, error) {
		switch id {
		case "deploy.references.v1":
			if !search.ModuleVisible(ctx, "deploy") {
				t.Fatal("向未授权来源发送了查询")
			}
			if enabled && (target == project || target == instance) {
				return json.RawMessage(`[{"id":"d","title":"部署甲","project_id":"p","service_id":"s"}]`), nil
			}
		case "assets.references.v1":
			return json.RawMessage(`[{"id":"a","title":"其他素材","project_id":"other"}]`), nil
		case "local.references.v1":
			if target == project || target.ID == "s" {
				return json.RawMessage(`[{"id":"s","title":"服务甲","project_id":"p"}]`), nil
			}
		}
		return nil, context.Canceled
	}
	// 核对项目视角只接收本项目关系，反向视角的名称分别由项目和本机服务验证。
	a, err := idx.QueryRelated(t.Context(), project)
	if err != nil || len(a.Inbound) != 2 || a.Inbound[0].Entity != instance || a.Inbound[1].Title != "服务甲" {
		t.Fatalf("项目关联 %+v %v", a, err)
	}
	b, err := idx.QueryRelated(t.Context(), instance)
	if err != nil || len(b.Outbound) != 2 || b.Outbound[0].Title != "项目甲" || b.Outbound[1].Title != "服务甲" {
		t.Fatalf("部署关联 %+v %v", b, err)
	}
	// 可见性函数接收 string 模块标识，只拒绝部署，返回 bool，无错误。
	limited := search.WithVisibility(t.Context(), func(id string) bool { return id != "deploy" })
	a, err = idx.queryRelated(limited, project, true)
	if err != nil || len(a.Inbound) != 1 || a.Inbound[0].Entity.Module != "local" {
		t.Fatalf("撤回授权 %+v %v", a, err)
	}
	enabled = false
	a, err = idx.QueryRelated(t.Context(), project)
	if err != nil || len(a.Inbound) != 1 || a.Inbound[0].Entity.Module != "local" {
		t.Fatalf("停用来源 %+v %v", a, err)
	}
	b, err = idx.QueryRelated(t.Context(), instance)
	if err != nil || len(b.Outbound)+len(b.Inbound) != 0 {
		t.Fatalf("失效根对象 %+v %v", b, err)
	}
}

// TestProjectAIReferences 接收 t（*testing.T），无返回值。旧版缺失策略不得视为允许，人工反查不受限制。
func TestProjectAIReferences(t *testing.T) {
	idx := &Index{}
	// 输入上下文与能力标识，返回本地协议样本与空错误，无存储操作。
	idx.read = func(context.Context, string) (json.RawMessage, error) {
		return json.RawMessage(`[{"id":"legacy"},{"id":"blocked","ai_allowed":false},{"id":"allowed","ai_allowed":true}]`), nil
	}
	if got := idx.projects(t.Context(), true); len(got) != 1 || got["allowed"].ID == "" {
		t.Fatal("项目反查未按当前授权过滤")
	}
	if got := idx.projects(t.Context(), false); len(got) != 3 {
		t.Fatal("普通项目反查丢失")
	}
}

// TestSharedKnowledgeLinks 接收 t（*testing.T），无返回值。使用纯消息样本校验多项目反向查询和主树重复项合并，错误即终止。
func TestSharedKnowledgeLinks(t *testing.T) {
	projects := map[string]projectMeta{"a": {ID: "a", NoteID: "shared", Knowledge: []string{"shared", "other"}}, "b": {ID: "b", Knowledge: []string{"shared"}}}
	response := RelatedResponse{Entity: search.EntityRef{Module: "notes", Type: "note", ID: "shared"}}
	projectNoteLinks(&response, projects)
	if len(response.Inbound) != 2 || response.Inbound[0].Entity.ID != "a" || response.Inbound[1].Entity.ID != "b" {
		t.Fatal("多项目反向引用不完整")
	}
	project := RelatedResponse{Entity: response.Inbound[0].Entity}
	projectNoteLinks(&project, projects)
	if len(project.Outbound) != 2 || project.Outbound[1].Entity.ID != "other" {
		t.Fatal("主笔记与资料重复计数")
	}
}
