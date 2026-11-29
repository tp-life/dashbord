package localsvc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"dashbord/internal/store"
)

// dockerProvider manages local containers via the docker or podman CLI.
type dockerProvider struct {
	r Runner
}

func newDockerProvider(r Runner) *dockerProvider { return &dockerProvider{r: r} }

func (p *dockerProvider) Kind() string { return store.LocalKindDocker }

func (p *dockerProvider) engines() []string {
	var out []string
	for _, e := range []string{"docker", "podman"} {
		if p.r.LookPath(e) {
			out = append(out, e)
		}
	}
	return out
}

func (p *dockerProvider) Available() bool { return len(p.engines()) > 0 }

func (p *dockerProvider) engine(svc *store.LocalService) string {
	if svc.Spec.Engine == "podman" || svc.Spec.Engine == "docker" {
		return svc.Spec.Engine
	}
	if eng := p.engines(); len(eng) > 0 {
		return eng[0]
	}
	return "docker"
}

// psRow tolerates both docker (strings) and podman (arrays / maps) JSON shapes.
type psRow struct {
	ID     string          `json:"ID"`
	Image  string          `json:"Image"`
	Names  json.RawMessage `json:"Names"`
	State  json.RawMessage `json:"State"`
	Status string          `json:"Status"`
	Ports  json.RawMessage `json:"Ports"`
	Labels json.RawMessage `json:"Labels"`
}

func rawString(m json.RawMessage) string {
	if len(m) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(m, &s) == nil {
		return s
	}
	var arr []string
	if json.Unmarshal(m, &arr) == nil {
		return strings.Join(arr, ",")
	}
	return ""
}

func rawLabels(m json.RawMessage) map[string]string {
	out := map[string]string{}
	if len(m) == 0 {
		return out
	}
	if json.Unmarshal(m, &out) == nil {
		return out
	}
	var s string
	if json.Unmarshal(m, &s) == nil {
		for _, kv := range strings.Split(s, ",") {
			if k, v, ok := strings.Cut(kv, "="); ok {
				out[k] = v
			}
		}
	}
	return out
}

func parseDockerPS(b []byte, engine string) []Candidate {
	var out []Candidate
	sc := bufio.NewScanner(strings.NewReader(string(b)))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var row psRow
		if json.Unmarshal([]byte(line), &row) != nil {
			continue
		}
		name := strings.TrimPrefix(strings.Split(rawString(row.Names), ",")[0], "/")
		if name == "" {
			continue
		}
		state := strings.ToLower(rawString(row.State))
		desc := row.Image
		if row.Status != "" {
			desc += " · " + row.Status
		}
		var cfg []string
		if f := rawLabels(row.Labels)["com.docker.compose.project.config_files"]; f != "" {
			cfg = strings.Split(f, ",")
		}
		out = append(out, Candidate{
			Kind:        store.LocalKindDocker,
			Ref:         name,
			Name:        name,
			Description: desc,
			State:       mapDockerState(state, 0),
			Engine:      engine,
			ConfigPaths: cfg,
		})
	}
	return out
}

func mapDockerState(state string, exitCode int) string {
	switch state {
	case "running":
		return StateRunning
	case "restarting":
		return StateStarting
	case "removing", "stopping":
		return StateStopping
	case "exited", "dead":
		if exitCode != 0 {
			return StateFailed
		}
		return StateStopped
	case "created", "paused", "configured", "stopped":
		return StateStopped
	}
	return StateUnknown
}

func (p *dockerProvider) Discover(ctx context.Context, q string) ([]Candidate, error) {
	var out []Candidate
	var firstErr error
	anyOK := false
	seen := map[string]bool{}
	for _, eng := range p.engines() {
		b, err := p.r.Run(ctx, Cmd{Name: eng, Args: []string{"ps", "-a", "--format", "{{json .}}"}})
		if err != nil {
			if firstErr == nil {
				firstErr = friendlyDockerErr(eng, err)
			}
			continue
		}
		anyOK = true
		for _, c := range parseDockerPS(b, eng) {
			// docker and podman may share a socket (podman-docker); keep the first engine's entry.
			if seen[c.Ref] || !matchQuery(q, c.Ref, c.Description) {
				continue
			}
			seen[c.Ref] = true
			out = append(out, c)
		}
	}
	if !anyOK && firstErr != nil {
		return nil, firstErr
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Ref < out[j].Ref })
	return out, nil
}

func friendlyDockerErr(engine string, err error) error {
	if strings.Contains(strings.ToLower(err.Error()), "permission denied") {
		return fmt.Errorf("无权访问 %s：请把当前用户加入 docker 组（sudo usermod -aG docker $USER）后重新登录: %w", engine, err)
	}
	return err
}

type dockerState struct {
	Status     string `json:"Status"`
	Running    bool   `json:"Running"`
	Pid        int    `json:"Pid"`
	ExitCode   int    `json:"ExitCode"`
	StartedAt  string `json:"StartedAt"`
	FinishedAt string `json:"FinishedAt"`
	Error      string `json:"Error"`
	Health     *struct {
		Status string `json:"Status"`
	} `json:"Health"`
}

