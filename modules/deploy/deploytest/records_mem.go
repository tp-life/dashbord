package deploytest

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"dashbord/modules/hostkit/model"
)

// The project and frp halves of records.Records are owned by the projects and frp modules. The
// flagship's host store composes the real ones; deploy's tests use these in-memory records, which
// apply the same creation defaults (deploy cannot import sibling modules).

// memProjects holds 项目 records.
type memProjects struct {
	items map[string]model.Project
}

var nonSlugChars = regexp.MustCompile(`[^a-z0-9]+`)

func memSlug(slug, name string) string {
	s := strings.TrimSpace(slug)
	if s == "" {
		s = strings.TrimSpace(name)
	}
	s = strings.Trim(nonSlugChars.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if s == "" {
		s = fmt.Sprintf("app-%d", time.Now().Unix())
	}
	return s
}

// clone round-trips through JSON so callers never share slices with the stored record.
func clone[T any](v T) T {
	raw, _ := json.Marshal(v)
	var out T
	_ = json.Unmarshal(raw, &out)
	return out
}

func (r *Records) CreateProject(p model.Project) (*model.Project, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now().UTC()
	p.ID = uuid.NewString()
	p.Name = strings.TrimSpace(p.Name)
	p.Slug = memSlug(p.Slug, p.Name)
	if p.ServiceType == "" {
		p.ServiceType = "binary"
	}
	if p.DefaultRemoteDir == "" {
		p.DefaultRemoteDir = "/opt/dashbord/apps/" + p.Slug
	}
	if p.KeepReleases <= 0 {
		p.KeepReleases = 5
	}
	if p.IgnorePatterns == nil {
		p.IgnorePatterns = []string{".git", "node_modules", ".venv", "__pycache__", ".DS_Store"}
	}
	if p.Kind != model.ProjectKindCode {
		p.Kind = model.ProjectKindDeploy
	}
	normalizeProject(&p)
	p.CreatedAt, p.UpdatedAt = now, now
	r.projects.items[p.ID] = clone(p)
	out := clone(p)
	return &out, nil
}

func (r *Records) UpdateProject(id string, p model.Project) (*model.Project, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	old, ok := r.projects.items[id]
	if !ok {
		return nil, sql.ErrNoRows
	}
	p.ID, p.Kind, p.CreatedAt, p.UpdatedAt = id, old.Kind, old.CreatedAt, time.Now().UTC()
	p.Name = strings.TrimSpace(p.Name)
	p.Slug = memSlug(p.Slug, p.Name)
	if p.KeepReleases <= 0 {
		p.KeepReleases = 5
	}
	if p.IgnorePatterns == nil {
		p.IgnorePatterns = []string{}
	}
	normalizeProject(&p)
	r.projects.items[id] = clone(p)
	out := clone(p)
	return &out, nil
}

func normalizeProject(p *model.Project) {
	if p.ArtifactMappings == nil {
		p.ArtifactMappings = []model.ArtifactMapping{}
	}
	p.SharedPaths = model.NormalizeSharedPaths(p.SharedPaths)
	if p.DefaultEnvVars == nil {
		p.DefaultEnvVars = []model.EnvVar{}
	}
	dc := &p.DefaultDockerConfig
	if dc.DeployMode == "" {
		dc.DeployMode = "dockerfile"
	}
	if dc.RestartPolicy == "" {
		dc.RestartPolicy = "unless-stopped"
	}
	if dc.Ports == nil {
		dc.Ports = []string{}
	}
	if dc.Volumes == nil {
		dc.Volumes = []string{}
	}
	if dc.BuildArgs == nil {
		dc.BuildArgs = []model.EnvVar{}
	}
}

func (r *Records) GetProject(id string) (*model.Project, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.projects.items[id]
	if !ok {
		return nil, sql.ErrNoRows
	}
	out := clone(p)
	return &out, nil
}

func (r *Records) DeleteProject(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.projects.items, id)
	return nil
}

