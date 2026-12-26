package codelab

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	ai "github.com/tp-life/workbench/ai"
)

// handleQuiz sets questions about one file, or grades one answer. The last quiz of every file is
// kept (CodelabQuiz), so answers and comments survive leaving the page.
func (m *Module) handleQuiz(w http.ResponseWriter, r *http.Request) {
	if !m.aiReady() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "未配置 AI 服务"})
		return
	}
	rp := m.clonedRepo(w, r)
	if rp == nil {
		return
	}
	var body struct {
		File     string `json:"file"`
		RouteID  string `json:"route_id"`
		Question string `json:"question"`
		Answer   string `json:"user_answer"` // with question: grade this answer
	}
	_ = decodeJSON(r, &body)
	analysis, _ := m.getOrRunAnalysis(rp, false)

	quizKey := strings.TrimSpace(body.File)
	targetLabel := "文件：" + quizKey
	var ctxTxt string
	if rid := strings.TrimSpace(body.RouteID); rid != "" {
		rt, err := m.Store.GetCodelabRoute(rid)
		if err != nil || rt.RepoID != rp.ID {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "阅读路线不存在"})
			return
		}
		quizKey = "route:" + rt.ID
		targetLabel = "阅读路线：「" + rt.Goal + "」"
		ctxTxt = BuildRouteContext(analysis, rp.LocalDir, rt, fileContextLimit)
	} else if strings.HasPrefix(quizKey, "route:") {
		rid := strings.TrimPrefix(quizKey, "route:")
		if rt, err := m.Store.GetCodelabRoute(rid); err == nil && rt.RepoID == rp.ID {
			targetLabel = "阅读路线：「" + rt.Goal + "」"
			ctxTxt = BuildRouteContext(analysis, rp.LocalDir, rt, fileContextLimit)
		}
	} else {
		ctxTxt = BuildFileContext(analysis, rp.LocalDir, quizKey, fileContextLimit)
	}
	if strings.TrimSpace(ctxTxt) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "读不到对应的源码内容"})
		return
	}
	if strings.TrimSpace(body.Question) != "" {
		m.gradeQuiz(w, r, rp, quizKey, targetLabel, body.Question, strings.TrimSpace(body.Answer), ctxTxt)
		return
	}

	prompt := fmt.Sprintf("仓库：%s，刚读完%s\n代码上下文：\n%s\n\n请出 3 道检验理解深度的简答题（如果是路线检验，请侧重串联多个关键环节的设计意图与协作关系），严格返回 JSON 数组：[{\"question\":\"...\",\"key_points\":\"...\"}]",
		rp.DisplayName, targetLabel, ctxTxt)
	res, err := m.AI.Stream(r.Context(), ai.Request{
		System:   "你是源码阅读检验官，严格输出 JSON 数组。",
		Messages: []ai.Message{{Role: "user", Content: prompt}},
	}, nil)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	var items []CodelabQuizItem
	for _, q := range extractJSONArray[CodelabQuizItem](res.Text) {
		if strings.TrimSpace(q.Question) != "" {
			items = append(items, CodelabQuizItem{Question: q.Question, KeyPoints: q.KeyPoints})
		}
	}
	if len(items) == 0 {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "AI 没有按要求出题，请重试"})
		return
	}
	m.quizMu.Lock()
	defer m.quizMu.Unlock()
	m.saveQuiz(w, CodelabQuiz{RepoID: rp.ID, Commit: rp.Commit, File: quizKey, Items: items})
}

func (m *Module) gradeQuiz(w http.ResponseWriter, r *http.Request, rp *CodelabRepo, file, targetLabel, question, answer, ctxTxt string) {
	if answer == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请先写下你的回答"})
		return
	}
	find := func() (*CodelabQuiz, int) {
		quiz, err := m.Store.GetCodelabQuiz(CodelabQuizID(rp.ID, file))
		if err != nil {
			return nil, 0
		}
		for i, it := range quiz.Items {
			if it.Question == question {
				return quiz, i
			}
		}
		return nil, 0
	}
	const gone = "这道题已经被新的检验替换，请刷新后再答"
	quiz, i := find()
	if quiz == nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": gone})
		return
	}
	prompt := fmt.Sprintf("仓库：%s，%s\n检验问题：%s\n参考要点：%s\n读者回答：%s\n\n参考代码上下文：\n%s\n\n请点评回答是否准确、有无遗漏，并给出简明标准答案。第一行只写评级，good（基本正确）、partial（有遗漏）或 poor（没答对）三选一；从第二行开始写中文 Markdown 点评。",
		rp.DisplayName, targetLabel, question, quiz.Items[i].KeyPoints, answer, ctxTxt)
	res, err := m.AI.Stream(r.Context(), ai.Request{
		System:   "你是源码阅读检验官，点评精准客观。",
		Messages: []ai.Message{{Role: "user", Content: prompt}},
	}, nil)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	// Other questions may have been graded, or the quiz replaced, while the model was answering.
	m.quizMu.Lock()
	defer m.quizMu.Unlock()
	if quiz, i = find(); quiz == nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": gone})
		return
	}
	it := &quiz.Items[i]
	it.Answer = answer
	it.Verdict, it.Feedback = splitVerdict(res.Text)
	it.GradedAt = time.Now().Unix()
	m.saveQuiz(w, *quiz)
}

func (m *Module) saveQuiz(w http.ResponseWriter, quiz CodelabQuiz) {
	saved, err := m.Store.SaveCodelabQuiz(quiz)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, saved)
}

// splitVerdict reads the rating line of a comment; without one the whole text is the comment.
func splitVerdict(text string) (verdict, feedback string) {
	text = strings.TrimSpace(text)
	first, rest, _ := strings.Cut(text, "\n")
	word := strings.ToLower(strings.Trim(strings.TrimSpace(first), "*`#。.：: "))
	switch word {
	case "good", "partial", "poor":
		return word, strings.TrimSpace(rest)
	}
	return "", text
}
