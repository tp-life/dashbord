package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	modassets "github.com/tp-life/dashbord/modules/assets"
	modbooks "github.com/tp-life/dashbord/modules/books"
	modcodelab "github.com/tp-life/dashbord/modules/codelab"
	modcollect "github.com/tp-life/dashbord/modules/collect"
	deployrecords "github.com/tp-life/dashbord/modules/deploy/records"
	deploystore "github.com/tp-life/dashbord/modules/deploy/store"
	moddevtools "github.com/tp-life/dashbord/modules/devtools"
	modfrp "github.com/tp-life/dashbord/modules/frp"
	modgithub "github.com/tp-life/dashbord/modules/github"
	hostmodel "github.com/tp-life/dashbord/modules/hostkit/model"
	modhot "github.com/tp-life/dashbord/modules/hot"
	modlocal "github.com/tp-life/dashbord/modules/localsvc"
	modmarket "github.com/tp-life/dashbord/modules/market"
	modnotes "github.com/tp-life/dashbord/modules/notes"
	modpractice "github.com/tp-life/dashbord/modules/practice"
	modprojects "github.com/tp-life/dashbord/modules/projects"
	modrss "github.com/tp-life/dashbord/modules/rss"
	modschedule "github.com/tp-life/dashbord/modules/schedule"
	modwarnings "github.com/tp-life/dashbord/modules/warnings"
	wbstore "github.com/tp-life/workbench/store"
	wbsyncer "github.com/tp-life/workbench/syncer"
)

// Module store factories bound to this flagship SQLite connection, together with the flagship's
// cross-module hooks (weak foreign references, unified sync bridges, RSS <-> Collect helpers,
// and deployrecords.Records composition).

func (s *Store) mustWorkbenchStore(name string) *wbstore.Store {
	wb, err := s.WorkbenchStore()
	if err != nil {
		panic(name + ": " + err.Error())
	}
	return wb
}

func (s *Store) AssetsStore() *modassets.Store     { return modassets.NewStore(s.mustWorkbenchStore("AssetsStore")) }
func (s *Store) CodelabStore() *modcodelab.Store   { return modcodelab.NewStore(s.mustWorkbenchStore("CodelabStore")) }
func (s *Store) DevtoolsStore() *moddevtools.Store { return moddevtools.NewStore(s.mustWorkbenchStore("DevtoolsStore")) }
func (s *Store) HotStore() *modhot.Store           { return modhot.NewStore(s.mustWorkbenchStore("HotStore")) }
func (s *Store) LocalServicesStore() *modlocal.Store {
	return modlocal.NewStore(s.mustWorkbenchStore("LocalServicesStore"))
}
func (s *Store) PracticeStore() *modpractice.Store { return modpractice.NewStore(s.mustWorkbenchStore("PracticeStore")) }
func (s *Store) ScheduleStore() *modschedule.Store { return modschedule.NewStore(s.mustWorkbenchStore("ScheduleStore")) }

func (s *Store) BooksStore() *modbooks.Store {
	bs := modbooks.NewStore(s.mustWorkbenchStore("BooksStore"))
	bs.OnDeleteBookChat = func(subject string) {
		_ = s.DeleteReadingChat(subject)
	}
	return bs
}

func (s *Store) CollectStore() *modcollect.Store {
	cs := modcollect.NewStore(s.mustWorkbenchStore("CollectStore"))
	cs.NoteTitleLookup = func(ids []string) map[string]string {
		out := map[string]string{}
		if len(ids) == 0 {
			return out
		}
		ph := strings.Repeat("?,", len(ids))
		args := make([]any, len(ids))
		for i, id := range ids {
			args[i] = id
		}
		rows, err := s.db.Query(`SELECT id, title FROM notes_pages WHERE deleted_at IS NULL AND id IN (`+ph[:len(ph)-1]+`)`, args...)
		if err != nil {
			return out
		}
		defer rows.Close()
		for rows.Next() {
			var id, title string
			if rows.Scan(&id, &title) == nil {
				out[id] = title
			}
		}
		return out
	}
	cs.NoteBlobRefs = func() []string {
		var out []string
		rows, err := s.db.Query(`SELECT content FROM notes_pages WHERE content LIKE '%/api/collect/blobs/%'`)
		if err != nil {
			return out
		}
		defer rows.Close()
		for rows.Next() {
			var c string
			if rows.Scan(&c) == nil {
				for _, m := range modcollect.CollectBlobURLRe.FindAllStringSubmatch(c, -1) {
					out = append(out, m[1])
				}
			}
		}
		return out
	}
	cs.NoteEmbedDocs = func() []modcollect.NoteEmbedDoc {
		var out []modcollect.NoteEmbedDoc
		rows, err := s.db.Query(`SELECT id, content FROM notes_pages WHERE deleted_at IS NULL AND lock_iter=0 AND content LIKE '%data-collect=%'`)
		if err != nil {
			return out
		}
		defer rows.Close()
		for rows.Next() {
			var d modcollect.NoteEmbedDoc
			if rows.Scan(&d.ID, &d.Content) == nil {
				out = append(out, d)
			}
		}
		return out
	}
	return cs
}

