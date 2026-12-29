package main

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"

	"dashbord/internal/store"
	assetsmod "dashbord/modules/assets"
	booksmod "dashbord/modules/books"
	"dashbord/modules/codelab"
	collectmod "dashbord/modules/collect"
	"dashbord/modules/deploy"
	"dashbord/modules/devtools"
	frpmod "dashbord/modules/frp"
	githubmod "dashbord/modules/github"
	"dashbord/modules/hostkit/cmdkit"
	"dashbord/modules/hot"
	"dashbord/modules/localsvc"
	"dashbord/modules/notes"
	"dashbord/modules/practice"
	"dashbord/modules/projects"
	"dashbord/modules/push"
	"dashbord/modules/rss"
	"dashbord/modules/schedule"
	"dashbord/modules/warnings"
)

// One schema source for module tables (docs/plans/host-assembly.md B5.1): the flagship's legacy DDL
// (store.Open, frozen at schema 29) must build exactly what the modules' v1 Migrations() build, so
// the kernel can take over from v2 on. Data tables are compared in dashbord.db, the modules'
// CacheUpSQL tables in cache.db.

// hostMainTables are dashbord.db tables no module migrates: the host's and the kernel's own.
var hostMainTables = []string{
	// 冻结的 schema 29 仍保有退役模块的三个存档表，只用于授权导出，不再登记运行模块。
	"market_watchlist", "market_note_links", "market_alerts",
	"_module_schema_versions", "activity", "activity_events", "api_tokens", "app_settings", "connectors",
	"dynamic_connector_local", "dynamic_connectors", "git_accounts", "idempotency_keys", "module_blobs",
	"module_records", "module_records_fts", "module_records_fts_config", "module_records_fts_content",
	"module_records_fts_data", "module_records_fts_docsize", "module_records_fts_idx", "plugin_kv",
	"plugin_schedule_items", "plugins", "reading_chats", "ssh_keys", "sync_conflicts", "sync_cursors",
	"sync_outbox", "sync_state",
}

// hostCacheTables are cache.db tables no module migrates.
var hostCacheTables = []string{
	"automation_runs", "copilot_messages", "copilot_sessions",
	"entity_refs", "entity_refs_meta", "mcp_audit_logs", "morning_briefings", "schedule_holidays",
}

// renamedTables are module tables the flagship keeps under another name through a store override
// (rss.Store.ChatsTable): the 书架 / 阅读 chats share the host's per-device reading_chats.
var renamedTables = map[string]string{"rss_chats": "reading_chats"}

func flagshipMigrators(t *testing.T, st *store.Store) map[string][]module.Migration {
	t.Helper()
	wb, err := st.WorkbenchStore()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	localMod, err := localsvc.NewWithStore(st.LocalServicesStore(), filepath.Join(dir, "local"))
	if err != nil {
		t.Fatal(err)
	}
	mods := []module.Module{
		warnings.NewWithStore(st.WarningsStore()), projects.NewWithStore(st.ProjectsStore()),
		deploy.NewServer(st.DeployRecords(), nil), localMod, schedule.New(wb, nil, nil),
		notes.NewWithStore(notes.NewStore(wb), filepath.Join(dir, "notes-assets")), rss.NewWithStore(st.RSSStore()),
		hot.NewWithStore(st.HotStore()),
		practice.NewWithStore(st.PracticeStore(), dir), codelab.New(wb, dir),
		devtools.NewWithStore(st.DevtoolsStore()), githubmod.NewWithStore(st.GitHubStore()),
		collectmod.NewWithStore(st.CollectStore(), dir), assetsmod.NewWithStore(st.AssetsStore(), dir),
		booksmod.NewWithStore(st.BooksStore(), dir),
		frpmod.NewWithStore(st.FrpStore(), cmdkit.NewExecRunner(nil), nil, dir),
		push.New(wb, nil, ""),
	}
	out := map[string][]module.Migration{}
	for _, m := range mods {
		if mg, ok := m.(module.Migrator); ok {
			out[m.ID()] = mg.Migrations()
		}
	}
	return out
}

