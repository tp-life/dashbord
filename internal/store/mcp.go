package store

import (
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	appSettingMCPLocal = "mcp_local"
	appSettingMCPPrefs = "mcp_prefs"
)

// MCPLocalSettings holds machine-local MCP server settings.
// Sync: explicitly excluded (AGENTS.md §1) so enabling MCP locally never exposes a remote server.
type MCPLocalSettings struct {
	Enabled bool `json:"enabled"`
}

// MCPPrefs holds portable MCP exposure preferences synced via the `preferences` module.
type MCPPrefs struct {
	DisabledModules []string `json:"disabled_modules"`
}

// NormalizeMCPPrefs sorts and deduplicates DisabledModules so canonical sync hashes converge cleanly.
func NormalizeMCPPrefs(p MCPPrefs) MCPPrefs {
	seen := map[string]bool{}
	out := make([]string, 0, len(p.DisabledModules))
	for _, m := range p.DisabledModules {
		m = strings.ToLower(strings.TrimSpace(m))
		if m != "" && !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	sort.Strings(out)
	return MCPPrefs{DisabledModules: out}
}

func (s *Store) GetMCPLocalSettings() (MCPLocalSettings, error) {
	var out MCPLocalSettings
	_, err := s.GetAppSettingJSON(appSettingMCPLocal, &out)
	return out, err
}

// SaveMCPLocalSettings updates machine-local MCP settings without recording a sync change.
func (s *Store) SaveMCPLocalSettings(in MCPLocalSettings) error {
	return s.SaveAppSettingJSON(appSettingMCPLocal, in)
}

func (s *Store) GetMCPPrefs() (MCPPrefs, error) {
	var out MCPPrefs
	ok, err := s.GetAppSettingJSON(appSettingMCPPrefs, &out)
	if err != nil || !ok {
		return MCPPrefs{DisabledModules: []string{}}, err
	}
	return NormalizeMCPPrefs(out), nil
}

// SaveMCPPrefs persists MCP module exposure preferences and records a preferences sync change.
func (s *Store) SaveMCPPrefs(in MCPPrefs) error {
	norm := NormalizeMCPPrefs(in)
	if err := s.SaveAppSettingJSON(appSettingMCPPrefs, norm); err != nil {
		return err
	}
	s.RecordSyncChange("preferences", "pref", appSettingMCPPrefs, false)
	return nil
}

// SyncSaveMCPPrefs applies remote MCP exposure preferences without re-emitting a sync change.
func (s *Store) SyncSaveMCPPrefs(in MCPPrefs) error {
	norm := NormalizeMCPPrefs(in)
	return s.SaveAppSettingJSON(appSettingMCPPrefs, norm)
}

// MCPAuditEntry is one local-only MCP/Copilot/Automation tool invocation log in cache.db.
type MCPAuditEntry struct {
	ID          string    `json:"id"`
	CreatedAt   time.Time `json:"created_at"`
	Channel     string    `json:"channel"`
	TokenHint   string    `json:"token_hint,omitempty"`
	ToolName    string    `json:"tool_name"`
	ModuleID    string    `json:"module_id,omitempty"`
	Risk        string    `json:"risk"`
	ArgsSummary string    `json:"args_summary,omitempty"`
	Status      string    `json:"status"`
	ErrorCode   string    `json:"error_code,omitempty"`
	DurationMs  int64     `json:"duration_ms"`
}

// RecordMCPAudit writes an audit log entry into cache.db and prunes records beyond 500 rows / 7 days.
func (s *Store) RecordMCPAudit(e MCPAuditEntry) {
	if s.cacheDB == nil {
		return
	}
	if e.ID == "" {
		e.ID = uuid.NewString()
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now().UTC()
	}
	if e.Channel == "" {
		e.Channel = "mcp"
	}
	if len(e.ArgsSummary) > 512 {
		e.ArgsSummary = e.ArgsSummary[:512] + "…"
	}
	_, _ = s.cacheDB.Exec(`
		INSERT INTO mcp_audit_logs
			(id, created_at, channel, token_hint, tool_name, module_id, risk, args_summary, status, error_code, duration_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.ID, e.CreatedAt.UTC().Format(time.RFC3339Nano), e.Channel, e.TokenHint, e.ToolName,
		e.ModuleID, e.Risk, e.ArgsSummary, e.Status, e.ErrorCode, e.DurationMs)
	cutoff := time.Now().UTC().Add(-7 * 24 * time.Hour).Format(time.RFC3339Nano)
	_, _ = s.cacheDB.Exec(`DELETE FROM mcp_audit_logs WHERE created_at < ?`, cutoff)
	_, _ = s.cacheDB.Exec(`DELETE FROM mcp_audit_logs WHERE id NOT IN (SELECT id FROM mcp_audit_logs ORDER BY created_at DESC LIMIT 500)`)
}

// ListMCPAudit returns the most recent local audit log entries (default limit 100).
func (s *Store) ListMCPAudit(limit int) ([]MCPAuditEntry, error) {
	if s.cacheDB == nil {
		return []MCPAuditEntry{}, nil
	}
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.cacheDB.Query(`
		SELECT id, created_at, channel, token_hint, tool_name, module_id, risk, args_summary, status, error_code, duration_ms
		FROM mcp_audit_logs ORDER BY created_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]MCPAuditEntry, 0, limit)
	for rows.Next() {
		var e MCPAuditEntry
		var ts string
		if err := rows.Scan(&e.ID, &ts, &e.Channel, &e.TokenHint, &e.ToolName, &e.ModuleID, &e.Risk, &e.ArgsSummary, &e.Status, &e.ErrorCode, &e.DurationMs); err == nil {
			if parsed, perr := time.Parse(time.RFC3339Nano, ts); perr == nil {
				e.CreatedAt = parsed
			}
			out = append(out, e)
		}
	}
	return out, nil
}

// ClearMCPAudit empties the local mcp_audit_logs table in cache.db.
func (s *Store) ClearMCPAudit() error {
	if s.cacheDB == nil {
		return nil
	}
	_, err := s.cacheDB.Exec(`DELETE FROM mcp_audit_logs`)
	return err
}