func (s *Store) DeployStore() *deploystore.Store {
	return deploystore.NewStore(s.mustWorkbenchStore("DeployStore"), deploystore.Hooks{
		GetProject: func(id string) (*modprojects.Project, error) {
			p, err := s.ProjectsStore().GetProject(id)
			if errors.Is(err, modprojects.ErrNotFound) {
				return nil, ErrNotFound
			}
			return p, err
		},
		LocalSudoPassword: s.LocalServicesStore().LocalSudoPassword,
		OnHostDeleted:     func(hostID string) { s.FrpStore().DeleteFrpByHost(hostID) },
		ManagedKey: func(id string) (deploystore.ManagedKey, bool) {
			k, err := s.GetSSHKey(id)
			if err != nil || k == nil {
				return deploystore.ManagedKey{}, false
			}
			return deploystore.ManagedKey{Name: k.Name, PrivateKey: k.PrivateKey, Passphrase: k.Passphrase}, true
		},
	})
}

type (
	deployStoreEmbedded   = deploystore.Store
	projectsStoreEmbedded = modprojects.Store
	frpStoreEmbedded      = modfrp.Store
)

type deployRecordsBridge struct {
	*Store
	*deployStoreEmbedded
	*projectsStoreEmbedded
	*frpStoreEmbedded
}

func (b deployRecordsBridge) GetSSHKey(id string) (*hostmodel.SSHKey, error) {
	return b.Store.GetSSHKey(id)
}

func (b deployRecordsBridge) LocalHost() *hostmodel.Host {
	return b.Store.LocalHost()
}

