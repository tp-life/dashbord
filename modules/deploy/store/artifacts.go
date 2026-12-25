package deploystore

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
)

func (s *Store) CreateArtifact(a Artifact) (*Artifact, error) {
	if a.ID == "" {
		a.ID = uuid.NewString()
	}
	a.CreatedAt = time.Now().UTC()
	if a.Manifest == nil {
		a.Manifest = map[string]string{}
	}
	manifestJSON, _ := json.Marshal(a.Manifest)
	_, err := s.db.Exec(`
		INSERT INTO artifacts (
			id, project_id, version, arch, source_type, file_path, size_bytes,
			sha256, manifest_json, git_commit, notes, pinned, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, a.ID, a.ProjectID, a.Version, a.Arch, a.SourceType, a.FilePath, a.SizeBytes,
		a.SHA256, string(manifestJSON), a.GitCommit, a.Notes, boolToInt(a.Pinned), a.CreatedAt)
	if err != nil {
		return nil, err
	}
	return s.GetArtifact(a.ID)
}

func (s *Store) GetArtifact(id string) (*Artifact, error) {
	row := s.db.QueryRow(`
		SELECT id, project_id, version, arch, source_type, file_path, size_bytes,
			sha256, manifest_json, git_commit, notes, pinned, created_at
		FROM artifacts WHERE id=?
	`, id)
	return scanArtifact(row)
}

func (s *Store) ListArtifacts(projectID string) ([]Artifact, error) {
	rows, err := s.db.Query(`
		SELECT id, project_id, version, arch, source_type, file_path, size_bytes,
			sha256, manifest_json, git_commit, notes, pinned, created_at
		FROM artifacts WHERE project_id=? ORDER BY pinned DESC, created_at DESC
	`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Artifact, 0)
	for rows.Next() {
		a, err := scanArtifact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

func (s *Store) UpdateArtifactMeta(id string, pinned bool, notes string) (*Artifact, error) {
	_, err := s.db.Exec(`UPDATE artifacts SET pinned=?, notes=? WHERE id=?`, boolToInt(pinned), notes, id)
	if err != nil {
		return nil, err
	}
	return s.GetArtifact(id)
}

func (s *Store) DeleteArtifact(id string) (*Artifact, error) {
	a, err := s.GetArtifact(id)
	if err != nil {
		return nil, err
	}
	_, err = s.db.Exec(`DELETE FROM artifacts WHERE id=?`, id)
	if err != nil {
		return nil, err
	}
	return a, nil
}

func scanArtifact(sc scanner) (*Artifact, error) {
	var a Artifact
	var manifestJSON string
	var pinned int
	err := sc.Scan(
		&a.ID, &a.ProjectID, &a.Version, &a.Arch, &a.SourceType, &a.FilePath, &a.SizeBytes,
		&a.SHA256, &manifestJSON, &a.GitCommit, &a.Notes, &pinned, &a.CreatedAt,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	a.Pinned = pinned == 1
	_ = json.Unmarshal([]byte(manifestJSON), &a.Manifest)
	if a.Manifest == nil {
		a.Manifest = map[string]string{}
	}
	return &a, nil
}

// ---------- Deployments ----------
