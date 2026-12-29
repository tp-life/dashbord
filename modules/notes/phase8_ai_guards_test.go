// 使用本地记录模型与内存能力注册器复核知识库的边界。测试不访问真实服务，所有笔记均在独立临时库创建。
package notes

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// aiFixture 接收测试句柄，返回隔离的模块、记录模型与合成笔记；初始化错误直接终止当前测试。
func aiFixture(t *testing.T) (*Module, *recordingLLM, *Note) {
	t.Helper()
	m, st := openPhase0TestModule(t)
	model := &recordingLLM{}
	m.AI = model
	n, err := st.CreateNote(Note{Title: "测试目录", Content: "第一段说明。\n\n研发经费拟用于采购设备。\n\n[不可发送别名](#notes/hidden_hidden) [[hidden_hidden|隐私标签]] <div data-note-ref=\"hidden_hidden\" data-anchor=\"\"></div>"})
	if err != nil {
		t.Fatal(err)
	}
	return m, model, n
}

// askFixture 接收测试句柄、模块与范围请求，返回明确核权后的本地回答凭证。任何意外拒绝都会使测试失败。
func askFixture(t *testing.T, m *Module, req AIEvidenceReq) aiAnswerProof {
	t.Helper()
	ctx := context.Background()
	p, err := m.previewEvidence(ctx, req)
	if err != nil || p.PreviewID == "" {
		t.Fatalf("预览失败 %+v %v", p, err)
	}
	ans, err := m.AskKnowledgeBase(ctx, AIAskReq{AIEvidenceReq: req, Authorized: true, PreviewID: p.PreviewID})
	if err != nil || ans.Receipt == "" {
		t.Fatalf("提问失败 %+v %v", ans, err)
	}
	return aiAnswerProof{Request: req, Answer: ans.Answer, Receipt: ans.Receipt}
}