func (b deployRecordsBridge) ProjectRef(projectID string) (*hostmodel.ProjectRef, error) {
	p, err := b.projectsStoreEmbedded.GetProject(projectID)
	if err != nil {
		if errors.Is(err, modprojects.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &hostmodel.ProjectRef{ID: p.ID, Name: p.Name, DefaultEnvVars: p.DefaultEnvVars}, nil
}

// DeployRecordsBridge exposes deployrecords.Records, localsvc.DeploymentLinks, and frp.Hosts.
type DeployRecordsBridge = deployRecordsBridge

var _ deployrecords.Records = (*deployRecordsBridge)(nil)

// DeployRecords composes the persistence port required by modules/deploy, localsvc, and frp.
func (s *Store) DeployRecords() deployRecordsBridge {
	return deployRecordsBridge{
		Store:                 s,
		deployStoreEmbedded:   s.DeployStore(),
		projectsStoreEmbedded: s.ProjectsStore(),
		frpStoreEmbedded:      s.FrpStore(),
	}
}

func (s *Store) FrpStore() *modfrp.Store {
	fs := modfrp.NewStore(s.mustWorkbenchStore("FrpStore"))
	fs.HostName = func(hostID string) string {
		var name string
		_ = s.db.QueryRow(`SELECT name FROM hosts WHERE id = ?`, hostID).Scan(&name)
		return name
	}
	return fs
}

func (s *Store) GitHubStore() *modgithub.Store {
	gs := modgithub.NewStore(s.mustWorkbenchStore("GitHubStore"))
	gs.SetHooks(modgithub.StoreHooks{
		CacheTable: "devtools_github_cache",
		GetTokenSettings: func() (modgithub.GitHubTokenSettings, error) {
			cfg, err := s.GetGitHubSettings()
			return modgithub.GitHubTokenSettings{
				Token:       cfg.Token,
				PreferToken: cfg.PreferToken,
			}, err
		},
	})
	return gs
}

func (s *Store) MarketStore() *modmarket.Store {
	ms := modmarket.NewStore(s.mustWorkbenchStore("MarketStore"))
	ms.SetHooks(modmarket.StoreHooks{
		ListLinkedNotes: func(ref string) (any, error) {
			return s.ListMarketNotes(ref)
		},
		NoteCounts: func() (map[string]int, error) {
			return s.MarketNoteCounts()
		},
		NoteExists: func(id string) bool {
			_, err := s.NotesStore().GetNote(id)
			return err == nil
		},
	})
	return ms
}

func (s *Store) ListMarketNotes(ref string) ([]modnotes.Note, error) {
	rows, err := s.db.Query(`SELECT n.id, COALESCE(n.parent_id, ''), n.title, n.icon, n.content, n.pinned, n.sort_order, n.ai_exclude, n.lock_iter > 0, n.deleted_at, COALESCE(n.trash_batch, ''), COALESCE(n.trash_device, ''), n.tags_json, n.created_at, n.updated_at FROM market_note_links l JOIN notes_pages n ON n.id=l.note_id WHERE l.ref=? AND n.deleted_at IS NULL ORDER BY n.updated_at DESC`, ref)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []modnotes.Note{}
	for rows.Next() {
		var n modnotes.Note
		var parent, tagsJSON string
		var delAt sql.NullTime
		if err := rows.Scan(
			&n.ID, &parent, &n.Title, &n.Icon, &n.Content, &n.Pinned, &n.SortOrder,
			&n.AIExclude, &n.Locked, &delAt, &n.TrashBatch, &n.TrashDevice, &tagsJSON,
			&n.CreatedAt, &n.UpdatedAt,
		); err != nil {
			return nil, err
		}
		n.ParentID = parent
		if delAt.Valid {
			t := delAt.Time
			n.DeletedAt = &t
		}
		var tags []string
		_ = json.Unmarshal([]byte(tagsJSON), &tags)
		n.Tags = modnotes.NormalizeNoteTags(tags)
		if !n.Locked {
			n.Excerpt = modnotes.NoteExcerpt(n.Content)
		}
		n.Content = ""
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Store) MarketNoteCounts() (map[string]int, error) {
	rows, err := s.db.Query(`SELECT l.ref, COUNT(*) FROM market_note_links l JOIN notes_pages n ON n.id=l.note_id GROUP BY l.ref`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var ref string
		var cnt int
		if err := rows.Scan(&ref, &cnt); err != nil {
			return nil, err
		}
		out[ref] = cnt
	}
	return out, rows.Err()
}

func (s *Store) RSSStore() *modrss.Store {
	rs := modrss.NewStore(s.mustWorkbenchStore("RSSStore"))
	rs.ChatsTable = "reading_chats"
	rs.VideoSubtitlesTable = "video_subtitles"
	rs.VideoAISummariesTable = "video_ai_summaries"
	rs.VideoTranslationsTable = "video_subtitle_translations"
	rs.CollectedSources = func() map[string]bool { return s.CollectStore().CollectedRSSSources() }
	return rs
}

func (s *Store) WarningsStore() *modwarnings.Store {
	ws := modwarnings.NewStore(s.mustWorkbenchStore("WarningsStore"))
	ws.NoteExists = func(noteID string) bool {
		var n int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM notes_pages WHERE id=? AND deleted_at IS NULL`, noteID).Scan(&n)
		return n > 0
	}
	return ws
}

// ---------- NotesStore & cross-module hooks ----------

type flagshipDigestBridge struct{ st *Store }

func (b flagshipDigestBridge) ListNoteDigests() ([]modnotes.NoteDigestRecord, error) {
	list, err := b.st.ScheduleStore().ListNoteDigests(0)
	if err != nil {
		return nil, err
	}
	out := make([]modnotes.NoteDigestRecord, 0, len(list))
	for _, d := range list {
		out = append(out, modnotes.NoteDigestRecord{
			NoteID: d.NoteID, ContentHash: d.ContentHash, Summary: d.Summary,
			Themes: d.Themes, GoalHints: d.GoalHints, DailySignals: d.DailySignals,
			SourceLocked: d.SourceLocked, NoteUpdatedAt: d.NoteUpdatedAt,
			DigestedAt: d.DigestedAt, UpdatedAt: d.UpdatedAt,
		})
	}
	return out, nil
}

func (b flagshipDigestBridge) GetNoteDigest(noteID string) (*modnotes.NoteDigestRecord, error) {
	d, err := b.st.ScheduleStore().GetNoteDigest(noteID)
	if err != nil {
		if errors.Is(err, modschedule.ErrNotFound) || errors.Is(err, ErrNotFound) {
			return nil, modnotes.ErrNotFound
		}
		return nil, err
	}
	rec := modnotes.NoteDigestRecord{
		NoteID: d.NoteID, ContentHash: d.ContentHash, Summary: d.Summary,
		Themes: d.Themes, GoalHints: d.GoalHints, DailySignals: d.DailySignals,
		SourceLocked: d.SourceLocked, NoteUpdatedAt: d.NoteUpdatedAt,
		DigestedAt: d.DigestedAt, UpdatedAt: d.UpdatedAt,
	}
	return &rec, nil
}

func (b flagshipDigestBridge) SyncUpsertNoteDigest(d modnotes.NoteDigestRecord) error {
	return b.st.ScheduleStore().SyncUpsertNoteDigest(modschedule.NoteDigest{
		NoteID: d.NoteID, ContentHash: d.ContentHash, Summary: d.Summary,
		Themes: d.Themes, GoalHints: d.GoalHints, DailySignals: d.DailySignals,
		SourceLocked: d.SourceLocked, NoteUpdatedAt: d.NoteUpdatedAt,
		DigestedAt: d.DigestedAt, UpdatedAt: d.UpdatedAt,
	})
}

func (b flagshipDigestBridge) SyncDeleteNoteDigest(noteID string) error {
	return b.st.ScheduleStore().SyncDeleteNoteDigest(noteID)
}

func (b flagshipDigestBridge) DeleteNoteDigests(noteIDs []string) (int, error) {
	return b.st.ScheduleStore().DeleteNoteDigests(noteIDs)
}

func (b flagshipDigestBridge) MarkAIUserProfileNeedsRebuild() error {
	return b.st.ScheduleStore().MarkAIUserProfileNeedsRebuild()
}

// NotesStoreHooks wires weak cross-module references for modules/notes.
func (s *Store) NotesStoreHooks() modnotes.StoreHooks {
	return modnotes.StoreHooks{
		ValidateHost: func(hostID string) error {
			_, err := s.DeployStore().GetHost(hostID)
			return err
		},
		HostName: func(hostID string) string {
			if h, err := s.DeployStore().GetHost(hostID); err == nil {
				return h.Name
			}
			return ""
		},
		OnNoteContentChanged: func(noteID, content string, fromSync bool) {
			if !fromSync {
				s.WarningsStore().RebuildWarningNoteRefs(noteID, content)
			}
			s.CollectStore().RebuildCollectNoteEmbeds(noteID, content)
		},
		OnNoteDigestsPurge: func(noteIDs []string, fromSync bool) (int, error) {
			if fromSync {
				for _, nid := range noteIDs {
					_, _ = s.db.Exec(`DELETE FROM schedule_note_digests WHERE note_id=?`, nid)
				}
				return len(noteIDs), nil
			}
			n, err := s.ScheduleStore().DeleteNoteDigests(noteIDs)
			if n > 0 {
				_ = s.ScheduleStore().MarkAIUserProfileNeedsRebuild()
			}
			return n, err
		},
		OnNotesPurged: func(noteIDs []string, userInitiated bool) {
			if len(noteIDs) == 0 {
				return
			}
			if userInitiated {
				var affectedEvents, affectedTodos []string
				for _, nid := range noteIDs {
					if rows, err := s.db.Query(`SELECT id FROM schedule_events WHERE note_id=?`, nid); err == nil {
						for rows.Next() {
							var eid string
							if rows.Scan(&eid) == nil {
								affectedEvents = append(affectedEvents, eid)
							}
						}
						_ = rows.Close()
					}
					if rows, err := s.db.Query(`SELECT id FROM schedule_todos WHERE note_id=?`, nid); err == nil {
						for rows.Next() {
							var tid string
							if rows.Scan(&tid) == nil {
								affectedTodos = append(affectedTodos, tid)
							}
						}
						_ = rows.Close()
					}
					_, _ = s.db.Exec(`UPDATE schedule_events SET note_id=NULL WHERE note_id=?`, nid)
					_, _ = s.db.Exec(`UPDATE schedule_todos SET note_id=NULL WHERE note_id=?`, nid)
				}
				s.CollectStore().DetachCollectNote(noteIDs)
				for _, eid := range affectedEvents {
					s.RecordSyncChange(SyncModSchedule, "event", eid, false)
				}
				for _, tid := range affectedTodos {
					s.RecordSyncChange(SyncModSchedule, "todo", tid, false)
				}
			} else {
				for _, nid := range noteIDs {
					_, _ = s.db.Exec(`UPDATE schedule_events SET note_id=NULL WHERE note_id=?`, nid)
					_, _ = s.db.Exec(`UPDATE schedule_todos SET note_id=NULL WHERE note_id=?`, nid)
					_, _ = s.db.Exec(`DELETE FROM collect_note_links WHERE note_id=? AND kind=?`, nid, modcollect.CollectLinkEmbed)
				}
			}
		},
		DigestBridge: flagshipDigestBridge{st: s},
	}
}

func (s *Store) NotesStore() *modnotes.Store {
	ns := modnotes.NewStore(s.mustWorkbenchStore("NotesStore"))
	ns.SetHooks(s.NotesStoreHooks())
	return ns
}

// ---------- ProjectsStore & cross-module hooks ----------

type flagshipGitAccountBridge struct{ st *Store }

func toModGitAccount(a GitAccount) modprojects.GitAccount {
	return modprojects.GitAccount{
		ID: a.ID, Name: a.Name, Provider: a.Provider, BaseURL: a.BaseURL,
		Username: a.Username, HasToken: a.HasToken, DefaultProtocol: a.DefaultProtocol,
		SSHKeyID: a.SSHKeyID, ViaProxy: a.ViaProxy, CreatedAt: a.CreatedAt,
		UpdatedAt: a.UpdatedAt, Token: a.Token,
	}
}

func fromModGitAccountInput(in modprojects.GitAccountInput) GitAccountInput {
	return GitAccountInput{
		Name: in.Name, Provider: in.Provider, BaseURL: in.BaseURL,
		Username: in.Username, Token: in.Token, ClearToken: in.ClearToken,
		DefaultProtocol: in.DefaultProtocol, SSHKeyID: in.SSHKeyID, ViaProxy: in.ViaProxy,
	}
}

func (b flagshipGitAccountBridge) ListGitAccounts() ([]modprojects.GitAccount, error) {
	list, err := b.st.ListGitAccounts()
	if err != nil {
		return nil, err
	}
	out := make([]modprojects.GitAccount, 0, len(list))
	for _, a := range list {
		out = append(out, toModGitAccount(a))
	}
	return out, nil
}

func (b flagshipGitAccountBridge) GetGitAccount(id string) (*modprojects.GitAccount, error) {
	a, err := b.st.GetGitAccount(id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, modprojects.ErrNotFound
		}
		return nil, err
	}
	out := toModGitAccount(*a)
	return &out, nil
}

func (b flagshipGitAccountBridge) CreateGitAccount(in modprojects.GitAccountInput) (*modprojects.GitAccount, error) {
	a, err := b.st.CreateGitAccount(fromModGitAccountInput(in))
	if err != nil {
		return nil, err
	}
	out := toModGitAccount(*a)
	return &out, nil
}

func (b flagshipGitAccountBridge) UpdateGitAccount(id string, in modprojects.GitAccountInput) (*modprojects.GitAccount, error) {
	a, err := b.st.UpdateGitAccount(id, fromModGitAccountInput(in))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, modprojects.ErrNotFound
		}
		return nil, err
	}
	out := toModGitAccount(*a)
	return &out, nil
}

func (b flagshipGitAccountBridge) DeleteGitAccount(id string) error {
	err := b.st.DeleteGitAccount(id)
	if errors.Is(err, ErrNotFound) {
		return modprojects.ErrNotFound
	}
	return err
}

// flagshipDeploymentSyncBridge bridges legacy `entityType="deployment"` sync records inside
// SyncModProjects so Dashbord preserves 100% R2 wire compatibility while keeping modules/projects
// completely decoupled from the deploy module.
type flagshipDeploymentSyncBridge struct{ st *Store }

type deploymentSyncPayload struct {
	ProjectID          string                     `json:"project_id"`
	HostID             string                     `json:"host_id"`
	InstanceName       string                     `json:"instance_name"`
	RemoteDir          string                     `json:"remote_dir"`
	ProcessMode        string                     `json:"process_mode"`
	ServiceName        string                     `json:"service_name"`
	ExecStart          string                     `json:"exec_start"`
	RunUser            string                     `json:"run_user"`
	AutoStart          bool                       `json:"auto_start"`
	SharedDirs         []string                   `json:"shared_dirs"`
	SharedPaths        []modprojects.SharedPathRule `json:"shared_paths,omitempty"`
	DockerConfig       modprojects.DockerConfig   `json:"docker_config"`
	LegacyCheckCmd     string                     `json:"legacy_check_cmd"`
	LegacyStartCmd     string                     `json:"legacy_start_cmd"`
	LegacyStopCmd      string                     `json:"legacy_stop_cmd"`
	LegacyLogPath      string                     `json:"legacy_log_path"`
	HealthCheckType    string                     `json:"health_check_type"`
	HealthCheckTarget  string                     `json:"health_check_target"`
	HealthCheckTimeout int                        `json:"health_check_timeout"`
	CaddyEnabled       bool                       `json:"caddy_enabled"`
	CaddyConfig        hostmodel.CaddyConfig      `json:"caddy_config"`
	CurrentRelease     string                     `json:"current_release"`
	LastDeployedAt     *time.Time                 `json:"last_deployed_at,omitempty"`
	EnvVars            []modprojects.EnvVar       `json:"env_vars,omitempty"`
	ConfigFiles        []hostmodel.ConfigFile     `json:"config_files,omitempty"`
	HasSecrets         bool                       `json:"has_secrets,omitempty"`
	CreatedAt          time.Time                  `json:"created_at"`
}

func toDeploymentSyncPayload(r deploystore.DeploymentSyncRow, includeCreds bool) deploymentSyncPayload {
	sharedDirs := r.SharedDirs
	if sharedDirs == nil {
		sharedDirs = []string{}
	}
	caddy := r.CaddyConfig
	if !includeCreds {
		caddy.BasicAuthPass = ""
	}
	p := deploymentSyncPayload{
		ProjectID:          r.ProjectID,
		HostID:             r.HostID,
		InstanceName:       r.InstanceName,
		RemoteDir:          r.RemoteDir,
		ProcessMode:        r.ProcessMode,
		ServiceName:        r.ServiceName,
		ExecStart:          r.ExecStart,
		RunUser:            r.RunUser,
		AutoStart:          r.AutoStart,
		SharedDirs:         sharedDirs,
		SharedPaths:        hostmodel.NormalizeSharedPaths(r.SharedPaths),
		DockerConfig:       r.DockerConfig,
		LegacyCheckCmd:     r.LegacyCheckCmd,
		LegacyStartCmd:     r.LegacyStartCmd,
		LegacyStopCmd:      r.LegacyStopCmd,
		LegacyLogPath:      r.LegacyLogPath,
		HealthCheckType:    r.HealthCheckType,
		HealthCheckTarget:  r.HealthCheckTarget,
		HealthCheckTimeout: r.HealthCheckTimeout,
		CaddyEnabled:       r.CaddyEnabled,
		CaddyConfig:        caddy,
		CurrentRelease:     r.CurrentRelease,
		LastDeployedAt:     wbsyncer.TruncTimePtr(r.LastDeployedAt),
		CreatedAt:          r.CreatedAt.UTC().Truncate(time.Second),
	}
	if len(p.SharedPaths) == 0 {
		p.SharedPaths = nil
	}
	if includeCreds {
		p.EnvVars = r.EnvVars
		p.ConfigFiles = r.ConfigFiles
		p.HasSecrets = true
	}
	return p
}

func fromDeploymentSyncPayload(id string, p deploymentSyncPayload) deploystore.DeploymentSyncRow {
	return deploystore.DeploymentSyncRow{
		ID:                 id,
		ProjectID:          p.ProjectID,
		HostID:             p.HostID,
		InstanceName:       p.InstanceName,
		RemoteDir:          p.RemoteDir,
		ProcessMode:        p.ProcessMode,
		ServiceName:        p.ServiceName,
		ExecStart:          p.ExecStart,
		RunUser:            p.RunUser,
		AutoStart:          p.AutoStart,
		EnvVars:            p.EnvVars,
		ConfigFiles:        p.ConfigFiles,
		SharedDirs:         p.SharedDirs,
		SharedPaths:        p.SharedPaths,
		DockerConfig:       p.DockerConfig,
		LegacyCheckCmd:     p.LegacyCheckCmd,
		LegacyStartCmd:     p.LegacyStartCmd,
		LegacyStopCmd:      p.LegacyStopCmd,
		LegacyLogPath:      p.LegacyLogPath,
		HealthCheckType:    p.HealthCheckType,
		HealthCheckTarget:  p.HealthCheckTarget,
		HealthCheckTimeout: p.HealthCheckTimeout,
		CaddyEnabled:       p.CaddyEnabled,
		CaddyConfig:        p.CaddyConfig,
		CurrentRelease:     p.CurrentRelease,
		LastDeployedAt:     p.LastDeployedAt,
		CreatedAt:          p.CreatedAt,
	}
}

func (b flagshipDeploymentSyncBridge) ExportAll(_ context.Context, opts wbsyncer.ExportOpts) ([]wbsyncer.ChangeRecord, error) {
	deps, err := b.st.DeployStore().ListDeploymentsForSync()
	if err != nil {
		return nil, err
	}
	out := make([]wbsyncer.ChangeRecord, 0, len(deps))
	for _, dep := range deps {
		p := toDeploymentSyncPayload(dep, opts.IncludeCredentials)
		raw, _ := json.Marshal(p)
		h, _ := wbsyncer.CanonicalHash(p)
		out = append(out, wbsyncer.ChangeRecord{
			EntityType: "deployment",
			EntityID:   dep.ID,
			Hash:       h,
			Payload:    raw,
		})
	}
	return out, nil
}

func (b flagshipDeploymentSyncBridge) ExportEntity(_ context.Context, entityID string, opts wbsyncer.ExportOpts) (*wbsyncer.ChangeRecord, error) {
	dep, err := b.st.DeployStore().GetDeploymentForSync(entityID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p := toDeploymentSyncPayload(*dep, opts.IncludeCredentials)
	raw, _ := json.Marshal(p)
	h, _ := wbsyncer.CanonicalHash(p)
	return &wbsyncer.ChangeRecord{
		EntityType: "deployment",
		EntityID:   dep.ID,
		Hash:       h,
		Payload:    raw,
	}, nil
}

func (b flagshipDeploymentSyncBridge) ApplyRemote(_ context.Context, rec wbsyncer.ChangeRecord, base *wbstore.SyncState, opts wbsyncer.ApplyOpts) (wbsyncer.ApplyResult, error) {
	var p deploymentSyncPayload
	if !rec.Deleted {
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return wbsyncer.ApplyResult{}, err
		}
		if hostmodel.IsLocalHostID(p.HostID) {
			return wbsyncer.ApplyResult{Applied: false}, nil
		}
	}
	return wbsyncer.ApplyStandardLWW(wbsyncer.LWWEntitySpec{
		Module: SyncModProjects, EntityType: "deployment", Rec: rec, Base: base, Opts: opts,
		LoadLocal: func() (bool, string, json.RawMessage, string, error) {
			dep, err := b.st.DeployStore().GetDeploymentForSync(rec.EntityID)
			if errors.Is(err, ErrNotFound) {
				return false, "", nil, "", nil
			}
			if err != nil {
				return false, "", nil, "", err
			}
			lp := toDeploymentSyncPayload(*dep, opts.IncludeCredentials)
			raw, h := wbsyncer.MarshalAndHash(lp)
			label := lp.ServiceName
			if label == "" {
				label = lp.InstanceName
			}
			return true, h, raw, label, nil
		},
		RemoteLabel: func() string {
			if p.ServiceName != "" {
				return p.ServiceName
			}
			return p.InstanceName
		},
		ApplyRemote: func() (bool, error) {
			if _, err := b.st.ProjectsStore().GetProject(p.ProjectID); err != nil {
				return false, nil
			}
			err := b.st.DeployStore().SyncUpsertDeployment(fromDeploymentSyncPayload(rec.EntityID, p), opts.IncludeCredentials && p.HasSecrets)
			return err == nil, err
		},
		DeleteLocal:        func() error { return b.st.DeployStore().SyncDeleteDeployment(rec.EntityID) },
		DeferWhenUnapplied: true,
	})
}

func (b flagshipDeploymentSyncBridge) ResolveConflict(_ context.Context, entityID string, deleted bool, payload json.RawMessage, opts wbsyncer.ApplyOpts) error {
	if deleted {
		if err := b.st.DeployStore().SyncDeleteDeployment(entityID); err != nil {
			return err
		}
		b.st.RecordSyncChange(SyncModProjects, "deployment", entityID, true)
		return nil
	}
	var p deploymentSyncPayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	if hostmodel.IsLocalHostID(p.HostID) {
		return nil
	}
	if err := b.st.DeployStore().SyncUpsertDeployment(fromDeploymentSyncPayload(entityID, p), opts.IncludeCredentials && p.HasSecrets); err != nil {
		return err
	}
	b.st.RecordSyncChange(SyncModProjects, "deployment", entityID, false)
	return nil
}

func (b flagshipDeploymentSyncBridge) RestoreSnapshot(_ context.Context, recs []wbsyncer.ChangeRecord, opts wbsyncer.ApplyOpts) (int, error) {
	restored := 0
	for _, rec := range recs {
		if rec.Deleted {
			continue
		}
		var p deploymentSyncPayload
		if json.Unmarshal(rec.Payload, &p) != nil || hostmodel.IsLocalHostID(p.HostID) {
			continue
		}
		if b.st.DeployStore().SyncUpsertDeployment(fromDeploymentSyncPayload(rec.EntityID, p), opts.IncludeCredentials && p.HasSecrets) == nil {
			restored++
		}
	}
	return restored, nil
}

func (s *Store) ProjectsStoreHooks() modprojects.StoreHooks {
	return modprojects.StoreHooks{
		OnProjectDeleted: func(projectID string, fromSync bool) {
			var depIDs, eventIDs, todoIDs []string
			if !fromSync {
				if rows, err := s.db.Query(`SELECT id FROM deployments WHERE project_id=? AND host_id<>'__local__'`, projectID); err == nil {
					for rows.Next() {
						var did string
						if rows.Scan(&did) == nil {
							depIDs = append(depIDs, did)
						}
					}
					_ = rows.Close()
				}
				if rows, err := s.db.Query(`SELECT id FROM schedule_events WHERE project_id=?`, projectID); err == nil {
					for rows.Next() {
						var eid string
						if rows.Scan(&eid) == nil {
							eventIDs = append(eventIDs, eid)
						}
					}
					_ = rows.Close()
				}
				if rows, err := s.db.Query(`SELECT id FROM schedule_todos WHERE project_id=?`, projectID); err == nil {
					for rows.Next() {
						var tid string
						if rows.Scan(&tid) == nil {
							todoIDs = append(todoIDs, tid)
						}
					}
					_ = rows.Close()
				}
			}
			_, _ = s.db.Exec(`DELETE FROM deployments WHERE project_id=?`, projectID)
			_, _ = s.db.Exec(`DELETE FROM artifacts WHERE project_id=?`, projectID)
			_, _ = s.db.Exec(`UPDATE local_services SET project_id='' WHERE project_id=?`, projectID)
			_, _ = s.db.Exec(`UPDATE schedule_events SET project_id=NULL WHERE project_id=?`, projectID)
			_, _ = s.db.Exec(`UPDATE schedule_todos SET project_id=NULL WHERE project_id=?`, projectID)
			if !fromSync {
				for _, did := range depIDs {
					s.RecordSyncChange(SyncModProjects, "deployment", did, true)
				}
				for _, eid := range eventIDs {
					s.RecordSyncChange(SyncModSchedule, "event", eid, false)
				}
				for _, tid := range todoIDs {
					s.RecordSyncChange(SyncModSchedule, "todo", tid, false)
				}
			}
		},
		GitAccounts: flagshipGitAccountBridge{st: s},
		GetSSHKey: func(id string) (*modprojects.SSHKeyMaterial, error) {
			k, err := s.GetSSHKey(id)
			if err != nil {
				return nil, err
			}
			return &modprojects.SSHKeyMaterial{
				ID: k.ID, Name: k.Name, PrivateKey: k.PrivateKey, Passphrase: k.Passphrase,
			}, nil
		},
		DeploymentSync: flagshipDeploymentSyncBridge{st: s},
		RepoRefreshMinutes: func() int {
			if ps, err := s.GetPanelSettings(false); err == nil {
				return ps.RepoRefreshMinutes
			}
			return modprojects.DefaultRepoRefreshMinutes
		},
	}
}

func (s *Store) ProjectsStore() *modprojects.Store {
	ps := modprojects.NewStore(s.mustWorkbenchStore("ProjectsStore"))
	ps.SetHooks(s.ProjectsStoreHooks())
	return ps
}

// ---------- Cross-module RSS <-> Collect bridge ----------

const collectRSSMigratedKey = "collect_rss_migrated"

// MigrateRSSStarredToCollect copies every starred RSS article into the collect module once per device.
func (s *Store) MigrateRSSStarredToCollect() (int, error) {
	var done bool
	if ok, _ := s.GetAppSettingJSON(collectRSSMigratedKey, &done); ok && done {
		return 0, nil
	}
	n, err := s.migrateRSSStarred()
	if err != nil {
		return n, err
	}
	return n, s.SaveAppSettingJSON(collectRSSMigratedKey, true)
}

func (s *Store) migrateRSSStarred() (int, error) {
	rows, err := s.db.Query(`SELECT a.id, f.kind, f.url, f.title, a.guid, a.url, a.title, a.author, a.published_at, a.sort_at,
		a.image, a.audio, a.media_kind, a.video_id, a.duration_s, a.summary, a.created_at
		FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id WHERE a.starred=1`)
	if err != nil {
		return 0, err
	}
	type row struct {
		id, feedKind, feedURL, feedTitle, guid, url, title, author string
		published                                                  sql.NullTime
		sortAt                                                     time.Time
		image, audio, mediaKind, videoID                           string
		duration                                                   int
		summary                                                    string
		created                                                    time.Time
	}
	var list []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.feedKind, &r.feedURL, &r.feedTitle, &r.guid, &r.url, &r.title, &r.author, &r.published, &r.sortAt,
			&r.image, &r.audio, &r.mediaKind, &r.videoID, &r.duration, &r.summary, &r.created); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, r)
	}
	rows.Close()
	cs := s.CollectStore()
	rs := s.RSSStore()
	n := 0
	for _, r := range list {
		src := modcollect.CollectRSSSource(r.feedKind, r.feedURL, r.guid)
		var dummy string
		if s.db.QueryRow(`SELECT id FROM collect_items WHERE id=?`, modcollect.CollectSourceItemID(src)).Scan(&dummy) == nil {
			continue
		}
		in := RSSArticleCollectInput(modrss.RSSArticle{
			ID: r.id, URL: r.url, Title: r.title, Author: r.author, Image: r.image, Audio: r.audio, MediaKind: r.mediaKind,
			VideoID: r.videoID, DurationS: r.duration, Summary: r.summary, SortAt: r.sortAt, FeedTitle: r.feedTitle, FeedKind: r.feedKind,
		}, r.feedURL, r.guid)
		if r.published.Valid {
			t := r.published.Time
			in.Meta["published_at"] = t.UTC().Format(time.RFC3339)
		}
		created := r.created
		in.CreatedAt = &created
		it, existed, err := cs.CreateCollectItem(in)
		if err != nil || existed {
			continue
		}
		if c, f, ok := rs.GetRSSStarredSnapshot(r.id); ok {
			body := f
			if len(c) > len(body) {
				body = c
			}
			if body != "" && len(body) <= modcollect.CollectSnapshotMaxBytes {
				_ = cs.SaveCollectSnapshot(it.ID, body)
			}
		}
		n++
	}
	return n, nil
}

// RSSArticleCollectInput maps an RSS article to a collect create payload (deterministic source).
func RSSArticleCollectInput(a modrss.RSSArticle, feedURL, guid string) modcollect.CollectItemInput {
	kind := modcollect.CollectKindLink
	meta := map[string]any{}
	switch {
	case a.MediaKind == "video" || a.VideoID != "" || a.FeedKind == modrss.FeedKindYouTube || a.FeedKind == modrss.FeedKindBilibili || a.FeedKind == modrss.FeedKindVideoInbox:
		kind = modcollect.CollectKindVideo
		if a.VideoID != "" {
			meta["video_id"] = a.VideoID
		}
	case a.Audio != "":
		kind = modcollect.CollectKindAudio
		meta["audio_url"] = a.Audio
	}
	if a.Image != "" {
		meta["cover"] = a.Image
	}
	if a.Author != "" {
		meta["author"] = a.Author
	}
	if a.DurationS > 0 {
		meta["duration_s"] = a.DurationS
	}
	if a.PublishedAt != nil {
		meta["published_at"] = a.PublishedAt.UTC().Format(time.RFC3339)
	}
	link := a.URL
	if u, err := url.Parse(link); err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		link = ""
	}
	if link == "" && kind == modcollect.CollectKindAudio {
		link = a.Audio
	}
	content := ""
	if a.Summary != "" {
		content = clipRunes(a.Summary, 2000)
	}
	if kind == modcollect.CollectKindLink && link == "" {
		kind = modcollect.CollectKindText
		if content == "" {
			content = a.Title
		}
	}
	return modcollect.CollectItemInput{
		Kind: kind, Title: a.Title, URL: link, Content: content, Source: modcollect.CollectRSSSource(a.FeedKind, feedURL, guid),
		SourceLabel: a.FeedTitle, Meta: meta,
	}
}

func clipRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// RSSArticleCollectSource returns the collect source key ("rss:<natural id>") of a local article.
func (s *Store) RSSArticleCollectSource(articleID string) (string, error) {
	var kind, feedURL, guid string
	err := s.db.QueryRow(`SELECT f.kind, f.url, a.guid FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id WHERE a.id=?`, articleID).Scan(&kind, &feedURL, &guid)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return modcollect.CollectRSSSource(kind, feedURL, guid), nil
}

// RSSArticleForCollectSource resolves an "rss:<natural id>" collect source back to the local article ID.
func (s *Store) RSSArticleForCollectSource(src, link, title string) (string, error) {
	if !strings.HasPrefix(src, "rss:") || len(src) <= len("rss:") {
		return "", ErrNotFound
	}
	scan := func(query string, args ...any) (string, error) {
		rows, err := s.db.Query(query, args...)
		if err != nil {
			return "", err
		}
		defer rows.Close()
		for rows.Next() {
			var id, kind, feedURL, guid string
			if err := rows.Scan(&id, &kind, &feedURL, &guid); err != nil {
				return "", err
			}
			if modcollect.CollectRSSSource(kind, feedURL, guid) == src {
				return id, nil
			}
		}
		return "", rows.Err()
	}
	const sel = `SELECT a.id, f.kind, f.url, a.guid FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id`
	if link != "" || title != "" {
		id, err := scan(sel+` WHERE (?<>'' AND a.url=?) OR (?<>'' AND a.title=?)`, link, link, title, title)
		if err != nil || id != "" {
			return id, err
		}
	}
	id, err := scan(sel)
	if err != nil {
		return "", err
	}
	if id == "" {
		return "", ErrNotFound
	}
	return id, nil
}

// RSSArticleCollect builds the collect payload of a local article plus its best HTML body (snapshot).
func (s *Store) RSSArticleCollect(articleID string) (modcollect.CollectItemInput, string, error) {
	a, err := s.RSSStore().GetRSSArticle(articleID)
	if err != nil {
		if errors.Is(err, modrss.ErrNotFound) {
			return modcollect.CollectItemInput{}, "", ErrNotFound
		}
		return modcollect.CollectItemInput{}, "", err
	}
	var feedURL, guid string
	if err := s.db.QueryRow(`SELECT f.url, a.guid FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id WHERE a.id=?`, articleID).Scan(&feedURL, &guid); err != nil {
		return modcollect.CollectItemInput{}, "", err
	}
	in := RSSArticleCollectInput(*a, feedURL, guid)
	body := a.FullContent
	if len(a.Content) > len(body) {
		body = a.Content
	}
	return in, body, nil
}

// RSSArticleExcerptCollect builds a text-excerpt collect payload quoted from a local RSS article.
func (s *Store) RSSArticleExcerptCollect(articleID, content string) (modcollect.CollectItemInput, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return modcollect.CollectItemInput{}, fmt.Errorf("%w: 摘抄内容不能为空", modcollect.ErrCollectInvalid)
	}
	a, err := s.RSSStore().GetRSSArticle(articleID)
	if err != nil {
		if errors.Is(err, modrss.ErrNotFound) {
			return modcollect.CollectItemInput{}, ErrNotFound
		}
		return modcollect.CollectItemInput{}, err
	}
	var feedURL, guid string
	if err := s.db.QueryRow(`SELECT f.url, a.guid FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id WHERE a.id=?`, articleID).Scan(&feedURL, &guid); err != nil {
		return modcollect.CollectItemInput{}, err
	}
	title := strings.TrimSpace(a.TitleZh)
	if title == "" {
		title = strings.TrimSpace(a.Title)
	}
	sourceLabel := title
	if ft := strings.TrimSpace(a.FeedTitle); ft != "" {
		if sourceLabel != "" && sourceLabel != ft {
			sourceLabel = sourceLabel + " · " + ft
		} else if sourceLabel == "" {
			sourceLabel = ft
		}
	}
	if sourceLabel == "" {
		sourceLabel = "阅读"
	}
	link := a.URL
	if u, err := url.Parse(link); err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		link = ""
	}
	meta := map[string]any{}
	if a.FeedTitle != "" {
		meta["site"] = a.FeedTitle
	}
	if a.Author != "" {
		meta["author"] = a.Author
	}
	if a.PublishedAt != nil {
		meta["published_at"] = a.PublishedAt.UTC().Format(time.RFC3339)
	}
	return modcollect.CollectItemInput{
		Kind:        modcollect.CollectKindText,
		Title:       title,
		URL:         link,
		Content:     content,
		Source:      modcollect.CollectRSSSource(a.FeedKind, feedURL, guid),
		SourceLabel: sourceLabel,
		Meta:        meta,
		RandomID:    true,
	}, nil
}
