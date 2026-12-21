package broker

import (
	"context"
	"errors"

	"dashbord/internal/module"
	"dashbord/internal/store"
	modschedule "github.com/tp-life/dashbord/modules/schedule"
)

// MarketSnapshotRequest queries a live quote + sparkline snapshot via `market.note_snapshot.v1`.
type MarketSnapshotRequest struct {
	Ref    string `json:"ref"`
	Period string `json:"period,omitempty"`
}

// MarketSnapshotDTO is the transport-neutral market snapshot returned by `market.note_snapshot.v1`.
type MarketSnapshotDTO struct {
	Ref       string    `json:"ref"`
	Name      string    `json:"name"`
	Code      string    `json:"code"`
	Exchange  string    `json:"exchange"`
	Period    string    `json:"period"`
	Price     string    `json:"price"`
	Change    string    `json:"change"`
	ChangePct float64   `json:"change_pct"`
	Time      string    `json:"time"`
	Series    []float64 `json:"series,omitempty"`
	Base      float64   `json:"base"`
	UpGreen   bool      `json:"up_green"`
}

// MarketSnapshotAdapter routes `notes` -> `market` embedded quote renders through CapabilityBroker
// (`market.note_snapshot.v1`) so disabling `market` degrades cleanly via Gate 1.
type MarketSnapshotAdapter struct {
	Broker   *Broker
	CallerID string
}

func (b *Broker) MarketSnapshotFor(callerID string) *MarketSnapshotAdapter {
	b.DeclareConsumer(callerID, "market.note_snapshot.v1")
	return &MarketSnapshotAdapter{Broker: b, CallerID: callerID}
}

func (a *MarketSnapshotAdapter) Snapshot(ctx context.Context, ref, period string) (MarketSnapshotDTO, error) {
	if a == nil || a.Broker == nil {
		return MarketSnapshotDTO{}, module.ErrModuleDisabled
	}
	res, err := a.Broker.CallLocal(ctx, builtinCaller(a.CallerID), "market.note_snapshot.v1", MarketSnapshotRequest{
		Ref:    ref,
		Period: period,
	})
	if err != nil {
		return MarketSnapshotDTO{}, err
	}
	snap, ok := res.(MarketSnapshotDTO)
	if !ok {
		return MarketSnapshotDTO{}, errors.New("unexpected market.note_snapshot.v1 response")
	}
	return snap, nil
}

// TodoCreateLocalArg is the typed local payload for `schedule.create_todo.v1`.
type TodoCreateLocalArg = modschedule.TodoCreateLocalArg

// TodoSinkAdapter routes cross-module todo creation (`hot` -> `schedule`) through `schedule.create_todo.v1`.
type TodoSinkAdapter struct {
	Broker   *Broker
	CallerID string
}

func (b *Broker) TodoSinkFor(callerID string) *TodoSinkAdapter {
	b.DeclareConsumer(callerID, "schedule.create_todo.v1")
	return &TodoSinkAdapter{Broker: b, CallerID: callerID}
}

func (a *TodoSinkAdapter) CreateTodo(title, desc string) (*store.ScheduleTodo, error) {
	if a == nil || a.Broker == nil {
		return nil, module.ErrModuleDisabled
	}
	res, err := a.Broker.CallLocal(context.Background(), builtinCaller(a.CallerID), "schedule.create_todo.v1", modschedule.TodoCreateLocalArg{
		Todo: modschedule.ScheduleTodo{
			Title:         title,
			Description:   desc,
			AllDay:        true,
			RemindMinutes: modschedule.NoReminder,
			Repeat:        modschedule.RepeatNone,
		},
	})
	if err != nil {
		return nil, err
	}
	if t, ok := res.(*modschedule.ScheduleTodo); ok && t != nil {
		return &store.ScheduleTodo{
			ID:            t.ID,
			ListID:        t.ListID,
			Title:         t.Title,
			Description:   t.Description,
			Done:          t.Done,
			DoneAt:        t.DoneAt,
			Priority:      t.Priority,
			Tags:          t.Tags,
			DueAt:         t.DueAt,
			AllDay:        t.AllDay,
			RemindMinutes: t.RemindMinutes,
			Repeat:        t.Repeat,
			RepeatUntil:   t.RepeatUntil,
			NoteID:        t.NoteID,
			ProjectID:     t.ProjectID,
			GoalID:        t.GoalID,
			SortOrder:     t.SortOrder,
			CreatedAt:     t.CreatedAt,
			UpdatedAt:     t.UpdatedAt,
		}, nil
	}
	t, _ := res.(*store.ScheduleTodo)
	return t, nil
}

