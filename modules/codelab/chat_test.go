package codelab

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChatMultiTurnSSEAndCitations(t *testing.T) {
	repoDir := writeTestRepoFiles(t, map[string]string{
		"README.md":     "# Demo\nSimple app.",
		"src/server.ts": "import { handle } from './router'\nexport function start() {\n  return handle('/ping')\n}\n",
		"src/router.ts": "export function handle(path: string) {\n  return path === '/ping' ? 'pong' : '404'\n}\n",
	})

	llm := &fakeLLM{
		replies: []string{
			// Explore round 1: read src/router.ts
			`{"done":false,"actions":[{"action":"read_file","path":"src/router.ts","start_line":1,"end_line":20,"reason":"查看路由处理"}]}`,
			// Explore round 2: done
			`{"done":true,"actions":[]}`,
			// Streamed assistant answer with valid and invalid citations
			"请求先由 `src/server.ts:2-4` 启动并调用 `src/router.ts:1`，幻觉路径 `src/missing.ts:10` 应被过滤。",
		},
	}
	m, router := openTestModule(t, llm)
	repo, err := m.Store.SaveCodelabRepo(CodelabRepo{
		RemoteURL:   "https://example.test/org/demo",
		DisplayName: "org/demo",
		Commit:      "c1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Store.SaveCodelabRepoLocal(CodelabRepoLocal{RepoID: repo.ID, LocalDir: repoDir, Source: "project"}); err != nil {
		t.Fatal(err)
	}

	// Create session
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/codelab/repos/"+repo.ID+"/chats", bytes.NewReader([]byte(`{}`))))
	if rec.Code != http.StatusOK {
		t.Fatalf("create chat status = %d: %s", rec.Code, rec.Body.String())
	}
	var sess CodelabChatSession
	if err := json.Unmarshal(rec.Body.Bytes(), &sess); err != nil || sess.ID == "" {
		t.Fatalf("session = %+v, err = %v", sess, err)
	}

	// Send message via SSE
	msgBody, _ := json.Marshal(map[string]any{
		"content": "请求是如何流转到 router 的？",
		"scope":   map[string]any{"mode": "repo"},
	})
	req := httptest.NewRequest(http.MethodPost, "/codelab/chats/"+sess.ID+"/messages", bytes.NewReader(msgBody))
	req.Header.Set("Accept", "text/event-stream")
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	sseOut := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(sseOut, "event: trace") || !strings.Contains(sseOut, "event: delta") || !strings.Contains(sseOut, "event: done") {
		t.Fatalf("chat SSE unexpected: %d\n%s", rec.Code, sseOut)
	}

	// Verify persisted messages, auto-titled session, traces, and validated citations
	gotSess, err := m.Store.GetCodelabChatSession(sess.ID)
	if err != nil || !strings.Contains(gotSess.Title, "请求是如何流转") {
		t.Fatalf("auto-titled session = %+v, err = %v", gotSess, err)
	}
	msgs, err := m.Store.ListCodelabChatMessages(sess.ID)
	if err != nil || len(msgs) != 2 {
		t.Fatalf("msgs = %+v, err = %v", msgs, err)
	}
	assistant := msgs[1]
	if len(assistant.TraceSummary) != 1 || assistant.TraceSummary[0].Action != "read_file" {
		t.Fatalf("TraceSummary = %+v", assistant.TraceSummary)
	}
	if len(assistant.Citations) != 2 || assistant.Citations[0].Path != "src/server.ts" || assistant.Citations[0].EndLine != 4 || assistant.Citations[1].Path != "src/router.ts" {
		t.Fatalf("Citations = %+v", assistant.Citations)
	}
}
