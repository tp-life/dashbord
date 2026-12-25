package projects

import (
	"database/sql"
	"errors"
	"fmt"
	"path"
	"strings"
)

// ProjectScript is a user-defined command of a code project (run in its directory with sh -c).
type ProjectScript struct {
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Dir     string   `json:"dir,omitempty"`    // relative subdirectory inside project root
	Pinned  bool     `json:"pinned,omitempty"` // pinned to project overview for 1-click run
	Env     []EnvVar `json:"env,omitempty"`    // optional script-level env vars (protected by sync_credentials)
}

// cleanScriptDir validates and normalizes a repository-relative subdirectory.
func cleanScriptDir(dir string) (string, error) {
	d := strings.TrimSpace(strings.ReplaceAll(dir, "\\", "/"))
	if d == "" || d == "." || d == "./" {
		return "", nil
	}
	if strings.HasPrefix(d, "/") {
		return "", fmt.Errorf("子目录必须为相对路径：%s", dir)
	}
	cleaned := path.Clean(d)
	if cleaned == "." {
		return "", nil
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("子目录不能超出项目根目录：%s", dir)
	}
	return cleaned, nil
}

// normalizeScriptEnv cleans script environment variables and removes empty keys.
func normalizeScriptEnv(vars []EnvVar) []EnvVar {
	if len(vars) == 0 {
		return nil
	}
	out := make([]EnvVar, 0, len(vars))
	seen := map[string]int{}
	for _, ev := range vars {
		k := strings.TrimSpace(ev.Key)
		if k == "" {
			continue
		}
		if idx, ok := seen[k]; ok {
			out[idx].Value = ev.Value
			continue
		}
		seen[k] = len(out)
		out = append(out, EnvVar{Key: k, Value: ev.Value})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// GetProjectScripts returns the custom commands of a project.
func (s *Store) GetProjectScripts(id string) ([]ProjectScript, error) {
	var raw string
	err := s.db.QueryRow(`SELECT scripts_json FROM projects_items WHERE id=?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	out := []ProjectScript{}
	s.unmarshalProtectedJSON(raw, &out)
	return out, nil
}

// SetProjectScripts replaces the custom commands of a project.
func (s *Store) SetProjectScripts(id string, list []ProjectScript) ([]ProjectScript, error) {
	clean := make([]ProjectScript, 0, len(list))
	seen := map[string]bool{}
	for _, sc := range list {
		sc.Name, sc.Command = strings.TrimSpace(sc.Name), strings.TrimSpace(sc.Command)
		if sc.Name == "" || sc.Command == "" {
			return nil, fmt.Errorf("命令的名称和内容都不能为空")
		}
		if seen[sc.Name] {
			return nil, fmt.Errorf("命令名称重复：%s", sc.Name)
		}
		if len(sc.Command) > 4000 {
			return nil, fmt.Errorf("命令过长：%s", sc.Name)
		}
		dir, err := cleanScriptDir(sc.Dir)
		if err != nil {
			return nil, err
		}
		sc.Dir = dir
		sc.Env = normalizeScriptEnv(sc.Env)
		seen[sc.Name] = true
		clean = append(clean, sc)
	}
	stored, err := s.marshalEncryptedJSON(clean)
	if err != nil {
		return nil, err
	}
	res, err := s.db.Exec(`UPDATE projects_items SET scripts_json=? WHERE id=?`, stored, id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	s.RecordSyncChange(SyncModProjects, "project", id, false)
	return clean, nil
}