// ListDeployProjects returns every project that is not code-only, oldest first.
func (r *Records) ListDeployProjects() ([]model.Project, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []model.Project{}
	for _, p := range r.projects.items {
		if p.Kind != model.ProjectKindCode {
			out = append(out, clone(p))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

// memFrp holds frps / frpc / tunnel records.
type memFrp struct {
	servers map[string]model.FrpServer
	clients map[string]model.FrpClient
	proxies map[string]model.FrpProxy
}

func (r *Records) hostName(hostID string) string {
	if hostID == "" {
		return ""
	}
	if h, err := r.Deploy.GetHost(hostID); err == nil {
		return h.Name
	}
	return ""
}

func (r *Records) GetFrpServer(id string) (*model.FrpServer, error) {
	r.mu.Lock()
	v, ok := r.frp.servers[id]
	r.mu.Unlock()
	if !ok {
		return nil, sql.ErrNoRows
	}
	v.HostName = r.hostName(v.HostID)
	return &v, nil
}

func (r *Records) GetFrpServerByHost(hostID string) (*model.FrpServer, error) {
	r.mu.Lock()
	var found *model.FrpServer
	for _, v := range r.frp.servers {
		if v.HostID == hostID {
			v := v
			found = &v
			break
		}
	}
	r.mu.Unlock()
	if found == nil {
		return nil, sql.ErrNoRows
	}
	found.HostName = r.hostName(found.HostID)
	return found, nil
}

// UpsertFrpServer replaces the server on v.HostID, keeping its id.
func (r *Records) UpsertFrpServer(v *model.FrpServer) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, old := range r.frp.servers {
		if old.HostID == v.HostID {
			v.ID, v.CreatedAt = id, old.CreatedAt
		}
	}
	if v.ID == "" {
		v.ID, v.CreatedAt = uuid.NewString(), time.Now().UTC()
	}
	r.frp.servers[v.ID] = *v
	return nil
}

func (r *Records) DeleteFrpServer(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.frp.servers, id)
	return nil
}

func (r *Records) GetFrpClient(id string) (*model.FrpClient, error) {
	r.mu.Lock()
	v, ok := r.frp.clients[id]
	r.mu.Unlock()
	if !ok {
		return nil, sql.ErrNoRows
	}
	v.HostName = r.hostName(v.HostID)
	return &v, nil
}

// GetFrpClientByHost returns the primary (instance_key "") client of a host, else the oldest.
func (r *Records) GetFrpClientByHost(hostID string) (*model.FrpClient, error) {
	r.mu.Lock()
	var list []model.FrpClient
	for _, v := range r.frp.clients {
		if v.HostID == hostID {
			list = append(list, v)
		}
	}
	r.mu.Unlock()
	if len(list) == 0 {
		return nil, sql.ErrNoRows
	}
	sort.Slice(list, func(i, j int) bool {
		if (list[i].InstanceKey == "") != (list[j].InstanceKey == "") {
			return list[i].InstanceKey == ""
		}
		return list[i].CreatedAt.Before(list[j].CreatedAt)
	})
	v := list[0]
	v.HostName = r.hostName(v.HostID)
	return &v, nil
}

// UpsertFrpClient updates v.ID, or the client with the same host and instance key, or creates one.
func (r *Records) UpsertFrpClient(v *model.FrpClient) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if v.ID == "" {
		for id, old := range r.frp.clients {
			if old.HostID == v.HostID && old.InstanceKey == v.InstanceKey {
				v.ID, v.CreatedAt = id, old.CreatedAt
			}
		}
	} else if old, ok := r.frp.clients[v.ID]; ok {
		v.CreatedAt = old.CreatedAt
	}
	if v.ID == "" {
		v.ID = uuid.NewString()
	}
	if v.CreatedAt.IsZero() {
		v.CreatedAt = time.Now().UTC()
	}
	r.frp.clients[v.ID] = *v
	return nil
}

func (r *Records) CountFrpClients(serverID string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, v := range r.frp.clients {
		if v.ServerID == serverID {
			n++
		}
	}
	return n, nil
}

// DeleteFrpClient removes a client and its tunnels.
func (r *Records) DeleteFrpClient(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.frp.clients, id)
	for pid, p := range r.frp.proxies {
		if p.ClientID == id {
			delete(r.frp.proxies, pid)
		}
	}
	return nil
}

func (r *Records) GetFrpProxy(id string) (*model.FrpProxy, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.frp.proxies[id]
	if !ok {
		return nil, sql.ErrNoRows
	}
	return &p, nil
}

// ListFrpProxies returns the tunnels of a client ("" = all), oldest first.
func (r *Records) ListFrpProxies(clientID string) ([]*model.FrpProxy, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []*model.FrpProxy{}
	for _, p := range r.frp.proxies {
		if clientID == "" || p.ClientID == clientID {
			p := p
			out = append(out, &p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

// deleteFrpByHost drops a deleted host's frp records (the frp store's OnHostDeleted hook).
func (r *Records) deleteFrpByHost(hostID string) {
	if strings.TrimSpace(hostID) == "" {
		return
	}
	if srv, err := r.GetFrpServerByHost(hostID); err == nil {
		if n, _ := r.CountFrpClients(srv.ID); n == 0 {
			_ = r.DeleteFrpServer(srv.ID)
		}
	}
	r.mu.Lock()
	var ids []string
	for id, c := range r.frp.clients {
		if c.HostID == hostID {
			ids = append(ids, id)
		}
	}
	r.mu.Unlock()
	for _, id := range ids {
		_ = r.DeleteFrpClient(id)
	}
}
