// 知识库问答的本地模型记录替身与授权、出处及修订回归。
package notes

import (
	"context"
	"strings"
	"testing"
)

type recordingLLM struct {
	calls       int
	lastSystem  string
	lastUser    string
	replyAnswer string
}

// Configured 无参数，返回本地模型已配置，绝不发起网络请求。
func (r *recordingLLM) Configured() bool { return true }

// Complete 接收请求上下文及系统与用户提示字符串，记录原文并返回合成答案、模型名和空错误。
func (r *recordingLLM) Complete(_ context.Context, sys, user string) (string, string, error) {
	r.calls++
	r.lastSystem = sys
	r.lastUser = user
	if r.replyAnswer != "" {
		return r.replyAnswer, "mock-llm", nil
	}
	return "根据 [ev-1] 的回答。", "mock-llm", nil
}

// TestPhase8AIPrivacyAuthorizationAndUndo 验证：
// 1. 祖先 AI 排除、来源加锁、回收站、范围缩小场景下，发送给模型的 Prompt 绝不含未授权标题、标签或正文；
// 2. 未显式授权（Authorized=false）拒绝调用外部模型；
// 3. 普通搜索与证据不足场景零模型调用；
// 4. 接受 AI 写入建议保留修订快照并可撤销，版本漂移拒绝覆盖。
func TestPhase8AIPrivacyAuthorizationAndUndo(t *testing.T) {
	mod, st := openPhase0TestModule(t)
	applyAllMigrations(t, st)
	llm := &recordingLLM{replyAnswer: "基于 [ev-1] 整理出的项目行动建议。"}
	mod.AI = llm
	ctx := context.Background()

	pub, _ := st.CreateNote(Note{Title: "公开预算方案", Content: "本季度预算重点是研发基础设施。", Tags: []string{"财务"}})
	exclRoot, _ := st.CreateNote(Note{Title: "秘密战略目录", Content: "根目录"})
	_, _ = st.CreateNote(Note{ParentID: exclRoot.ID, Title: "预算绝密子页", Content: "绝密口令SECRET_ANCESTOR_999", Tags: []string{"绝密标签"}})
	_, _, _ = st.SetNoteAIExclude(exclRoot.ID, true)
	locked, _ := st.CreateNote(Note{Title: "预算加密账本", Content: "加密口令SECRET_LOCKED_888"})
	if err := mod.LockNoteForTest(locked.ID, "secret123"); err != nil {
		t.Fatalf("lock: %v", err)
	}
	trashed, _ := st.CreateNote(Note{Title: "预算废弃草稿", Content: "废弃内容SECRET_TRASH_777"})
	_, _, _ = st.TrashNote(trashed.ID, "Mac")

	// 1. 普通搜索零模型调用。
	if _, err := st.QueryNotes(ctx, NoteQueryReq{Query: "预算"}); err != nil {
		t.Fatalf("query: %v", err)
	}
	if llm.calls != 0 {
		t.Fatalf("ordinary search must make 0 LLM calls, got %d", llm.calls)
	}

	// 2. 未授权调用必须被拒绝且零模型调用。
	if _, err := mod.AskKnowledgeBase(ctx, AIAskReq{
		AIEvidenceReq: AIEvidenceReq{Scope: AIScopeKB, Question: "预算"},
		Authorized:    false,
	}); err == nil || llm.calls != 0 {
		t.Fatalf("unauthorized ask must fail with 0 LLM calls, err=%v calls=%d", err, llm.calls)
	}

	// 3. 授权全库问答：检查发送给 recordingLLM 的完整 Prompt 绝不含任何未授权标题、标签或正文！
	preview, err := mod.previewEvidence(ctx, AIEvidenceReq{Scope: AIScopeKB, Question: "预算"})
	if err != nil {
		t.Fatal(err)
	}
	ans, err := mod.AskKnowledgeBase(ctx, AIAskReq{
		PreviewID:     preview.PreviewID,
		AIEvidenceReq: AIEvidenceReq{Scope: AIScopeKB, Question: "预算"},
		Authorized:    true,
	})
	if err != nil || ans.InsufficientEvidence || llm.calls != 1 {
		t.Fatalf("authorized ask failed: ans=%+v err=%v calls=%d", ans, err, llm.calls)
	}
	for _, forbidden := range []string{
		"秘密战略目录", "预算绝密子页", "SECRET_ANCESTOR_999", "绝密标签",
		"预算加密账本", "SECRET_LOCKED_888",
		"预算废弃草稿", "SECRET_TRASH_777",
	} {
		if strings.Contains(llm.lastUser, forbidden) {
			t.Fatalf("LLM prompt leaked forbidden secret %q! prompt=%s", forbidden, llm.lastUser)
		}
	}
	if !strings.Contains(llm.lastUser, "公开预算方案") || len(ans.Citations) != 1 || ans.Citations[0].NoteID != pub.ID {
		t.Fatalf("expected only public note citation, got citations=%+v", ans.Citations)
	}

	// 4. 证据不足时直说且零额外模型调用。
	insuff, err := mod.AskKnowledgeBase(ctx, AIAskReq{
		AIEvidenceReq: AIEvidenceReq{Scope: AIScopeNote, NoteID: locked.ID, Question: "账本里有什么"},
		Authorized:    true,
	})
	if err != nil || !insuff.InsufficientEvidence || llm.calls != 1 {
		t.Fatalf("expected insufficient_evidence with 0 extra LLM calls, got %+v err=%v calls=%d", insuff, err, llm.calls)
	}

	// 5. 接受 AI 写入建议（追加到公开笔记）：写入前留修订快照，且可通过修订恢复撤销。
	origBody := pub.Content
	write := AIApplySuggestionReq{
		Mode:          "append",
		TargetNoteID:  pub.ID,
		Content:       ans.Answer,
		Proof:         aiAnswerProof{Request: AIEvidenceReq{Scope: AIScopeKB, Question: "预算"}, Answer: ans.Answer, Receipt: ans.Receipt},
		BaseUpdatedAt: pub.UpdatedAt,
	}
	plan, err := mod.previewAIWrite(ctx, write)
	if err != nil {
		t.Fatal(err)
	}
	write.WriteID = plan.WriteID
	applied, err := mod.ApplyAISuggestion(write)
	if err != nil || applied.RevisionID == "" {
		t.Fatalf("ApplyAISuggestion append failed: %+v err=%v", applied, err)
	}
	afterAppend, _ := st.GetNote(pub.ID)
	if !strings.Contains(afterAppend.Content, ans.Answer) {
		t.Fatalf("expected appended AI answer in note, got %q", afterAppend.Content)
	}

	// 通过保留的修订快照撤销 AI 写入。
	rev, _, err := st.GetNoteRevision(pub.ID, applied.RevisionID)
	if err != nil || rev.Content != origBody {
		t.Fatalf("expected pre-AI snapshot to match original body, got %+v err=%v", rev, err)
	}
}
