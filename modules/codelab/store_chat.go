package codelab

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ChatScope describes the code context attached to a user turn in multi-turn repo guide chat.
type ChatScope struct {
	Mode      string `json:"mode"`                 // repo | file | selection | route_step
	File      string `json:"file,omitempty"`
	StartLine int    `json:"start_line,omitempty"`
	EndLine   int    `json:"end_line,omitempty"`
	Symbol    string `json:"symbol,omitempty"`
	RouteID   string `json:"route_id,omitempty"`
	RouteGoal string `json:"route_goal,omitempty"`
	StepIndex int    `json:"step_index,omitempty"`
	StepTitle string `json:"step_title,omitempty"`
}

// ChatCitation is a validated clickable code reference extracted from an assistant reply.
type ChatCitation struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line,omitempty"`
	Label     string `json:"label,omitempty"`
}

// CodelabChatSession is a synced multi-turn AI guided reading conversation for a repository.
type CodelabChatSession struct {
	ID        string `json:"id"`
	RepoID    string `json:"repo_id"`
	Commit    string `json:"commit"`
	Subdir    string `json:"subdir"`
	Title     string `json:"title"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

// CodelabChatMessage is one immutable turn inside a CodelabChatSession (synced).
// Only lightweight trace summaries (file paths/search queries) are persisted; raw file dumps
// from AI exploration are never stored or synced.
type CodelabChatMessage struct {
	ID           string         `json:"id"`
	SessionID    string         `json:"session_id"`
	RepoID       string         `json:"repo_id"`
	Role         string         `json:"role"` // user | assistant
	Content      string         `json:"content"`
	Scope        *ChatScope     `json:"scope,omitempty"`
	Citations    []ChatCitation `json:"citations,omitempty"`
	TraceSummary []ExploreTrace `json:"trace_summary,omitempty"`
	CreatedAt    int64          `json:"created_at"`
}

func marshalScopeJSON(sc *ChatScope) string {
	if sc == nil {
		return ""
	}
	b, err := json.Marshal(sc)
	if err != nil {
		return ""
	}
	return string(b)
}

func unmarshalScopeJSON(raw string) *ChatScope {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var sc ChatScope
	if json.Unmarshal([]byte(raw), &sc) != nil {
		return nil
	}
	return &sc
}

func marshalCitationsJSON(c []ChatCitation) string {
	if len(c) == 0 {
		return "[]"
	}
	b, err := json.Marshal(c)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func unmarshalCitationsJSON(raw string) []ChatCitation {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "[]" {
		return nil
	}
	var out []ChatCitation
	if json.Unmarshal([]byte(raw), &out) != nil || len(out) == 0 {
		return nil
	}
	return out
}

func marshalTraceSummaryJSON(t []ExploreTrace) string {
	if len(t) == 0 {
		return "[]"
	}
	b, err := json.Marshal(t)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func unmarshalTraceSummaryJSON(raw string) []ExploreTrace {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "[]" {
		return nil
	}
	var out []ExploreTrace
	if json.Unmarshal([]byte(raw), &out) != nil || len(out) == 0 {
		return nil
	}
	return out
}

// ---------------------------------------------------------------- Sessions (synced)

func (s *Store) SaveCodelabChatSession(sess CodelabChatSession) (*CodelabChatSession, error) {
	if sess.ID == "" {
		sess.ID = uuid.NewString()
	}
	now := time.Now().UTC().Unix()
	if sess.CreatedAt == 0 {
		sess.CreatedAt = now
	}
	sess.UpdatedAt = now
	if err := s.SyncUpsertCodelabChatSession(sess); err != nil {
		return nil, err
	}
	s.recordSyncChange("chat_session", sess.ID, false)
	return &sess, nil
}

func (s *Store) SyncUpsertCodelabChatSession(sess CodelabChatSession) error {
	now := time.Now().UTC().Unix()
	if sess.CreatedAt == 0 {
		sess.CreatedAt = now
	}
	if sess.UpdatedAt == 0 {
		sess.UpdatedAt = now
	}
	_, err := s.db().Exec(`
		INSERT INTO codelab_chat_sessions (id, repo_id, commit_sha, subdir, title, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			commit_sha=excluded.commit_sha,
			subdir=excluded.subdir,
			title=excluded.title,
			updated_at=excluded.updated_at
	`, sess.ID, sess.RepoID, sess.Commit, sess.Subdir, sess.Title, sess.CreatedAt, sess.UpdatedAt)
	return err
}

func (s *Store) DeleteCodelabChatSession(id string) error {
	msgs, _ := s.ListCodelabChatMessages(id)
	if err := s.SyncDeleteCodelabChatSession(id); err != nil {
		return err
	}
	s.recordSyncChange("chat_session", id, true)
	for _, m := range msgs {
		s.recordSyncChange("chat_message", m.ID, true)
	}
	return nil
}

func (s *Store) SyncDeleteCodelabChatSession(id string) error {
	_, _ = s.db().Exec(`DELETE FROM codelab_chat_messages WHERE session_id=?`, id)
	_, err := s.db().Exec(`DELETE FROM codelab_chat_sessions WHERE id=?`, id)
	return err
}

func (s *Store) ListCodelabChatSessions(repoID string) ([]CodelabChatSession, error) {
	q := `SELECT id, repo_id, commit_sha, subdir, title, created_at, updated_at FROM codelab_chat_sessions`
	var args []any
	if repoID != "" {
		q += ` WHERE repo_id=?`
		args = append(args, repoID)
	}
	q += ` ORDER BY updated_at DESC, created_at DESC`
	rows, err := s.db().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CodelabChatSession{}
	for rows.Next() {
		var sess CodelabChatSession
		if rows.Scan(&sess.ID, &sess.RepoID, &sess.Commit, &sess.Subdir, &sess.Title, &sess.CreatedAt, &sess.UpdatedAt) == nil {
			out = append(out, sess)
		}
	}
	return out, rows.Err()
}

func (s *Store) GetCodelabChatSession(id string) (*CodelabChatSession, error) {
	var sess CodelabChatSession
	err := s.db().QueryRow(`SELECT id, repo_id, commit_sha, subdir, title, created_at, updated_at FROM codelab_chat_sessions WHERE id=?`, id).
		Scan(&sess.ID, &sess.RepoID, &sess.Commit, &sess.Subdir, &sess.Title, &sess.CreatedAt, &sess.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &sess, err
}

// ---------------------------------------------------------------- Messages (synced)

func (s *Store) AddCodelabChatMessage(msg CodelabChatMessage) (*CodelabChatMessage, error) {
	if msg.ID == "" {
		msg.ID = uuid.NewString()
	}
	if msg.CreatedAt == 0 {
		msg.CreatedAt = time.Now().UTC().Unix()
	}
	if err := s.SyncUpsertCodelabChatMessage(msg); err != nil {
		return nil, err
	}
	s.recordSyncChange("chat_message", msg.ID, false)
	return &msg, nil
}

func (s *Store) SyncUpsertCodelabChatMessage(msg CodelabChatMessage) error {
	if msg.CreatedAt == 0 {
		msg.CreatedAt = time.Now().UTC().Unix()
	}
	_, err := s.db().Exec(`
		INSERT INTO codelab_chat_messages (id, session_id, repo_id, role, content, scope_json, citations_json, trace_summary_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			content=excluded.content,
			scope_json=excluded.scope_json,
			citations_json=excluded.citations_json,
			trace_summary_json=excluded.trace_summary_json
	`, msg.ID, msg.SessionID, msg.RepoID, msg.Role, msg.Content,
		marshalScopeJSON(msg.Scope), marshalCitationsJSON(msg.Citations), marshalTraceSummaryJSON(msg.TraceSummary), msg.CreatedAt)
	return err
}

func (s *Store) SyncDeleteCodelabChatMessage(id string) error {
	_, err := s.db().Exec(`DELETE FROM codelab_chat_messages WHERE id=?`, id)
	return err
}

func (s *Store) ListCodelabChatMessages(sessionID string) ([]CodelabChatMessage, error) {
	q := `SELECT id, session_id, repo_id, role, content, scope_json, citations_json, trace_summary_json, created_at FROM codelab_chat_messages`
	var args []any
	if sessionID != "" {
		q += ` WHERE session_id=?`
		args = append(args, sessionID)
	}
	q += ` ORDER BY created_at ASC, rowid ASC`
	rows, err := s.db().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CodelabChatMessage{}
	for rows.Next() {
		var m CodelabChatMessage
		var scRaw, citRaw, trRaw string
		if rows.Scan(&m.ID, &m.SessionID, &m.RepoID, &m.Role, &m.Content, &scRaw, &citRaw, &trRaw, &m.CreatedAt) == nil {
			m.Scope = unmarshalScopeJSON(scRaw)
			m.Citations = unmarshalCitationsJSON(citRaw)
			m.TraceSummary = unmarshalTraceSummaryJSON(trRaw)
			out = append(out, m)
		}
	}
	return out, rows.Err()
}

func (s *Store) ListCodelabChatMessagesByRepo(repoID string) ([]CodelabChatMessage, error) {
	rows, err := s.db().Query(`SELECT id, session_id, repo_id, role, content, scope_json, citations_json, trace_summary_json, created_at FROM codelab_chat_messages WHERE repo_id=? ORDER BY created_at ASC, rowid ASC`, repoID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CodelabChatMessage{}
	for rows.Next() {
		var m CodelabChatMessage
		var scRaw, citRaw, trRaw string
		if rows.Scan(&m.ID, &m.SessionID, &m.RepoID, &m.Role, &m.Content, &scRaw, &citRaw, &trRaw, &m.CreatedAt) == nil {
			m.Scope = unmarshalScopeJSON(scRaw)
			m.Citations = unmarshalCitationsJSON(citRaw)
			m.TraceSummary = unmarshalTraceSummaryJSON(trRaw)
			out = append(out, m)
		}
	}
	return out, rows.Err()
}

func (s *Store) GetCodelabChatMessage(id string) (*CodelabChatMessage, error) {
	var m CodelabChatMessage
	var scRaw, citRaw, trRaw string
	err := s.db().QueryRow(`SELECT id, session_id, repo_id, role, content, scope_json, citations_json, trace_summary_json, created_at FROM codelab_chat_messages WHERE id=?`, id).
		Scan(&m.ID, &m.SessionID, &m.RepoID, &m.Role, &m.Content, &scRaw, &citRaw, &trRaw, &m.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	m.Scope = unmarshalScopeJSON(scRaw)
	m.Citations = unmarshalCitationsJSON(citRaw)
	m.TraceSummary = unmarshalTraceSummaryJSON(trRaw)
	return &m, nil
}
