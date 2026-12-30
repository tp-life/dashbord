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
			drift, replace := false, false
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
			preview, err := st.projectReport(ctx, p.ID, req)
			if err != nil || preview.CIRevision == "" || calls != 0 {
				t.Fatal("离线预览不应访问平台", err)
			}
			query := reportCIQuery{Range: req, Version: preview.CIRevision}
			bad := query
			bad.Range.Zone = "UTC"
			if _, err = m.readReportCI(ctx, p.ID, bad); err == nil || calls != 0 {
				t.Fatal("更换范围后仍然使用旧预览")
			}
			sample, err := m.readReportCI(ctx, p.ID, query)
			if err != nil || len(sample.Runs) != 1 || sample.Runs[0].ID != "42" || sample.Runs[0].Status != "成功" {
				t.Fatal("期间或版本证据错误", err)
			}
			query.Run, query.Revision = sample.Runs[0].ID, sample.Runs[0].Revision
			files, err := m.readReportCI(ctx, p.ID, query)
			if err != nil || len(files.Artifacts) != 1 || files.Hidden != 1 || files.Artifacts[0].Name != "demo.zip" {
				t.Fatal("未正确筛选产物", err)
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
			if _, err = m.readReportCI(ctx, p.ID, query); err == nil {
				t.Fatal("同名仓库替换后仍展示旧产物")
			}
			replace, repo, drift = false, 72, true
			if _, err = m.readReportCI(ctx, p.ID, query); err == nil {
				t.Fatal("读取中发生重跑仍展示旧产物")
			}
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
