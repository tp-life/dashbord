package rss

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

const rssReadSyncWindow = 30 * 24 * time.Hour

// RSSAdapter syncs feeds (by natural key), reader settings, starred article snapshots,
// view-later queue items (articles/podcasts/videos), 30-day read states, and pushed articles
// ("push_item": metadata + body of push-feed articles, which cannot be re-fetched from a source).
// Article highlights ("annotation") and subscription rules ("rule") sync by their UUID.
// API tokens used to push are machine-bound and never synced.
// Regular unstarred HTML bodies and AI caches are strictly excluded.
// Read, Starred, and Later flags track independent field HLCs so offline concurrent edits never clobber each other!
type RSSAdapter struct {
	st *Store
}

func NewRSSAdapter(st *Store) *RSSAdapter {
	return &RSSAdapter{st: st}
}

func (a *RSSAdapter) Module() string { return SyncModRSS }

type rssFeedPayload struct {
	Kind      string `json:"kind"`
	URL       string `json:"url"`
	Title     string `json:"title"`
	SiteURL   string `json:"site_url"`
	Folder    string `json:"folder"`
	FullText  string `json:"full_text"`
	SortOrder int    `json:"sort_order"`
}

func feedNaturalID(kind, url string) string {
	return RSSFeedSyncID(kind, url)
}

func articleNaturalID(kind, url, guid string) string {
	return RSSArticleSyncID(kind, url, guid)
}

func (a *RSSAdapter) ExportAll(_ context.Context, _ syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	feeds, err := a.st.ListRSSFeeds()
	if err != nil {
		return nil, err
	}
	out := make([]syncer.ChangeRecord, 0, len(feeds)+16)
	for _, f := range feeds {
		p := rssFeedPayload{
			Kind: f.Kind, URL: f.URL, Title: f.Title, SiteURL: f.SiteURL,
			Folder: f.Folder, FullText: f.FullText, SortOrder: f.SortOrder,
		}
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		out = append(out, syncer.ChangeRecord{
			EntityType: "feed",
			EntityID:   feedNaturalID(f.Kind, f.URL),
			Hash:       h,
			Payload:    raw,
		})
	}

	since := time.Now().UTC().Add(-rssReadSyncWindow)
	states, err := a.st.ListRSSArticleStatesForSync(since)
	if err != nil {
		return nil, err
	}
	exportedArtIDs := make(map[string]bool, len(states))
	appendArticleState := func(st RSSArticleStateSync) {
		st.SortAt = st.SortAt.UTC().Truncate(time.Second)
		if st.PublishedAt != nil {
			t := st.PublishedAt.UTC().Truncate(time.Second)
			st.PublishedAt = &t
		}
		if st.Later && st.LaterAt != nil {
			t := st.LaterAt.UTC().Truncate(time.Second)
			st.LaterAt = &t
		} else {
			st.LaterAt = nil
		}
		raw, _ := json.Marshal(st)
		h, _ := syncer.CanonicalHash(st)
		id := articleNaturalID(st.FeedKind, st.FeedURL, st.GUID)
		exportedArtIDs[id] = true

		// Preserve per-field HLCs only when canonical content is unchanged; when locally modified,
		// pass a marker so Engine.Push does not backfill stale pre-edit FieldHLCs over the fresh rec.HLC.
		fieldHLCs := map[string]string{}
		if prev, _ := a.st.wb.GetSyncState(SyncModRSS, "article_state", id); prev != nil {
			if prev.BaseHash == h && len(prev.FieldHLCs) > 0 {
				for k, v := range prev.FieldHLCs {
					fieldHLCs[k] = v
				}
			} else if prev.BaseHash != h {
				fieldHLCs["_updated"] = "1"
			}
		}
		out = append(out, syncer.ChangeRecord{
			EntityType: "article_state",
			EntityID:   id,
			FieldHLCs:  fieldHLCs,
			Hash:       h,
			Payload:    raw,
		})
	}
	for _, st := range states {
		appendArticleState(st)
	}
	// If a previously-synced article still exists locally (feed not deleted) but had its later/starred/read
	// flags cleared back to false, export its cleared state so remote devices clear it too.
	if tracked, err := a.st.wb.ListSyncStates(SyncModRSS); err == nil {
		missing := map[string]bool{}
		for _, s := range tracked {
			if s.EntityType == "article_state" && !s.Deleted && !exportedArtIDs[s.EntityID] {
				missing[s.EntityID] = true
			}
		}
		if len(missing) > 0 {
			if cleared, err := a.st.ListClearedRSSArticleStatesForSync(missing); err == nil {
				for _, st := range cleared {
					appendArticleState(st)
				}
			}
		}
	}

	pushed, err := a.st.ListPushItemsForSync()
	if err != nil {
		return nil, err
	}
	for _, p := range pushed {
		raw, h := marshalAndHash(p)
		out = append(out, syncer.ChangeRecord{
			EntityType: "push_item",
			EntityID:   articleNaturalID(FeedKindPush, p.FeedURL, p.GUID),
			Hash:       h,
			Payload:    raw,
		})
	}

	anns, err := a.st.ListRSSAnnotationsForSync()
	if err != nil {
		return nil, err
	}
	for _, x := range anns {
		raw, h := marshalAndHash(RSSAnnotationSyncFrom(x))
		out = append(out, syncer.ChangeRecord{EntityType: "annotation", EntityID: x.ID, Hash: h, Payload: raw})
	}
	rules, err := a.st.ListRSSRules()
	if err != nil {
		return nil, err
	}
	for _, x := range rules {
		raw, h := marshalAndHash(RSSRuleSyncFrom(x))
		out = append(out, syncer.ChangeRecord{EntityType: "rule", EntityID: x.ID, Hash: h, Payload: raw})
	}

	if cfg, err := a.st.GetRSSSettings(); err == nil {
		raw, _ := json.Marshal(cfg)
		h, _ := syncer.CanonicalHash(cfg)
		out = append(out, syncer.ChangeRecord{
			EntityType: "settings",
			EntityID:   "rss",
			Hash:       h,
			Payload:    raw,
		})
	}
	return out, nil
}

