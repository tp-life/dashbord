package deploytest

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"dashbord/modules/deploy/records"

	"github.com/google/uuid"

	deploymodel "dashbord/modules/deploy/model"
)

// memProjects 只保存当前测试需要的部署投影，测试不模拟其他业务模块的持久化行为。
type memProjects struct {
	items map[string]records.Project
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

// CreateProject 接收测试配置 p（records.Project），返回独立副本和空错误。加锁隔离并行任务。
func (r *Records) CreateProject(p records.Project) (*records.Project, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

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

	normalizeProject(&p)

	r.projects.items[p.ID] = clone(p)
	out := clone(p)
	return &out, nil
}

// normalizeProject 规范化测试输入 p（*records.Project），仅修改非空夹具，无返回值及错误。
func normalizeProject(p *records.Project) {
	if p.ArtifactMappings == nil {
		p.ArtifactMappings = []deploymodel.ArtifactMapping{}
	}
	p.SharedPaths = deploymodel.NormalizeSharedPaths(p.SharedPaths)
	if p.DefaultEnvVars == nil {
		p.DefaultEnvVars = []deploymodel.EnvVar{}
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
		dc.BuildArgs = []deploymodel.EnvVar{}
	}
}

// GetProject 按 id（string）加锁读取测试投影，返回独立副本，缺失时返回 sql.ErrNoRows。
func (r *Records) GetProject(id string) (*records.Project, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.projects.items[id]
	if !ok {
		return nil, sql.ErrNoRows
	}
	out := clone(p)
	return &out, nil
}

// CountDeployProjects 无参数，返回测试中的服务数量，无错误。与写入共用互斥锁，避免并发读写映射。
func (r *Records) CountDeployProjects() (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.projects.items), nil
}