// schemaObjects describes every table (columns, foreign keys), index (columns, unique, partial) and
// trigger of db, keyed "table x" / "index x" / "trigger x", with the table each belongs to.
func schemaObjects(t *testing.T, db *sql.DB) (desc map[string]string, owner map[string]string) {
	t.Helper()
	desc, owner = map[string]string{}, map[string]string{}
	rows, err := db.Query(`SELECT type, name, tbl_name FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' AND type IN ('table','index','trigger')`)
	if err != nil {
		t.Fatal(err)
	}
	type obj struct{ typ, name, tbl string }
	var objs []obj
	for rows.Next() {
		var o obj
		if err := rows.Scan(&o.typ, &o.name, &o.tbl); err != nil {
			t.Fatal(err)
		}
		objs = append(objs, o)
	}
	rows.Close()
	query := func(q string, scan func(*sql.Rows) string) []string {
		r, err := db.Query(q)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		defer r.Close()
		var out []string
		for r.Next() {
			if s := scan(r); s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	for _, o := range objs {
		var parts []string
		switch o.typ {
		case "table":
			parts = query(fmt.Sprintf(`PRAGMA table_info(%q)`, o.name), func(r *sql.Rows) string {
				var cid, nn, pk int
				var name, typ string
				var def sql.NullString
				_ = r.Scan(&cid, &name, &typ, &nn, &def, &pk)
				return fmt.Sprintf("col %s %s notnull=%d default=%s pk=%d", name, strings.ToUpper(typ), nn, def.String, pk)
			})
			parts = append(parts, query(fmt.Sprintf(`PRAGMA foreign_key_list(%q)`, o.name), func(r *sql.Rows) string {
				var id, seq int
				var tbl, from, to, upd, del, match string
				_ = r.Scan(&id, &seq, &tbl, &from, &to, &upd, &del, &match)
				return fmt.Sprintf("fk %s -> %s.%s on delete %s", from, renamedOrSelf(tbl), to, del)
			})...)
		case "index":
			cols := query(fmt.Sprintf(`PRAGMA index_xinfo(%q)`, o.name), func(r *sql.Rows) string {
				var seq, cid, desc, key int
				var name sql.NullString
				var coll string
				_ = r.Scan(&seq, &cid, &name, &desc, &coll, &key)
				if key != 1 {
					return ""
				}
				return fmt.Sprintf("%s desc=%d", name.String, desc)
			})
			var unique, partial int
			_ = db.QueryRow(`SELECT "unique", partial FROM pragma_index_list(?) WHERE name = ?`, o.tbl, o.name).Scan(&unique, &partial)
			parts = []string{fmt.Sprintf("(%s) unique=%d partial=%d", strings.Join(cols, ", "), unique, partial)}
		case "trigger":
			parts = []string{"trigger"}
		}
		sort.Strings(parts)
		key := o.typ + " " + o.name
		desc[key], owner[key] = strings.Join(parts, "\n"), o.tbl
	}
	return desc, owner
}

func renamedOrSelf(tbl string) string {
	if to, ok := renamedTables[tbl]; ok {
		return to
	}
	return tbl
}

func TestModuleMigrationsMatchFlagshipSchema(t *testing.T) {
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	fs, err := store.Open(filepath.Join(dir, "dashbord.db"), cip)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	migs := flagshipMigrators(t, fs)

	// Every module with migrations is in the v1 baseline, under its real module ID.
	var ids []string
	for id := range migs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	baseline := append([]string(nil), store.BuiltinLegacyModuleIDs...)
	sort.Strings(baseline)
	if strings.Join(ids, ",") != strings.Join(baseline, ",") {
		t.Fatalf("store.BuiltinLegacyModuleIDs = %v, modules with Migrations() = %v", baseline, ids)
	}
	for id, m := range migs {
		if len(m) != 1 || m[0].Version != 1 {
			// A v2 is fine (the kernel runs it); it just is not part of the frozen flagship DDL.
			t.Logf("module %s has migrations past v1: only v1 is compared", id)
		}
	}

	// What each module's v1 builds on its own: data tables in main, CacheUpSQL tables in cache.
	modMain, modMainOwner := map[string]string{}, map[string]string{}
	modCache, modCacheOwner := map[string]string{}, map[string]string{}
	for _, id := range ids {
		mainDB, err := wbstore.Open(filepath.Join(dir, id+".db"), cip)
		if err != nil {
			t.Fatal(err)
		}
		cacheDB, err := wbstore.Open(filepath.Join(dir, id+"-cache.db"), cip)
		if err != nil {
			t.Fatal(err)
		}
		beforeMain, _ := schemaObjects(t, mainDB.DB())
		beforeCache, _ := schemaObjects(t, cacheDB.DB())
		wb, err := wbstore.Wrap(mainDB.DB(), cip, wbstore.WithCacheDB(cacheDB.DB()))
		if err != nil {
			t.Fatal(err)
		}
		if err := wb.MigrateModule(id, migs[id][:1]); err != nil {
			t.Fatalf("migrate %s: %v", id, err)
		}
		collect := func(db *sql.DB, before map[string]string, into, owners map[string]string) {
			desc, owner := schemaObjects(t, db)
			for k, v := range desc {
				if _, ok := before[k]; ok || owner[k] == "_module_schema_versions" {
					continue
				}
				if prev, dup := owners[k]; dup {
					t.Fatalf("%s is created by two modules (%s and %s)", k, prev, id)
				}
				tbl := renamedOrSelf(owner[k])
				if strings.HasPrefix(k, "table ") {
					k = "table " + tbl
				}
				into[k], owners[k] = v, tbl
			}
		}
		collect(mainDB.DB(), beforeMain, modMain, modMainOwner)
		collect(cacheDB.DB(), beforeCache, modCache, modCacheOwner)
		_ = mainDB.Close()
		_ = cacheDB.Close()
	}

	fwb, err := fs.WorkbenchStore()
	if err != nil {
		t.Fatal(err)
	}
	compare := func(where string, mod, modOwner map[string]string, db *sql.DB, hostOnly []string) {
		flag, flagOwner := schemaObjects(t, db)
		var problems []string
		for k, v := range mod {
			got, ok := flag[k]
			switch {
			case !ok:
				problems = append(problems, fmt.Sprintf("%s: %s is missing in the flagship", where, k))
			case got != v:
				problems = append(problems, fmt.Sprintf("%s: %s differs\n  module:   %s\n  flagship: %s", where, k, strings.ReplaceAll(v, "\n", "; "), strings.ReplaceAll(got, "\n", "; ")))
			}
		}
		host := map[string]bool{}
		for _, tbl := range hostOnly {
			host[tbl] = true
		}
		modTables := map[string]bool{}
		for _, tbl := range modOwner {
			modTables[tbl] = true
		}
		seenHost := map[string]bool{}
		for k := range flag {
			tbl := flagOwner[k]
			if host[tbl] {
				seenHost[tbl] = true
				continue
			}
			if _, ok := mod[k]; !ok {
				if modTables[tbl] {
					problems = append(problems, fmt.Sprintf("%s: %s exists only in the flagship DDL (put it in the module's migration)", where, k))
				} else {
					problems = append(problems, fmt.Sprintf("%s: %s belongs to no module and is not a listed host table", where, k))
				}
			}
		}
		for _, tbl := range hostOnly {
			if !seenHost[tbl] {
				problems = append(problems, fmt.Sprintf("%s: listed host table %s does not exist", where, tbl))
			}
		}
		sort.Strings(problems)
		for _, p := range problems {
			t.Error(p)
		}
	}
	compare("dashbord.db", modMain, modMainOwner, fwb.DB(), hostMainTables)
	compare("cache.db", modCache, modCacheOwner, fwb.CacheDB(), hostCacheTables)
}