func (a *RSSAdapter) ExportEntity(_ context.Context, entityType, entityID string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	all, err := a.ExportAll(context.Background(), opts)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if all[i].EntityType == entityType && all[i].EntityID == entityID {
			return &all[i], nil
		}
	}
	return nil, nil
}

func (a *RSSAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	switch rec.EntityType {
	case "annotation":
		var p RSSAnnotationSync
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		label := func(exact string) string { return "文章划线「" + shortLabel(exact) + "」" }
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModRSS, EntityType: rec.EntityType, Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetRSSAnnotation(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				raw, h := marshalAndHash(RSSAnnotationSyncFrom(*cur))
				return true, h, raw, label(cur.Exact), nil
			},
			RemoteLabel: func() string { return label(p.Exact) },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertRSSAnnotation(rec.EntityID, p)
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteRSSAnnotation(rec.EntityID) },
		})
	case "rule":
		var p RSSRuleSync
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		label := func(pattern string) string { return "订阅规则「" + shortLabel(pattern) + "」" }
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModRSS, EntityType: rec.EntityType, Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetRSSRule(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				raw, h := marshalAndHash(RSSRuleSyncFrom(*cur))
				return true, h, raw, label(cur.Pattern), nil
			},
			RemoteLabel: func() string { return label(p.Pattern) },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertRSSRule(rec.EntityID, p)
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteRSSRule(rec.EntityID) },
		})
	case "settings":
		var cfg RSSSettings
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &cfg); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModRSS, EntityType: "settings", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetRSSSettings()
				if err != nil {
					return false, "", nil, "阅读设置", nil
				}
				raw, h := marshalAndHash(cur)
				return true, h, raw, "阅读设置", nil
			},
			RemoteLabel: func() string { return "阅读设置" },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncSaveRSSSettings(cfg)
				return err == nil, err
			},
		})

	case "feed":
		var p rssFeedPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModRSS, EntityType: "feed", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				feeds, err := a.st.ListRSSFeeds()
				if err != nil {
					return false, "", nil, "", err
				}
				for _, f := range feeds {
					if feedNaturalID(f.Kind, f.URL) == rec.EntityID {
						lp := rssFeedPayload{
							Kind: f.Kind, URL: f.URL, Title: f.Title, SiteURL: f.SiteURL,
							Folder: f.Folder, FullText: f.FullText, SortOrder: f.SortOrder,
						}
						raw, h := marshalAndHash(lp)
						lbl := f.Title
						if lbl == "" {
							lbl = f.URL
						}
						return true, h, raw, lbl, nil
					}
				}
				return false, "", nil, "", nil
			},
			RemoteLabel: func() string {
				if p.Title != "" {
					return p.Title
				}
				return p.URL
			},
			ApplyRemote: func() (bool, error) {
				_, err := a.st.SyncUpsertRSSFeed(RSSFeed{
					Kind: p.Kind, URL: p.URL, Title: p.Title, SiteURL: p.SiteURL,
					Folder: p.Folder, FullText: p.FullText, SortOrder: p.SortOrder,
				})
				return err == nil, err
			},
			DeleteLocal: func() error {
				if feeds, err := a.st.ListRSSFeeds(); err == nil {
					for _, f := range feeds {
						if feedNaturalID(f.Kind, f.URL) == rec.EntityID {
							return a.st.SyncDeleteRSSFeedByNaturalKey(f.Kind, f.URL)
						}
					}
				}
				return nil
			},
		})

	case "push_item":
		var p PushItemSync
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		var local *PushItemSync
		if rec.Deleted {
			local = a.findPushItem(rec.EntityID) // a tombstone carries no payload
		} else {
			local, _ = a.st.FindPushItemForSync(p.FeedURL, p.GUID)
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModRSS, EntityType: "push_item", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				if local == nil {
					return false, "", nil, "", nil
				}
				raw, h := marshalAndHash(*local)
				return true, h, raw, local.Title, nil
			},
			RemoteLabel: func() string { return p.Title },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertPushItem(p)
				return err == nil, err
			},
			DeleteLocal: func() error {
				if local == nil {
					return nil
				}
				return a.st.SyncDeletePushItem(local.FeedURL, local.GUID)
			},
		})

	case "article_state":
		if rec.Deleted {
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC}, nil
		}
		var rem RSSArticleStateSync
		if err := json.Unmarshal(rec.Payload, &rem); err != nil {
			return syncer.ApplyResult{}, err
		}
		remReadHLC := rec.HLC
		if v := rec.FieldHLCs["read"]; v != "" {
			remReadHLC = v
		}
		remStarHLC := rec.HLC
		if v := rec.FieldHLCs["starred"]; v != "" {
			remStarHLC = v
		}
		remLaterHLC := rec.HLC
		if v := rec.FieldHLCs["later"]; v != "" {
			remLaterHLC = v
		}

		// Merge independently for `read`, `starred`, and `later`!
		merged := rem
		localArt, err := a.st.FindRSSArticleByNaturalKey(rem.FeedKind, rem.FeedURL, rem.GUID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return syncer.ApplyResult{}, err
		}

		newFieldHLCs := map[string]string{"read": remReadHLC, "starred": remStarHLC, "later": remLaterHLC}
		if localArt != nil {
			localRead := localArt.Read
			localStar := localArt.Starred
			localLater := localArt.Later
			locReadHLC := ""
			locStarHLC := ""
			locLaterHLC := ""
			if base != nil {
				locReadHLC = base.FieldHLCs["read"]
				locStarHLC = base.FieldHLCs["starred"]
				locLaterHLC = base.FieldHLCs["later"]
				if locReadHLC == "" {
					locReadHLC = base.BaseHLC
				}
				if locStarHLC == "" {
					locStarHLC = base.BaseHLC
				}
				if locLaterHLC == "" {
					locLaterHLC = base.BaseHLC
				}
			}

			// Independent boolean merge: if local has never been synced (base == nil) or is dirty,
			// local `true` flags are unpushed user edits and must NOT be overwritten by a concurrent `false`!
			localUnsynced := base == nil || base.LocalDirty
			merged.Read, newFieldHLCs["read"] = mergeRSSFlag(localRead, locReadHLC, rem.Read, remReadHLC, localUnsynced)
			merged.Starred, newFieldHLCs["starred"] = mergeRSSFlag(localStar, locStarHLC, rem.Starred, remStarHLC, localUnsynced)
			merged.Later, newFieldHLCs["later"] = mergeRSSFlag(localLater, locLaterHLC, rem.Later, remLaterHLC, localUnsynced)

			if merged.Later {
				if merged.LaterAt == nil && localArt.LaterAt != nil {
					t := localArt.LaterAt.UTC().Truncate(time.Second)
					merged.LaterAt = &t
				}
				// Ensure metadata/media URLs survive when remote only updated another flag (e.g. read).
				if merged.URL == "" {
					merged.URL = localArt.URL
				}
				if merged.Title == "" {
					merged.Title = localArt.Title
				}
				if merged.TitleZh == "" {
					merged.TitleZh = localArt.TitleZh
				}
				if merged.Author == "" {
					merged.Author = localArt.Author
				}
				if merged.Summary == "" {
					merged.Summary = localArt.Summary
				}
				if merged.Image == "" {
					merged.Image = localArt.Image
				}
				if merged.Audio == "" {
					merged.Audio = localArt.Audio
				}
				if merged.MediaKind == "" {
					merged.MediaKind = localArt.MediaKind
				}
				if merged.VideoID == "" {
					merged.VideoID = localArt.VideoID
				}
				if merged.DurationS == 0 {
					merged.DurationS = localArt.DurationS
				}
			} else {
				merged.LaterAt = nil
			}

			// Preserve starred snapshot content if merged is starred.
			if merged.Starred && merged.Content == "" && merged.FullContent == "" {
				if c, f, ok := a.st.GetRSSStarredSnapshot(localArt.ID); ok {
					merged.Content, merged.FullContent = c, f
				} else if fullArt, err := a.st.GetRSSArticle(localArt.ID); err == nil {
					merged.Content, merged.FullContent = fullArt.Content, fullArt.FullContent
				}
			}
			if !merged.Starred {
				merged.Content, merged.FullContent = "", ""
				if !merged.Later && merged.FeedKind != FeedKindVideoInbox {
					merged.URL, merged.Title, merged.TitleZh, merged.Author, merged.Summary, merged.Image, merged.Audio = "", "", "", "", "", "", ""
				}
			}
		}

		if err := a.st.SyncUpsertRSSArticleState(merged); err != nil {
			return syncer.ApplyResult{}, err
		}
		merged.SortAt = merged.SortAt.UTC().Truncate(time.Second)
		if merged.PublishedAt != nil {
			t := merged.PublishedAt.UTC().Truncate(time.Second)
			merged.PublishedAt = &t
		}
		if merged.Later && merged.LaterAt != nil {
			t := merged.LaterAt.UTC().Truncate(time.Second)
			merged.LaterAt = &t
		} else {
			merged.LaterAt = nil
		}
		// If the merge combined flags from both sides (merged != rem), keep NeedsPush=true and
		// record base_hash = rec.Hash so the Push step immediately propagates the combined state back.
		newHash, _ := syncer.CanonicalHash(merged)
		needsPush := merged.Read != rem.Read || merged.Starred != rem.Starred || merged.Later != rem.Later
		if needsPush {
			newHash = rec.Hash
		}
		bestHLC := rec.HLC
		if base != nil && syncer.CompareHLC(base.BaseHLC, bestHLC) > 0 {
			bestHLC = base.BaseHLC
		}
		return syncer.ApplyResult{
			Applied:      true,
			NeedsPush:    needsPush,
			NewHash:      newHash,
			NewHLC:       bestHLC,
			NewFieldHLCs: newFieldHLCs,
			NotifyChange: true,
		}, nil
	}
	return syncer.ApplyResult{Applied: false}, nil
}

