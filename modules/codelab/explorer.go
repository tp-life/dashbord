package codelab

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	ai "github.com/tp-life/workbench/ai"
)

// ExploreTrace records a lightweight summary of one read-only repository inspection step performed
// by the AI explorer. Raw file contents are never stored in traces.
type ExploreTrace struct {
	Action  string `json:"action"`  // list_dir | search | read_file | go_symbol
	Target  string `json:"target"`  // e.g. "cmd/main.go:1-120"
	Summary string `json:"summary"` // short human-readable description
}

// ExploreBudget bounds the AI exploration loop so token usage and latency stay predictable even
// on huge monorepos.
type ExploreBudget struct {
	MaxRounds int
	MaxFiles  int
	MaxRunes  int
}

func defaultExploreBudget(rounds int) ExploreBudget {
	if rounds <= 0 {
		rounds = 3
	}
	return ExploreBudget{
		MaxRounds: rounds,
		MaxFiles:  8,
		MaxRunes:  24000,
	}
}

type exploreAction struct {
	Action     string `json:"action"` // list_dir | search | read_file | go_symbol | done
	Path       string `json:"path,omitempty"`
	StartLine  int    `json:"start_line,omitempty"`
	EndLine    int    `json:"end_line,omitempty"`
	Query      string `json:"query,omitempty"`
	PathPrefix string `json:"path_prefix,omitempty"`
	Name       string `json:"name,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

type explorePlan struct {
	Done    bool            `json:"done"`
	Actions []exploreAction `json:"actions"`
}

// ExploreResult holds the gathered repository snippets and lightweight traces after exploration.
type ExploreResult struct {
	Context       string
	Traces        []ExploreTrace
	ExploredFiles []string
}

type exploreEmitter func(event string, data any)

// exploreRepo runs a provider-agnostic, bounded multi-step inspection loop: the model requests
// read-only actions (list_dir, search, read_file, go_symbol) via JSON, the backend executes them
// locally within subdir/path safety boundaries, and returns the collected context.
func (m *Module) exploreRepo(
	ctx context.Context,
	rp *CodelabRepo,
	prof *RepoProfile,
	goRes *AnalysisResult,
	task string,
	budget ExploreBudget,
	emit exploreEmitter,
) (*ExploreResult, error) {
	if budget.MaxRounds <= 0 {
		budget = defaultExploreBudget(3)
	}
	sd := cleanSubdir(rp.Subdir)
	summary := formatProfileSummary(prof, goRes)

	var snippets strings.Builder
	var traces []ExploreTrace
	filesSeen := map[string]bool{}
	usedRunes := 0

	appendSnippet := func(header, body string) {
		body = strings.TrimSpace(body)
		if body == "" {
			return
		}
		remaining := budget.MaxRunes - usedRunes
		if remaining <= 200 {
			return
		}
		block := fmt.Sprintf("### %s\n%s\n\n", header, body)
		if utf8.RuneCountInString(block) > remaining {
			block = truncateRunes(block, remaining) + "\n...\n"
		}
		snippets.WriteString(block)
		usedRunes += utf8.RuneCountInString(block)
	}

	hasGo := goRes != nil && len(goRes.Symbols) > 0
	goHint := ""
	if hasGo {
		goHint = "\n- {\"action\":\"go_symbol\",\"name\":\"类型或函数名\",\"reason\":\"...\"}"
	}

	sysPrompt := "你是源码仓库探索助手。根据仓库概览与任务目标，挑选最值得阅读的关键文件或搜索关键词。" +
		"严格只输出一个 JSON 对象，不要输出任何额外解释：" +
		`{"done":false,"actions":[{"action":"read_file","path":"相对路径","start_line":1,"end_line":140,"reason":"查看入口"}]}` +
		"\n可用 action：" +
		"\n- {\"action\":\"list_dir\",\"path\":\"目录路径\",\"reason\":\"...\"}" +
		"\n- {\"action\":\"search\",\"query\":\"关键词\",\"path_prefix\":\"可选目录前缀\",\"reason\":\"...\"}" +
		"\n- {\"action\":\"read_file\",\"path\":\"文件相对路径\",\"start_line\":1,\"end_line\":160,\"reason\":\"...\"}" +
		goHint +
		"\n每轮最多 3 个动作；信息已足够完成任务时返回 {\"done\":true,\"actions\":[]}。"

	for round := 1; round <= budget.MaxRounds; round++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if len(filesSeen) >= budget.MaxFiles || usedRunes >= budget.MaxRunes-400 {
			break
		}
		if emit != nil {
			emit("status", map[string]any{
				"phase":   "exploring",
				"round":   round,
				"message": fmt.Sprintf("第 %d/%d 轮：规划需要查阅的源码...", round, budget.MaxRounds),
			})
		}

		var userMsg strings.Builder
		fmt.Fprintf(&userMsg, "仓库：%s\n任务：%s\n\n仓库概览：\n%s\n", rp.DisplayName, task, summary)
		if snippets.Len() > 0 {
			fmt.Fprintf(&userMsg, "\n已查阅到的源码与检索结果（第 %d/%d 轮前）：\n%s\n", round, budget.MaxRounds, snippets.String())
		}
		fmt.Fprintf(&userMsg, "\n剩余文件读取配额：%d，剩余字符配额：%d。请决定下一步要查阅的文件，或返回 done:true。",
			budget.MaxFiles-len(filesSeen), max(0, budget.MaxRunes-usedRunes))

		res, err := m.AI.Stream(ctx, ai.Request{
			System:    sysPrompt,
			Messages:  []ai.Message{{Role: "user", Content: userMsg.String()}},
			MaxTokens: 900,
		}, nil)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// Non-fatal on later rounds if we already collected useful context.
			if round > 1 && snippets.Len() > 0 {
				break
			}
			return nil, err
		}

		var plan explorePlan
		raw := extractJSONObject(res.Text)
		if json.Unmarshal([]byte(raw), &plan) != nil || plan.Done || len(plan.Actions) == 0 {
			break
		}

		acted := false
		for i, act := range plan.Actions {
			if i >= 3 || usedRunes >= budget.MaxRunes-200 {
				break
			}
			switch strings.ToLower(strings.TrimSpace(act.Action)) {
			case "done":
				goto finished
			case "list_dir":
				dirPath := normalizeRelPath(act.Path)
				if sd != "" && dirPath == "" {
					dirPath = sd
				}
				if sd != "" && !inSubdir(dirPath, sd) {
					continue
				}
				out := execListDir(rp.LocalDir, dirPath)
				if out == "" {
					continue
				}
				acted = true
				target := dirPath
				if target == "" {
					target = "."
				}
				tr := ExploreTrace{Action: "list_dir", Target: target, Summary: firstNonEmpty(act.Reason, "列出目录结构")}
				traces = append(traces, tr)
				if emit != nil {
					emit("trace", tr)
				}
				appendSnippet("目录 "+target, out)

			case "search":
				q := strings.TrimSpace(act.Query)
				if utf8.RuneCountInString(q) < 2 {
					continue
				}
				prefix := normalizeRelPath(act.PathPrefix)
				if sd != "" && (prefix == "" || !inSubdir(prefix, sd)) {
					prefix = sd
				}
				out := execScopedSearch(rp.LocalDir, q, prefix, 25)
				acted = true
				target := q
				if prefix != "" {
					target = q + " (" + prefix + ")"
				}
				tr := ExploreTrace{Action: "search", Target: target, Summary: firstNonEmpty(act.Reason, "搜索关键词")}
				traces = append(traces, tr)
				if emit != nil {
					emit("trace", tr)
				}
				appendSnippet("搜索 "+target, out)

			case "read_file":
				rel := normalizeRelPath(act.Path)
				if rel == "" || (sd != "" && !inSubdir(rel, sd)) {
					continue
				}
				if !filesSeen[rel] && len(filesSeen) >= budget.MaxFiles {
					continue
				}
				startLn := max(1, act.StartLine)
				endLn := act.EndLine
				if endLn < startLn {
					endLn = startLn + 140
				}
				if endLn-startLn > 240 {
					endLn = startLn + 240
				}
				out, actualStart, actualEnd := execReadFileRange(rp.LocalDir, rel, startLn, endLn)
				if out == "" {
					continue
				}
				acted = true
				filesSeen[rel] = true
				target := fmt.Sprintf("%s:%d-%d", rel, actualStart, actualEnd)
				tr := ExploreTrace{Action: "read_file", Target: target, Summary: firstNonEmpty(act.Reason, "阅读源码片段")}
				traces = append(traces, tr)
				if emit != nil {
					emit("trace", tr)
				}
				appendSnippet("文件 "+target, out)

			case "go_symbol":
				if !hasGo {
					continue
				}
				name := strings.TrimSpace(act.Name)
				if name == "" {
					continue
				}
				out := execGoSymbolLookup(goRes, name)
				if out == "" {
					continue
				}
				acted = true
				tr := ExploreTrace{Action: "go_symbol", Target: name, Summary: firstNonEmpty(act.Reason, "查看 Go 符号与调用关系")}
				traces = append(traces, tr)
				if emit != nil {
					emit("trace", tr)
				}
				appendSnippet("Go 符号 "+name, out)
			}
		}
		if !acted {
			break
		}
	}

finished:
	explored := make([]string, 0, len(filesSeen))
	for f := range filesSeen {
		explored = append(explored, f)
	}
	sort.Strings(explored)
	return &ExploreResult{
		Context:       snippets.String(),
		Traces:        traces,
		ExploredFiles: explored,
	}, nil
}

func normalizeRelPath(p string) string {
	s := strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
	s = strings.TrimPrefix(path.Clean("/"+s), "/")
	if s == "." {
		return ""
	}
	return s
}

func firstNonEmpty(a, b string) string {
	if s := strings.TrimSpace(a); s != "" {
		return s
	}
	return b
}

func execListDir(repoDir, rel string) string {
	target := repoDir
	if rel != "" {
		full, _, err := resolveSafeRepoPath(repoDir, rel)
		if err != nil {
			return ""
		}
		target = full
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		return ""
	}
	var lines []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || (e.IsDir() && skipDir(name)) {
			continue
		}
		if e.IsDir() {
			lines = append(lines, name+"/")
		} else {
			lines = append(lines, name)
		}
		if len(lines) >= 80 {
			lines = append(lines, "... (truncated)")
			break
		}
	}
	return strings.Join(lines, "\n")
}

func execReadFileRange(repoDir, rel string, startLn, endLn int) (string, int, int) {
	full, _, err := resolveSafeRepoPath(repoDir, rel)
	if err != nil {
		return "", 0, 0
	}
	fi, err := os.Stat(full)
	if err != nil || fi.IsDir() || fi.Size() > maxSearchFile {
		return "", 0, 0
	}
	raw, err := os.ReadFile(full)
	if err != nil || bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return "", 0, 0
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	if len(lines) == 0 {
		return "", 0, 0
	}
	if startLn < 1 {
		startLn = 1
	}
	if startLn > len(lines) {
		startLn = max(1, len(lines)-40)
	}
	if endLn > len(lines) {
		endLn = len(lines)
	}
	return numbered(lines, startLn, endLn), startLn, endLn
}

func execScopedSearch(repoDir, query, prefix string, limit int) string {
	fold := strings.ToLower(query) == query
	files, _ := repoTree(repoDir)
	var hits []string
	for _, f := range files {
		if prefix != "" && !inSubdir(f.Path, prefix) {
			continue
		}
		if f.Size > maxSearchFile {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(repoDir, filepath.FromSlash(f.Path)))
		if err != nil || bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
			continue
		}
		inFile := 0
		for i, line := range strings.Split(string(raw), "\n") {
			hay := line
			if fold {
				hay = strings.ToLower(line)
			}
			if !strings.Contains(hay, query) {
				continue
			}
			hits = append(hits, fmt.Sprintf("%s:%d: %s", f.Path, i+1, truncateRunes(strings.TrimSpace(line), 140)))
			inFile++
			if inFile >= 4 || len(hits) >= limit {
				break
			}
		}
		if len(hits) >= limit {
			break
		}
	}
	if len(hits) == 0 {
		return "(无匹配结果)"
	}
	return strings.Join(hits, "\n")
}

func execGoSymbolLookup(res *AnalysisResult, name string) string {
	var sb strings.Builder
	var defs []SymbolDef
	for _, s := range res.Symbols {
		if s.Name == name || s.Full == name || strings.HasSuffix(s.Full, "."+name) {
			defs = append(defs, s)
			if len(defs) >= 6 {
				break
			}
		}
	}
	if len(defs) == 0 {
		return ""
	}
	sb.WriteString("定义：\n")
	for _, d := range defs {
		fmt.Fprintf(&sb, "- %s [%s] (%s:%d-%d)\n", d.Full, d.Kind, d.File, d.Line, d.End)
	}
	if callers := ExpandCallGraph(res, defs[0].Full, "up", 1); len(callers) > 0 {
		sb.WriteString("上游调用者：\n")
		for i, c := range callers {
			if i >= 6 {
				break
			}
			fmt.Fprintf(&sb, "- %s (%s:%d)\n", c.Caller, c.CallerFile, c.CallerLine)
		}
	}
	if callees := ExpandCallGraph(res, defs[0].Full, "down", 1); len(callees) > 0 {
		sb.WriteString("下游调用：\n")
		for i, c := range callees {
			if i >= 6 {
				break
			}
			fmt.Fprintf(&sb, "- %s (%s:%d)\n", c.Callee, c.CallerFile, c.CallerLine)
		}
	}
	return sb.String()
}

// sseWriter streams Server-Sent Events when the client requests text/event-stream.
type sseWriter struct {
	w       http.ResponseWriter
	flusher http.Flusher
}

func wantsSSE(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "text/event-stream") || r.URL.Query().Get("stream") == "1"
}

func newSSEWriter(w http.ResponseWriter) *sseWriter {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	f, _ := w.(http.Flusher)
	if f != nil {
		f.Flush()
	}
	return &sseWriter{w: w, flusher: f}
}

func (s *sseWriter) send(event string, payload any) {
	if s == nil {
		return
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", event, string(b))
	if s.flusher != nil {
		s.flusher.Flush()
	}
}
