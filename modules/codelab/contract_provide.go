package codelab

import (
	"context"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"

	"dashbord/modules/codelab/contract"
	projectscontract "dashbord/modules/projects/contract"
)

// provideContracts publishes codelab.activity.v1 (completed route steps for practice's streak).
func (m *Module) provideContracts(b *broker.Broker) {
	_ = contract.ActivityV1.Provide(b, m.ID(), m.Manifest().MustCapability(contract.ActivityV1.ID),
		func(_ context.Context, _ broker.Caller, _ contract.ActivityReq) (contract.Activity, error) {
		steps, err := m.Store.ListCodelabProgress("")
		if err != nil {
			return contract.Activity{}, err
		}
		out := contract.Activity{DoneAt: make([]int64, len(steps))}
		for i, p := range steps {
			out.DoneAt[i] = p.DoneAt
		}
		return out, nil
	})
}

// localProjects lists projects with their local checkout (projects.local_refs.v1; id narrows it
// to one). Empty when projects is unavailable.
func (m *Module) localProjects(id string) []ProjectRef {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	res, err := projectscontract.LocalRefsV1.Invoke(ctx, m.Broker, m.ID(), projectscontract.LocalRefsReq{ID: strings.TrimSpace(id)})
	if err != nil {
		return nil
	}
	out := make([]ProjectRef, len(res.Projects))
	for i, p := range res.Projects {
		out[i] = ProjectRef{ID: p.ID, Name: p.Name, LocalDir: p.LocalDir}
	}
	return out
}