func shortLabel(s string) string {
	if r := []rune(s); len(r) > 20 {
		return string(r[:20]) + "…"
	}
	return s
}

// writeReadingEntity stores an annotation or rule payload without emitting to the outbox.
func (a *RSSAdapter) writeReadingEntity(entityType, entityID string, payload json.RawMessage) error {
	if entityType == "rule" {
		var p RSSRuleSync
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		return a.st.SyncUpsertRSSRule(entityID, p)
	}
	var p RSSAnnotationSync
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	return a.st.SyncUpsertRSSAnnotation(entityID, p)
}

func (a *RSSAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, _ syncer.ApplyOpts) error {
	switch entityType {
	case "annotation", "rule":
		var err error
		switch {
		case !deleted:
			err = a.writeReadingEntity(entityType, entityID, payload)
		case entityType == "rule":
			err = a.st.SyncDeleteRSSRule(entityID)
		default:
			err = a.st.SyncDeleteRSSAnnotation(entityID)
		}
		if err != nil {
			return err
		}
		a.st.recordSyncChange(entityType, entityID, deleted)
		return nil
	case "settings":
		var cfg RSSSettings
		if err := json.Unmarshal(payload, &cfg); err != nil {
			return err
		}
		if err := a.st.SyncSaveRSSSettings(cfg); err != nil {
			return err
		}
		a.st.recordSyncChange("settings", "rss", false)
		return nil
	case "push_item":
		if deleted {
			if local := a.findPushItem(entityID); local != nil {
				_ = a.st.SyncDeletePushItem(local.FeedURL, local.GUID)
			}
			a.st.recordSyncChange("push_item", entityID, true)
			return nil
		}
		var p PushItemSync
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertPushItem(p); err != nil {
			return err
		}
		a.st.recordSyncChange("push_item", articleNaturalID(FeedKindPush, p.FeedURL, p.GUID), false)
		return nil
	case "feed":
		if deleted {
			if feeds, err := a.st.ListRSSFeeds(); err == nil {
				for _, f := range feeds {
					if feedNaturalID(f.Kind, f.URL) == entityID {
						_ = a.st.SyncDeleteRSSFeedByNaturalKey(f.Kind, f.URL)
						break
					}
				}
			}
			a.st.recordSyncChange("feed", entityID, true)
			return nil
		}
		var p rssFeedPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if _, err := a.st.SyncUpsertRSSFeed(RSSFeed{
			Kind: p.Kind, URL: p.URL, Title: p.Title, SiteURL: p.SiteURL,
			Folder: p.Folder, FullText: p.FullText, SortOrder: p.SortOrder,
		}); err != nil {
			return err
		}
		a.st.recordSyncChange("feed", feedNaturalID(p.Kind, p.URL), false)
		return nil
	}
	return nil
}

