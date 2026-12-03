package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ProjectScript is a user-defined command of a code project (run in its directory with sh -c).
type ProjectScript struct {
	Name    string `json:"name"`
	Command string `json:"command"`
}

// GetProjectScripts returns the custom commands of a project.
func (s *Store) GetProjectScripts(id string) ([]ProjectScript, error) {
	var raw string
	err := s.db.QueryRow(`SELECT scripts_json FROM projects WHERE id=?`, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	out := []ProjectScript{}
	_ = json.Unmarshal([]byte(raw), &out)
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
		seen[sc.Name] = true
		clean = append(clean, sc)
	}
	raw, _ := json.Marshal(clean)
	res, err := s.db.Exec(`UPDATE projects SET scripts_json=? WHERE id=?`, string(raw), id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	s.RecordSyncChange(SyncModProjects, "project", id, false)
	return clean, nil
}