// TestPhase8ScopeAndSemanticIndex 使用 t（测试句柄）检验七种范围、段落与工作台协议。无返回值，越权或错误扩展会失败。
func TestPhase8ScopeAndSemanticIndex(t *testing.T) {
	m, model, n := aiFixture(t)
	ctx := context.Background()
	child, err := m.st.CreateNote(Note{Title: "子页", ParentID: n.ID, Content: "设备采购列表"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := m.st.CreateNote(Note{Title: "无关页", Content: "别的项目"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		req   AIEvidenceReq
		count int
	}{
		{AIEvidenceReq{Scope: AIScopeSelection, NoteID: n.ID, SelectionText: "经费"}, 1},
		{AIEvidenceReq{Scope: AIScopeSelection, NoteID: n.ID, SelectionText: "不可发送别名"}, 0},
		{AIEvidenceReq{Scope: AIScopeSelection, SelectionText: "外部正文"}, 0},
		{AIEvidenceReq{Scope: AIScopeNote, NoteID: n.ID}, 2},
		{AIEvidenceReq{Scope: AIScopeNotes, NoteIDs: []string{n.ID, n.ID, other.ID}}, 2},
		{AIEvidenceReq{Scope: AIScopeFolder, FolderID: n.ID}, 2},
		{AIEvidenceReq{Scope: AIScopeSearch, SearchQuery: "列表", Semantic: true}, 1},
		{AIEvidenceReq{Scope: AIScopeKB}, 0},
		{AIEvidenceReq{Scope: AIScopeKB, Semantic: true}, 1},
	} {
		tc.req.Question = "预算"
		res, err := m.previewEvidence(ctx, tc.req)
		if err != nil || len(res.Evidence) != tc.count {
			t.Fatalf("范围 %+v 结果 %+v 错误 %v", tc.req, res, err)
		}
		if tc.req.Scope == AIScopeSearch && res.Evidence[0].NoteID != child.ID {
			t.Fatal("语义检索扩大了搜索范围")
		}
		if tc.req.Scope == AIScopeKB && tc.req.Semantic && res.Evidence[0].ParagraphIndex != 1 {
			t.Fatal("未定位到经费段落")
		}
	}
	req := AIEvidenceReq{Scope: AIScopeWorkbench, Question: "预算"}
	if _, err := m.previewEvidence(ctx, req); err == nil {
		t.Fatal("能力缺失不应静默降级")
	}
	// 仅使用协议 JSON 声明宿主搜索替身。锁定来源和笔记自身的宿主摘要绝不进入发送内容。
	br := broker.New(func(string) bool { return true }, func() bool { return false })
	cap := broker.Cap[evidenceQuery, evidenceMatches](searchCapabilityID)
	err = cap.Provide(br, "search", module.CapabilitySpec{ID: searchCapabilityID, Title: "本地检索", Effect: "read"}, func(_ context.Context, caller broker.Caller, q evidenceQuery) (evidenceMatches, error) {
		if caller.ID != "notes" || q.Query != "预算" {
			t.Fatal("错误的调用方或问题")
		}
		var matches evidenceMatches
		err := json.Unmarshal([]byte(`{"hits":[{"entity":{"module":"demo","type":"task","id":"1"},"title":"可见资料","subtitle":"合成公开正文","link":{"module":"demo","ref":"1"}},{"entity":{"module":"demo","type":"task","id":"2"},"title":"不可发送","locked":true,"link":{"module":"demo","ref":"2"}},{"entity":{"module":"notes","type":"note","id":"3"},"title":"未经核验的笔记摘要","link":{"module":"notes","ref":"3"}}]}`), &matches)
		return matches, err
	})
	if err != nil {
		t.Fatal(err)
	}
	m.workbench = brokerEvidenceSearch{br}
	if model.calls != 0 {
		t.Fatal("预览发生了模型请求")
	}
	proof := askFixture(t, m, req)
	if model.calls != 1 || !strings.Contains(model.lastUser, "合成公开正文") || strings.Contains(model.lastUser, "不可发送") || strings.Contains(model.lastUser, "未经核验") {
		t.Fatalf("工作台核验失败 %q", model.lastUser)
	}
	m.workbench = nil
	if _, err := m.verifyAnswer(ctx, proof); err == nil {
		t.Fatal("停用能力后仍可回看")
	}
}

// TestPhase8PreviewBindingAndHistory 以 t（测试句柄）验证授权冒用、撤权、重放、伪造引用和历史。无返回值，任一错误授权均失败。
func TestPhase8PreviewBindingAndHistory(t *testing.T) {
	m, model, n := aiFixture(t)
	ctx := context.Background()
	req := AIEvidenceReq{Scope: AIScopeNote, NoteID: n.ID, Question: "经费"}
	p, err := m.previewEvidence(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	ask := AIAskReq{AIEvidenceReq: req, Authorized: true, PreviewID: p.PreviewID}
	ask.Question = "其他问题"
	if _, err := m.AskKnowledgeBase(ctx, ask); err == nil {
		t.Fatal("变更问题后沿用授权")
	}
	ask.Question = req.Question
	m.grants.revoke(p.PreviewID)
	if _, err := m.AskKnowledgeBase(ctx, ask); err == nil || model.calls > 0 {
		t.Fatal("撤权后触发模型")
	}
	p, err = m.previewEvidence(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	ask.PreviewID = p.PreviewID
	answer, err := m.AskKnowledgeBase(ctx, ask)
	if err != nil || len(answer.Citations) != 1 || answer.Citations[0].ParagraphIndex != 1 {
		t.Fatalf("应仅返回被引用的经费段 %+v %v", answer, err)
	}
	if strings.Contains(model.lastUser, "不可发送") || strings.Contains(model.lastUser, "隐私标签") || strings.Contains(model.lastUser, "hidden_hidden") {
		t.Fatal("间接摘要外泄")
	}
	if _, err := m.AskKnowledgeBase(ctx, ask); err == nil || model.calls != 1 {
		t.Fatal("凭据被重放")
	}
	proof := aiAnswerProof{Request: req, Receipt: answer.Receipt, Answer: answer.Answer}
	if _, err := m.verifyAnswer(ctx, proof); err != nil {
		t.Fatal(err)
	}
	model.replyAnswer = "编造来源 [ev-888]"
	p, err = m.previewEvidence(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	ask.PreviewID = p.PreviewID
	if _, err := m.AskKnowledgeBase(ctx, ask); err == nil {
		t.Fatal("接受了虚构引用")
	}
	p, err = m.previewEvidence(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	ask.PreviewID = p.PreviewID
	changed := "经费有调整"
	if _, err = m.st.UpdateNote(n.ID, NotePatch{Content: &changed}); err != nil {
		t.Fatal(err)
	}
	if _, err = m.AskKnowledgeBase(ctx, ask); err == nil || model.calls != 2 {
		t.Fatal("内容漂移后仍然发送")
	}
	if _, err = m.verifyAnswer(ctx, proof); err == nil {
		t.Fatal("失效历史仍然可见")
	}
	model.replyAnswer = ""
	proof = askFixture(t, m, req)
	if _, _, err = m.st.SetNoteAIExclude(n.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err = m.verifyAnswer(ctx, proof); err == nil {
		t.Fatal("权限改变后仍然可见")
	}
	if _, err = m.previewAIWrite(ctx, AIApplySuggestionReq{Mode: "new_note", Content: proof.Answer, Proof: proof}); err == nil {
		t.Fatal("已撤权的来源仍然允许保存")
	}
}

// TestPhase8WriteModesAndGuardedUndo 接收 t（测试句柄）逐种检查差异、拒绝、精确基线、修订和撤销。无返回值，错误写入时失败。
func TestPhase8WriteModesAndGuardedUndo(t *testing.T) {
	for _, mode := range []string{"replace_selection", "insert_after", "append", "replace_body", "new_note"} {
		t.Run(mode, func(t *testing.T) {
			m, model, n := aiFixture(t)
			ctx := context.Background()
			model.replyAnswer = "建议一 [ev-1]\n\n建议二 [ev-1]"
			scope := AIEvidenceReq{Scope: AIScopeSelection, Question: "润色", NoteID: n.ID, SelectionText: "第一段说明。"}
			if mode == "replace_body" {
				scope.Scope = AIScopeNote
				scope.SelectionText = ""
			}
			proof := askFixture(t, m, scope)
			req := AIApplySuggestionReq{Mode: mode, Proof: proof, TargetNoteID: n.ID, BaseUpdatedAt: n.UpdatedAt, Content: "建议一 [ev-1]"}
			plan, err := m.previewAIWrite(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			cur, err := m.st.GetNote(n.ID)
			if err != nil || cur.Content != n.Content {
				t.Fatal("预览不应修改原文")
			}
			if _, err = m.applyAI(ctx, req); err == nil {
				t.Fatal("缺少预览凭据仍然写入")
			}
			req.WriteID = plan.WriteID
			forged := req
			forged.Content = "建议二 [ev-1]"
			if _, err = m.applyAI(ctx, forged); err == nil {
				t.Fatal("未确认的段落被写入")
			}
			result, err := m.applyAI(ctx, req)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(result.Note.Content, "建议二") || !strings.Contains(result.Note.Content, "建议一") {
				t.Fatal("勾选段落出现偏差")
			}
			if mode == "insert_after" && !strings.Contains(result.Note.Content, scope.SelectionText) {
				t.Fatal("保留原文插入丢失选区")
			}
			if mode == "new_note" && !strings.Contains(result.Note.Content, "#notes/"+n.ID) {
				t.Fatal("缺少稳定出处")
			}
			if _, err = m.applyAI(ctx, req); err == nil {
				t.Fatal("重复接受同一份预览")
			}
			undo := aiUndoReq{UndoID: result.UndoID, NoteID: result.Note.ID, RevisionID: result.RevisionID}
			if _, err = m.undoAI(ctx, undo); err != nil {
				t.Fatal(err)
			}
			after, err := m.st.GetNote(result.Note.ID)
			if err != nil || mode == "new_note" && after.DeletedAt == nil || mode != "new_note" && after.Content != n.Content {
				t.Fatalf("撤销失败 %+v %v", after, err)
			}
			if _, err = m.undoAI(ctx, undo); err == nil {
				t.Fatal("重复撤销")
			}
		})
	}
}

// blockingAI 用于模拟已经开始但尚未返回的请求，测试显式撤权是否传播到模型上下文。
type blockingAI struct{ started chan struct{} }

// Configured 无参数，返回已配置的模拟状态，无错误。
func (*blockingAI) Configured() bool { return true }

// Complete 收到上下文、系统提示和用户提示后等待取消，返回空答案与取消错误；不执行真实联网。
func (a *blockingAI) Complete(ctx context.Context, _, _ string) (string, string, error) {
	close(a.started)
	<-ctx.Done()
	return "", "", ctx.Err()
}

// TestPhase8CancelInFlight 接收测试句柄，验证撤权能够中断待返回的请求；无返回值，阻塞超时即失败。
func TestPhase8CancelInFlight(t *testing.T) {
	m, _, n := aiFixture(t)
	model := &blockingAI{started: make(chan struct{})}
	m.AI = model
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req := AIEvidenceReq{Scope: AIScopeNote, NoteID: n.ID, Question: "测试"}
	p, err := m.previewEvidence(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := m.AskKnowledgeBase(ctx, AIAskReq{AIEvidenceReq: req, PreviewID: p.PreviewID, Authorized: true})
		done <- err
	}()
	select {
	case <-model.started:
	case <-ctx.Done():
		t.Fatal("模型未启动")
	}
	m.grants.revoke(p.PreviewID)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("撤权后仍返回回答")
		}
	case <-ctx.Done():
		t.Fatal("撤权未中止网络调用")
	}
}

// TestPhase8ConcurrentTargetEdits 以 t（测试句柄）复现预览后、写入后两次独立目标变更。无返回值，覆盖新编辑即失败。
func TestPhase8ConcurrentTargetEdits(t *testing.T) {
	m, _, source := aiFixture(t)
	ctx := context.Background()
	proof := askFixture(t, m, AIEvidenceReq{Scope: AIScopeNote, NoteID: source.ID, Question: "提取待办"})
	target, err := m.st.CreateNote(Note{Title: "独立的目标页面", Content: "原文"})
	if err != nil {
		t.Fatal(err)
	}
	req := AIApplySuggestionReq{Mode: "append", TargetNoteID: target.ID, BaseUpdatedAt: target.UpdatedAt, Proof: proof, Content: proof.Answer}
	plan, err := m.previewAIWrite(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	req.WriteID = plan.WriteID
	next := "其他设备的更新"
	target, err = m.st.UpdateNote(target.ID, NotePatch{Content: &next})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.applyAI(ctx, req); err == nil {
		t.Fatal("旧预览覆盖了并发修改")
	}
	req.BaseUpdatedAt = target.UpdatedAt
	plan, err = m.previewAIWrite(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	req.WriteID = plan.WriteID
	applied, err := m.applyAI(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	next = "写入后的新编辑"
	if _, err = m.st.UpdateNote(target.ID, NotePatch{Content: &next}); err != nil {
		t.Fatal(err)
	}
	if _, err = m.undoAI(ctx, aiUndoReq{NoteID: target.ID, RevisionID: applied.RevisionID, UndoID: applied.UndoID}); err == nil {
		t.Fatal("撤销覆盖了写入后的新编辑")
	}
	current, err := m.st.GetNote(target.ID)
	if err != nil || current.Content != next {
		t.Fatal("目标页的新内容丢失")
	}
}