// mergeRSSFlag merges a boolean flag with independent HLCs.
// Crucially, if one device set the flag true locally while offline (localDirty) and remote still has false
// (because remote only changed the *other* flag), `true` is preserved!
func mergeRSSFlag(localVal bool, localHLC string, remoteVal bool, remoteHLC string, localDirty bool) (bool, string) {
	if localVal == remoteVal {
		if syncer.CompareHLC(remoteHLC, localHLC) >= 0 {
			return remoteVal, remoteHLC
		}
		return localVal, localHLC
	}
	if localDirty && localVal && !remoteVal {
		// Local flipped this flag true concurrently while remote updated the other flag.
		if syncer.CompareHLC(remoteHLC, localHLC) > 0 {
			return true, remoteHLC
		}
		return true, localHLC
	}
	cmp := syncer.CompareHLC(remoteHLC, localHLC)
	if cmp > 0 {
		// When both sides edited concurrently in the same millisecond, prefer true to avoid losing a flag.
		if localDirty {
			rh, okr := syncer.ParseHLC(remoteHLC)
			lh, okl := syncer.ParseHLC(localHLC)
			if okr && okl && rh.WallMS == lh.WallMS {
				return localVal || remoteVal, remoteHLC
			}
		}
		return remoteVal, remoteHLC
	}
	if cmp < 0 {
		return localVal, localHLC
	}
	// Exact tie: true wins.
	return localVal || remoteVal, remoteHLC
}

