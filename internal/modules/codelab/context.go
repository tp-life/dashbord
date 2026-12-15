package codelab

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path"
	"sort"
	"strings"

	"dashbord/internal/store"
)

func decodeJSON(r *http.Request, v any) error { return json.NewDecoder(r.Body).Decode(v) }

func truncateRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

// extractJSONArray decodes the JSON array in an AI reply item by item, skipping malformed items.
func extractJSONArray[T any](text string) []T {
	i, j := strings.Index(text, "["), strings.LastIndex(text, "]")
	if i < 0 || j <= i {
		return nil
	}
	var raws []json.RawMessage
	if json.Unmarshal([]byte(text[i:j+1]), &raws) != nil {
		return nil
	}
	var out []T
	for _, raw := range raws {
		var v T
		if json.Unmarshal(raw, &v) == nil {
			out = append(out, v)
		}
	}
	return out
}

// BuildFileContext describes a whole file for the AI within limit characters: its main types and
// functions, biggest first, shown in file order. Files without symbols are cut from the top.
func BuildFileContext(res *AnalysisResult, repoDir, file string, limit int) string {
	full, _, err := resolveSafeRepoPath(repoDir, file)
	if err != nil {
		return ""
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	var syms []SymbolDef
	if res != nil {
		for _, s := range res.Symbols {
			if s.File == file && s.Line >= 1 && s.End <= len(lines) {
				syms = append(syms, s)
			}
		}
	}
	if len(syms) == 0 {
		return truncateRunes(numbered(lines, 1, len(lines)), limit)
	}
	sort.SliceStable(syms, func(i, j int) bool { return syms[i].End-syms[i].Line > syms[j].End-syms[j].Line })
	var picked []SymbolDef
	used := 0
	for _, s := range syms {
		size := len([]rune(numbered(lines, s.Line, s.End)))
		if used+size > limit {
			if len(picked) == 0 { // one huge function: its beginning still beats nothing
				return truncateRunes(numbered(lines, s.Line, s.End), limit)
			}
			continue
		}
		used += size
		picked = append(picked, s)
	}
	sort.Slice(picked, func(i, j int) bool { return picked[i].Line < picked[j].Line })
	var sb strings.Builder
	for _, s := range picked {
		fmt.Fprintf(&sb, "// %s (%s:%d-%d)\n%s\n", s.Full, s.File, s.Line, s.End, numbered(lines, s.Line, s.End))
	}
	return sb.String()
}

func numbered(lines []string, from, to int) string {
	var sb strings.Builder
	for ln := from; ln <= to && ln <= len(lines); ln++ {
		fmt.Fprintf(&sb, "%4d | %s\n", ln, lines[ln-1])
	}
	return sb.String()
}

// validRouteSteps keeps the steps of an AI route that point at real files, and takes line numbers
// from the analysis instead of the model.
func validRouteSteps(steps []store.CodelabRouteStep, res *AnalysisResult) []store.CodelabRouteStep {
	loc := map[string]int{}
	byBase := map[string][]string{}
	for _, f := range res.Files {
		loc[f.Path] = f.LOC
		byBase[path.Base(f.Path)] = append(byBase[path.Base(f.Path)], f.Path)
	}
	find := func(symbol, file string) (SymbolDef, int) {
		name := strings.Trim(strings.ReplaceAll(strings.TrimSuffix(symbol, "()"), "*", ""), "() ")
		name = strings.NewReplacer("(", "", ")", "").Replace(name)
		if name == "" {
			return SymbolDef{}, 0
		}
		short := name[strings.LastIndex(name, ".")+1:]
		var exact, loose []SymbolDef
		for _, s := range res.Symbols {
			if file != "" && s.File != file {
				continue
			}
			if s.Full == name || s.Name == name || strings.HasSuffix(s.Full, "."+name) {
				exact = append(exact, s)
			} else if s.Name == short {
				loose = append(loose, s)
			}
		}
		if len(exact) == 0 {
			exact = loose
		}
		if len(exact) == 0 {
			return SymbolDef{}, 0
		}
		return exact[0], len(exact)
	}

	out := []store.CodelabRouteStep{}
	for _, st := range steps {
		st.File = strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(strings.TrimSpace(st.File), "\\", "/")), "/")
		st.Symbol, st.Question = strings.TrimSpace(st.Symbol), strings.TrimSpace(st.Question)
		if _, ok := loc[st.File]; !ok {
			if same := byBase[path.Base(st.File)]; len(same) == 1 {
				st.File = same[0]
			} else if def, n := find(st.Symbol, ""); n == 1 {
				st.File = def.File
			} else {
				continue
			}
		}
		if def, n := find(st.Symbol, st.File); n > 0 {
			st.Line = def.Line
		} else {
			st.Symbol = ""
			if st.Line < 1 || st.Line > loc[st.File] {
				st.Line = 0
			}
		}
		if st.EstMin < 1 || st.EstMin > 120 {
			st.EstMin = 10
		}
		out = append(out, st)
	}
	return out
}