// ProjectTaskSinkAdapter routes cross-module project task creation (`schedule` -> `projects`)
// through `projects.create_task.v1` with Gate 1 module-switch enforcement.
type ProjectTaskSinkAdapter struct {
	Broker   *Broker
	CallerID string
}

func (b *Broker) ProjectTaskSinkFor(callerID string) *ProjectTaskSinkAdapter {
	b.DeclareConsumer(callerID, "projects.create_task.v1")
	return &ProjectTaskSinkAdapter{Broker: b, CallerID: callerID}
}

func (a *ProjectTaskSinkAdapter) CreateProjectTask(in store.Task) (*store.Task, error) {
	if a == nil || a.Broker == nil {
		return nil, module.ErrModuleDisabled
	}
	res, err := a.Broker.CallLocal(context.Background(), builtinCaller(a.CallerID), "projects.create_task.v1", in)
	if err != nil {
		return nil, err
	}
	t, _ := res.(*store.Task)
	return t, nil
}

// DetectProjectLocalArg inspects a local directory or single file via `deploy.detect_project.v1`.
type DetectProjectLocalArg struct {
	Path    string
	DirOnly bool
}

// DetectProjectResult is the transport-neutral deployment metadata returned by `deploy.detect_project.v1`.
type DetectProjectResult struct {
	Name                string                  `json:"name"`
	Slug                string                  `json:"slug"`
	ServiceType         string                  `json:"service_type"`
	Framework           string                  `json:"framework"`
	BuildCommand        string                  `json:"build_command"`
	ArtifactMappings    []store.ArtifactMapping `json:"artifact_mappings"`
	DefaultExecStart    string                  `json:"default_exec_start"`
	PostExtractCmd      string                  `json:"post_extract_cmd"`
	DefaultRemoteDir    string                  `json:"default_remote_dir"`
	DefaultDockerConfig store.DockerConfig      `json:"default_docker_config"`
}

// DetectProjectAdapter decouples `projects` from `deploy` via `deploy.detect_project.v1` (`compiled_only`).
type DetectProjectAdapter struct {
	Broker   *Broker
	CallerID string
}

func (b *Broker) DetectProjectFor(callerID string) *DetectProjectAdapter {
	b.DeclareConsumer(callerID, "deploy.detect_project.v1")
	return &DetectProjectAdapter{Broker: b, CallerID: callerID}
}

func (a *DetectProjectAdapter) DetectDir(dir string) (string, string) {
	if a == nil || a.Broker == nil {
		return "", ""
	}
	res, err := a.Broker.CallLocal(context.Background(), builtinCaller(a.CallerID), "deploy.detect_project.v1", DetectProjectLocalArg{
		Path:    dir,
		DirOnly: true,
	})
	if err != nil {
		return "", ""
	}
	d, ok := res.(DetectProjectResult)
	if !ok {
		return "", ""
	}
	return d.ServiceType, d.BuildCommand
}

func (a *DetectProjectAdapter) DetectPath(path string) (DetectProjectResult, error) {
	if a == nil || a.Broker == nil {
		return DetectProjectResult{}, module.ErrModuleDisabled
	}
	res, err := a.Broker.CallLocal(context.Background(), builtinCaller(a.CallerID), "deploy.detect_project.v1", DetectProjectLocalArg{
		Path: path,
	})
	if err != nil {
		return DetectProjectResult{}, err
	}
	d, ok := res.(DetectProjectResult)
	if !ok {
		return DetectProjectResult{}, errors.New("unexpected deploy.detect_project.v1 response")
	}
	return d, nil
}