func (a *RSSAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, _ syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	keepFeeds := map[string]bool{}
	keepPush := map[string]bool{}
	keepAnns := map[string]bool{}
	keepRules := map[string]bool{}
	for _, rec := range records {
		if rec.Deleted {
			continue
		}
		switch rec.EntityType {
		case "feed":
			keepFeeds[rec.EntityID] = true
		case "push_item":
			keepPush[rec.EntityID] = true
		case "annotation":
			keepAnns[rec.EntityID] = true
		case "rule":
			keepRules[rec.EntityID] = true
		}
	}
	if rules, err := a.st.ListRSSRules(); err == nil {
		for _, ru := range rules {
			if !keepRules[ru.ID] {
				_ = a.st.SyncDeleteRSSRule(ru.ID)
			}
		}
	}
	if anns, err := a.st.ListRSSAnnotationsForSync(); err == nil {
		for _, an := range anns {
			if !keepAnns[an.ID] {
				_ = a.st.SyncDeleteRSSAnnotation(an.ID)
			}
		}
	}
	if items, err := a.st.ListPushItemsForSync(); err == nil {
		for _, it := range items {
			if !keepPush[articleNaturalID(FeedKindPush, it.FeedURL, it.GUID)] {
				_ = a.st.SyncDeletePushItem(it.FeedURL, it.GUID)
			}
		}
	}
	if feeds, err := a.st.ListRSSFeeds(); err == nil {
		for _, f := range feeds {
			if !keepFeeds[feedNaturalID(f.Kind, f.URL)] {
				_ = a.st.SyncDeleteRSSFeedByNaturalKey(f.Kind, f.URL)
			}
		}
	}
	// Restore feeds and settings first so article states can attach to their feeds.
	for _, rec := range records {
		if rec.Deleted {
			continue
		}
		switch rec.EntityType {
		case "settings":
			var cfg RSSSettings
			if json.Unmarshal(rec.Payload, &cfg) == nil {
				_ = a.st.SyncSaveRSSSettings(cfg)
				res.Restored++
			}
		case "feed":
			var p rssFeedPayload
			if json.Unmarshal(rec.Payload, &p) == nil {
				_, _ = a.st.SyncUpsertRSSFeed(RSSFeed{
					Kind: p.Kind, URL: p.URL, Title: p.Title, SiteURL: p.SiteURL,
					Folder: p.Folder, FullText: p.FullText, SortOrder: p.SortOrder,
				})
				res.Restored++
			}
		}
	}
	// Pushed articles next (bodies + metadata), so article states attach to complete rows.
	for _, rec := range records {
		if rec.Deleted || rec.EntityType != "push_item" {
			continue
		}
		var p PushItemSync
		if json.Unmarshal(rec.Payload, &p) == nil && a.st.SyncUpsertPushItem(p) == nil {
			res.Restored++
		} else {
			res.Skipped++
		}
	}
	for _, rec := range records {
		if rec.Deleted || (rec.EntityType != "annotation" && rec.EntityType != "rule") {
			continue
		}
		if err := a.writeReadingEntity(rec.EntityType, rec.EntityID, rec.Payload); err != nil {
			res.Skipped++
			res.Warnings = append(res.Warnings, rec.EntityType+"/"+rec.EntityID+": "+err.Error())
			continue
		}
		res.Restored++
	}
	for _, rec := range records {
		if rec.Deleted || rec.EntityType != "article_state" {
			continue
		}
		var st RSSArticleStateSync
		if json.Unmarshal(rec.Payload, &st) == nil {
			if err := a.st.SyncUpsertRSSArticleState(st); err == nil {
				res.Restored++
			} else {
				res.Skipped++
			}
		}
	}
	return res, nil
}

// findPushItem returns the local pushed article whose natural sync ID is entityID.
func (a *RSSAdapter) findPushItem(entityID string) *PushItemSync {
	p, err := a.st.FindPushItemBySyncID(entityID)
	if err != nil {
		return nil
	}
	return p
}

func marshalAndHash(v any) (json.RawMessage, string) {
	raw, _ := json.Marshal(v)
	h, _ := syncer.CanonicalHash(v)
	return raw, h
}