func (p *dockerProvider) Status(ctx context.Context, svc *store.LocalService) (*Status, error) {
	eng := p.engine(svc)
	b, err := p.r.Run(ctx, Cmd{Name: eng, Args: []string{"inspect", "--type", "container", "--format", "{{json .State}}", svc.Ref}})
	if err != nil {
		low := strings.ToLower(err.Error())
		if strings.Contains(low, "no such") || strings.Contains(low, "not found") {
			return &Status{State: StateNotFound, Error: "容器不存在"}, nil
		}
		return nil, friendlyDockerErr(eng, err)
	}
	var ds dockerState
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(b))), &ds); err != nil {
		return nil, fmt.Errorf("解析 %s inspect 输出失败: %w", eng, err)
	}
	return dockerStateToStatus(ds), nil
}

func dockerStateToStatus(ds dockerState) *Status {
	st := &Status{State: mapDockerState(strings.ToLower(ds.Status), ds.ExitCode), SubState: ds.Status, MainPID: ds.Pid, Error: ds.Error}
	if ds.Health != nil && ds.Health.Status != "" {
		st.SubState += " (" + ds.Health.Status + ")"
	}
	if st.State == StateRunning {
		if t, err := time.Parse(time.RFC3339Nano, ds.StartedAt); err == nil {
			st.Since = t
		}
	} else if ds.ExitCode != 0 {
		code := ds.ExitCode
		st.ExitCode = &code
	}
	if ds.Pid > 0 {
		st.PIDs = []int{ds.Pid}
	}
	return st
}

func (p *dockerProvider) Control(ctx context.Context, svc *store.LocalService, action string) error {
	eng := p.engine(svc)
	var args []string
	switch action {
	case "start", "stop", "restart":
		args = []string{action, svc.Ref}
	case "enable":
		args = []string{"update", "--restart", "unless-stopped", svc.Ref}
	case "disable":
		args = []string{"update", "--restart", "no", svc.Ref}
	default:
		return ErrUnsupported
	}
	_, err := p.r.Run(ctx, Cmd{Name: eng, Args: args})
	return friendlyDockerErrOrNil(eng, err)
}

func friendlyDockerErrOrNil(eng string, err error) error {
	if err == nil {
		return nil
	}
	return friendlyDockerErr(eng, err)
}

func (p *dockerProvider) Logs(ctx context.Context, svc *store.LocalService, follow bool, n int) (io.ReadCloser, error) {
	args := []string{"logs", "--tail", itoa(n), "--timestamps"}
	if follow {
		args = append(args, "-f")
	}
	args = append(args, svc.Ref)
	return p.r.Stream(ctx, Cmd{Name: p.engine(svc), Args: args})
}

func (p *dockerProvider) ConfigFiles(ctx context.Context, svc *store.LocalService) ([]string, error) {
	b, err := p.r.Run(ctx, Cmd{Name: p.engine(svc), Args: []string{"inspect", "--type", "container", "--format", "{{json .Config.Labels}}", svc.Ref}})
	if err != nil {
		return nil, nil // container gone: no auto-detected files, user-registered paths still work
	}
	labels := rawLabels(json.RawMessage(strings.TrimSpace(string(b))))
	var out []string
	if f := labels["com.docker.compose.project.config_files"]; f != "" {
		out = append(out, strings.Split(f, ",")...)
	}
	return uniqueStrings(out), nil
}

// DetectConfig lists single files bind-mounted into the container: almost always configuration.
func (p *dockerProvider) DetectConfig(ctx context.Context, svc *store.LocalService) []detectedConfig {
	b, err := p.r.Run(ctx, Cmd{Name: p.engine(svc), Args: []string{"inspect", "--type", "container", "--format", "{{json .Mounts}}", svc.Ref}})
	if err != nil {
		return nil
	}
	return parseDockerMounts(b)
}

func parseDockerMounts(b []byte) []detectedConfig {
	var mounts []struct {
		Type        string `json:"Type"`
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(string(b))), &mounts) != nil {
		return nil
	}
	var out []detectedConfig
	for _, mt := range mounts {
		if mt.Type != "bind" || !filepath.IsAbs(mt.Source) || strings.HasSuffix(mt.Source, ".sock") {
			continue
		}
		if isRegularFile(mt.Source) {
			out = append(out, detectedConfig{Path: mt.Source, Via: ViaMount, Reason: "挂载到容器内 " + mt.Destination})
		}
	}
	return out
}

// Inspect returns the full `docker inspect` document (read only).
func (p *dockerProvider) Inspect(ctx context.Context, svc *store.LocalService) (any, error) {
	b, err := p.r.Run(ctx, Cmd{Name: p.engine(svc), Args: []string{"inspect", "--type", "container", svc.Ref}})
	if err != nil {
		return nil, err
	}
	var docs []map[string]any
	if err := json.Unmarshal(b, &docs); err != nil {
		return nil, err
	}
	if len(docs) == 0 {
		return nil, errors.New("容器不存在")
	}
	return docs[0], nil
}
