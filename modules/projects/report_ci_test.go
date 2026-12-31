// 项目复盘的 CI 用例只使用临时项目和模拟平台。任何非只读请求、跨日期采纳或展示原始平台响应都应失败。
package projects

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"dashbord/modules/projects/domain/release"
	"dashbord/modules/projects/domain/report"
)

// TestReportCISelection 接收 t（*testing.T），无返回值。报告生成主动联网、身份变化后继续下发清单、越界或采样污染正文时终止。
func TestReportCISelection(t *testing.T) {
	for _, provider := range []string{GitProviderGitHub, GitProviderGitLab} {
		// 接收独立子用例 t（*testing.T），无返回值。不同平台独占自己的项目、账号、请求计数和故障注入。
		t.Run(provider, func(t *testing.T) {
			ctx := t.Context()
			st, p := collabFixture(t, "", "https://git.example.org")
			if _, err := st.UpdateGitAccount(p.GitAccountID, GitAccountInput{Name: "报告", Provider: provider, BaseURL: "https://git.example.org", Token: "fixture-private"}); err != nil {
				t.Fatal(err)
			}
			sha := strings.Repeat("a", 40)
			plan := release.Plan{ProjectID: p.ID, Version: "v1.0.0", SHA: sha, Target: releaseDigest("projects.release.target.v1", p.ID, p.RepoRemote)}
			if _, err := insertReleasePlan(st.db, plan, false); err != nil {
				t.Fatal(err)
			}
			m := NewWithStore(st)
			at := time.Date(2026, 12, 29, 16, 0, 0, 0, time.UTC)
			calls, repo := 0, 72
			drift, replace, revoke := false, false, false
			owner := "reader-A"
			// 接收请求（*http.Request），返回当前模拟工作台身份。只在同一请求链中串行切换，无错误。
			m.DraftOwner = func(*http.Request) string { return owner }
			// run 接收编号、提交与更新时间，返回平台原始运行字段，无错误。两平台共用同一事实时间，刻意附加不得展示的标题。
			run := func(id int, commit string, stamp time.Time) map[string]any {
				row := map[string]any{"id": id, "updated_at": stamp, "name": "禁止带出的标题"}
				if provider == GitProviderGitLab {
					row["sha"], row["status"], row["ref"] = commit, "success", "main"
				} else {
					row["head_sha"], row["status"], row["conclusion"], row["run_attempt"] = commit, "completed", "success", 2
				}
				return row
			}
			// 接收 req（模拟 HTTP 请求），仅返回同一仓库的运行与清单。模拟产物读取期间的重跑和仓库替换，不访问真实平台。
			m.testTransport = rtFunc(func(req *http.Request) (*http.Response, error) {
				calls++
				if revoke {
					owner = "reader-B"
				}
				if req.Method != http.MethodGet || req.URL.Host != "git.example.org" {
					t.Fatal("越界请求", req.Method, req.URL.Host)
				}
				path := req.URL.Path
				switch {
				case strings.HasSuffix(path, "/team/demo"):
					return jsonResp(200, map[string]int{"id": repo}), nil
				case strings.HasSuffix(path, "/pipelines") || strings.HasSuffix(path, "/actions/runs"):
					rows := []any{run(42, sha, at), run(43, sha, at.AddDate(0, 0, 1)), run(44, strings.Repeat("c", 40), at)}
					if provider == GitProviderGitLab {
						if req.URL.Query().Get("sha") != sha {
							t.Fatal("缺少目标提交")
						}
						return jsonResp(200, rows), nil
					}
					if req.URL.Query().Get("head_sha") != sha {
						t.Fatal("缺少目标提交")
					}
					return jsonResp(200, map[string]any{"workflow_runs": rows, "total_count": 40}), nil
				case strings.HasSuffix(path, "/42"):
					return jsonResp(200, run(42, sha, at)), nil
				case strings.HasSuffix(path, "/42/jobs"), strings.HasSuffix(path, "/42/artifacts"):
					if drift {
						at = at.Add(time.Minute)
					}
					if replace {
						repo++
					}
					if provider == GitProviderGitLab {
						return jsonResp(200, []any{
							map[string]any{"id": 17, "name": "私有作业", "artifacts_file": map[string]any{"filename": "demo.zip", "size": 32}},
							map[string]any{"id": 18, "artifacts_file": map[string]any{"filename": "TOKEN=fixture-private", "size": 55}},
						}), nil
					}
					return jsonResp(200, map[string]any{"total_count": 2, "artifacts": []any{
						map[string]any{"name": "demo.zip", "size_in_bytes": 32, "archive_download_url": "https://secret.invalid/signed"},
						map[string]any{"name": "TOKEN=fixture-private", "size_in_bytes": 55},
					}}), nil
				}
				t.Fatal("未预期的请求", path)
				return nil, nil
			})
			req := reportRequest{Kind: "release", Plan: plan.ID(), Day: "2026-12-30", End: "2026-12-30", Zone: "Asia/Shanghai"}
			preview := readReportPreview(t, m, p.ID, req)
			if preview.CIRevision == "" || calls != 0 {
				t.Fatal("离线预览不应访问平台")
			}
			// read 接收 q（reportCIQuery，运行选择）与 want（int，HTTP 状态码），返回仅本窗口能读取的事实。
			// 失败时响应不得夹带运行和产物，避免只校验状态码掩盖误交付。
			read := func(q reportCIQuery, want int) reportCIResult {
				t.Helper()
				w := aiPost(t, m, p.ID+"/reports/ci", q)
				var result reportCIResult
				if w.Code != want || json.Unmarshal(w.Body.Bytes(), &result) != nil ||
					want != 200 && (strings.Contains(w.Body.String(), sha) || strings.Contains(w.Body.String(), "demo.zip")) {
					t.Fatal(w.Code, w.Body.String())
				}
				return result
			}
			query := reportCIQuery{Range: req, Version: preview.CIRevision}
			// 同一 JSON 内重复声明期间字段时不能让最后一个值决定是否访问平台。
			if w := aiPost(t, m, p.ID+"/reports/ci", json.RawMessage(`{"range":{"zone":"UTC","Zone":"Asia/Shanghai"}}`)); w.Code != 400 {
				t.Fatal("未拒绝歧义期间", w.Code)
			}
			bad := query
			bad.Range.Zone = "UTC"
			read(bad, 409)
			owner = "reader-B"
			read(query, 409)
			owner = "reader-A"
			st.restoreEpoch.Add(2)
			read(query, 409)
			query.Version = readReportPreview(t, m, p.ID, req).CIRevision
			m.reviews.setEnabled(false)
			m.reviews.setEnabled(true)
			read(query, 409)
			if calls != 0 {
				t.Fatal("窗口失效后仍访问了平台", calls)
			}
			query.Version = readReportPreview(t, m, p.ID, req).CIRevision
			sample := read(query, 200)
			if len(sample.Runs) != 1 || sample.Runs[0].ID != "42" || sample.Runs[0].Status != "成功" {
				t.Fatal("期间或版本证据错误")
			}
			query.Run, query.Revision = sample.Runs[0].ID, sample.Runs[0].Revision
			// 身份在第一次仓库查询中变化，禁止用旧账号继续读运行或产物。已送出的首个 GET 无法追回。
			before := calls
			revoke = true
			read(query, 409)
			if calls != before+1 {
				t.Fatal("撤权后仍派发后续请求", calls-before)
			}
			revoke, owner = false, "reader-A"
			files := read(query, 200)
			if len(files.Artifacts) != 1 || files.Hidden != 1 || files.Artifacts[0].Name != "demo.zip" {
				t.Fatal("未正确筛选产物")
			}
			raw, err := json.Marshal([]reportCIResult{sample, files})
			if err != nil {
				t.Fatal(err)
			}
			for _, hidden := range []string{"fixture-private", "私有作业", "禁止带出的标题", "secret.invalid"} {
				if strings.Contains(string(raw), hidden) {
					t.Fatal("回传了原始平台信息")
				}
			}
			replace = true
			read(query, 409)
			replace, repo, drift = false, 72, true
			read(query, 409)
			current, err := st.projectReport(ctx, p.ID, req)
			if err != nil || current.Body != preview.Body || strings.Contains(current.Body, "demo.zip") {
				t.Fatal("核对区改变便携正文", err)
			}
		})
	}
}

// TestReportArtifactMetadata 接收 t（*testing.T），无返回值。平台摘要格式异常、名称有敏感内容或过期边界误判时失败。
func TestReportArtifactMetadata(t *testing.T) {
	now := time.Now().UTC()
	digest := "sha256:" + strings.Repeat("a", 64)
	fact, ok := report.ArtifactFact("release.zip", 50, digest, false, &now, now)
	if !ok || fact.Digest != digest || !fact.Expired {
		t.Fatal("未识别摘要或过期边界")
	}
	if f, ok := report.ArtifactFact("release.zip", 50, "signed-url", false, nil, now); !ok || f.Digest != "" || f.Expired {
		t.Fatal("未知摘要或过期时间被误用")
	}
	for _, name := range []string{"../other", "x\nlink", "TOKEN=private-value", "[download](target)", "/tmp/files"} {
		if _, ok := report.ArtifactFact(name, 1, "", false, nil, now); ok {
			t.Fatal("展示了不安全的文件名")
		}
	}
}
