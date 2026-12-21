package codelab

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/tp-life/dashbord/pkg/workbench/broker"
	"github.com/tp-life/dashbord/pkg/workbench/module"
)

// RegisterCapabilities publishes codelab's source-reading repository & route progress capability
// (`codelab.repos.v1`) onto CapabilityBroker, redacting host filesystem paths for external callers.
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}

	_ = b.Provide(
		"codelab",
		module.CapabilitySpec{
			ID:              "codelab.repos.v1",
			Title:           "查询源码导读仓库与路线进度",
			Description:     "读取正在研读的开源仓库列表、导读路线数量及步骤完成进度（外部插件调用自动隐藏本机绝对路径）",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "读取源码导读仓库与阅读进度摘要",
		},
		func(_ context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
			var req struct {
				Query string `json:"query,omitempty"`
			}
			if len(raw) > 0 {
				_ = json.Unmarshal(raw, &req)
			}
			q := strings.ToLower(strings.TrimSpace(req.Query))
			repos, err := m.Store.ListCodelabRepos()
			if err != nil {
				return nil, err
			}
			routes, _ := m.Store.ListCodelabRoutes("")
			progs, _ := m.Store.ListCodelabProgress("")
			reads, _ := m.Store.ListCodelabFilesRead("", "")

			routeSteps := map[string]int{}
			repoRoutes := map[string][]string{}
			for _, rt := range routes {
				routeSteps[rt.ID] = len(rt.Steps)
				repoRoutes[rt.RepoID] = append(repoRoutes[rt.RepoID], rt.ID)
			}
			progCount := map[string]int{}
			for _, p := range progs {
				progCount[p.RouteID]++
			}
			type version struct{ repo, commit string }
			readCount := map[version]int{}
			for _, rd := range reads {
				readCount[version{rd.RepoID, rd.Commit}]++
			}

			type repoSummary struct {
				CodelabRepo
				RoutesCount int `json:"routes_count"`
				StepsTotal  int `json:"steps_total"`
				StepsDone   int `json:"steps_done"`
				FilesRead   int `json:"files_read"`
			}
			out := make([]repoSummary, 0, len(repos))
			for _, rp := range repos {
				if q != "" &&
					!strings.Contains(strings.ToLower(rp.DisplayName), q) &&
					!strings.Contains(strings.ToLower(rp.RemoteURL), q) {
					continue
				}
				rp.Cloned = dirExists(rp.LocalDir)
				if !caller.Internal {
					rp.LocalDir = ""
				}
				tot, done := 0, 0
				for _, rid := range repoRoutes[rp.ID] {
					tot += routeSteps[rid]
					done += progCount[rid]
				}
				out = append(out, repoSummary{
					CodelabRepo: rp,
					RoutesCount: len(repoRoutes[rp.ID]),
					StepsTotal:  tot,
					StepsDone:   done,
					FilesRead:   readCount[version{rp.ID, rp.Commit}],
				})
			}
			return map[string]any{"repos": out}, nil
		},
	)
}
