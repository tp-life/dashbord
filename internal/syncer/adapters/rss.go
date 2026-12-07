package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
)

const rssReadSyncWindow = 30 * 24 * time.Hour

// RSSAdapter syncs feeds (by natural key), reader settings, starred article snapshots, and
// 30-day read states. Regular unstarred HTML bodies and AI caches are strictly excluded.
// Read and Starred flags track independent field HLCs so A marking read + B starring never clobber each other!
type RSSAdapter struct {
	st *store.Store
}

func NewRSSAdapter(st *store.Store) *RSSAdapter {
	return &RSSAdapter{st: st}
}

func (a *RSSAdapter) Module() string { return store.SyncModRSS }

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
	return store.RSSFeedSyncID(kind, url)
}

func articleNaturalID(kind, url, guid string) string {
	return store.RSSArticleSyncID(kind, url, guid)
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
	for _, st := range states {
		st.SortAt = st.SortAt.UTC().Truncate(time.Second)
		if st.PublishedAt != nil {
			t := st.PublishedAt.UTC().Truncate(time.Second)
			st.PublishedAt = &t
		}
		raw, _ := json.Marshal(st)
		h, _ := syncer.CanonicalHash(st)
		id := articleNaturalID(st.FeedKind, st.FeedURL, st.GUID)

		// Preserve per-field HLCs if we have an existing baseline.
		fieldHLCs := map[string]string{}
		if prev, _ := a.st.GetSyncState(store.SyncModRSS, "article_state", id); prev != nil && len(prev.FieldHLCs) > 0 {
			for k, v := range prev.FieldHLCs {
				fieldHLCs[k] = v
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

func (a *RSSAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *store.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	switch rec.EntityType {
	case "settings":
		var cfg store.RSSSettings
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &cfg); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return applyStandardLWW(lwwEntitySpec{
			Module: store.SyncModRSS, EntityType: "settings", Rec: rec, Base: base, Opts: opts,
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
		return applyStandardLWW(lwwEntitySpec{
			Module: store.SyncModRSS, EntityType: "feed", Rec: rec, Base: base, Opts: opts,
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
				_, err := a.st.SyncUpsertRSSFeed(store.RSSFeed{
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

	case "article_state":
		if rec.Deleted {
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC}, nil
		}
		var rem store.RSSArticleStateSync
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

		// Merge independently for `read` and `starred`!
		merged := rem
		localArt, err := a.st.FindRSSArticleByNaturalKey(rem.FeedKind, rem.FeedURL, rem.GUID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return syncer.ApplyResult{}, err
		}

		newFieldHLCs := map[string]string{"read": remReadHLC, "starred": remStarHLC}
		if localArt != nil {
			localRead := localArt.Read
			localStar := localArt.Starred
			locReadHLC := ""
			locStarHLC := ""
			if base != nil {
				locReadHLC = base.FieldHLCs["read"]
				locStarHLC = base.FieldHLCs["starred"]
				if locReadHLC == "" {
					locReadHLC = base.BaseHLC
				}
				if locStarHLC == "" {
					locStarHLC = base.BaseHLC
				}
			}

			// Independent boolean merge: if local has never been synced (base == nil) or is dirty,
			// local `true` flags are unpushed user edits and must NOT be overwritten by a concurrent `false`!
			localUnsynced := base == nil || base.LocalDirty
			merged.Read, newFieldHLCs["read"] = mergeRSSFlag(localRead, locReadHLC, rem.Read, remReadHLC, localUnsynced)
			merged.Starred, newFieldHLCs["starred"] = mergeRSSFlag(localStar, locStarHLC, rem.Starred, remStarHLC, localUnsynced)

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
				if merged.FeedKind != store.FeedKindVideoInbox {
					merged.URL, merged.Title, merged.TitleZh, merged.Author, merged.Summary, merged.Image = "", "", "", "", "", ""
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
		// If the merge combined flags from both sides (merged != rem), keep NeedsPush=true and
		// record base_hash = rec.Hash so the Push step immediately propagates the combined state back.
		newHash, _ := syncer.CanonicalHash(merged)
		needsPush := merged.Read != rem.Read || merged.Starred != rem.Starred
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

func (a *RSSAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, _ syncer.ApplyOpts) error {
	switch entityType {
	case "settings":
		var cfg store.RSSSettings
		if err := json.Unmarshal(payload, &cfg); err != nil {
			return err
		}
		if err := a.st.SyncSaveRSSSettings(cfg); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModRSS, "settings", "rss", false)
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
			a.st.RecordSyncChange(store.SyncModRSS, "feed", entityID, true)
			return nil
		}
		var p rssFeedPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if _, err := a.st.SyncUpsertRSSFeed(store.RSSFeed{
			Kind: p.Kind, URL: p.URL, Title: p.Title, SiteURL: p.SiteURL,
			Folder: p.Folder, FullText: p.FullText, SortOrder: p.SortOrder,
		}); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModRSS, "feed", feedNaturalID(p.Kind, p.URL), false)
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
		// When local is true and remote is false with only a concurrent timestamp (not an explicit clear after seeing true),
		// check if remote is strictly causally newer or same-ms tie.
		rh, okr := syncer.ParseHLC(remoteHLC)
		lh, okl := syncer.ParseHLC(localHLC)
		if okr && okl && rh.WallMS == lh.WallMS {
			return localVal || remoteVal, remoteHLC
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
	// Restore feeds and settings first so article states can attach to their feeds.
	for _, rec := range records {
		if rec.Deleted {
			continue
		}
		switch rec.EntityType {
		case "settings":
			var cfg store.RSSSettings
			if json.Unmarshal(rec.Payload, &cfg) == nil {
				_ = a.st.SyncSaveRSSSettings(cfg)
				res.Restored++
			}
		case "feed":
			var p rssFeedPayload
			if json.Unmarshal(rec.Payload, &p) == nil {
				_, _ = a.st.SyncUpsertRSSFeed(store.RSSFeed{
					Kind: p.Kind, URL: p.URL, Title: p.Title, SiteURL: p.SiteURL,
					Folder: p.Folder, FullText: p.FullText, SortOrder: p.SortOrder,
				})
				res.Restored++
			}
		}
	}
	for _, rec := range records {
		if rec.Deleted || rec.EntityType != "article_state" {
			continue
		}
		var st store.RSSArticleStateSync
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
