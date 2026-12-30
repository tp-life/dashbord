// 本文件负责宿主代理配置的便携导出、待确认合入与恢复。连接参数留在本机。
package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"dashbord/internal/events"
	"dashbord/internal/store"
	"github.com/tp-life/workbench/syncer"

	"go.yaml.in/yaml/v3"
)

// ProxydClient abstracts the proxyd YAML export/preview/import API (implemented by *proxyd.Integration).
type ProxydClient interface {
	ExportConfigYAML(ctx context.Context) (yamlText string, digest string, err error)
	PreviewImportYAML(ctx context.Context, yamlText string) (map[string]any, error)
	ImportConfigYAML(ctx context.Context, yamlText, digest string) (map[string]any, error)
}

const proxydPendingConflictID = "proxyd-pending-sync"

// proxydProxyKeys are the ONLY top-level YAML keys synced by the proxyd adapter.
// Local daemon fields (api-listen, api-secret, tun, system-proxy, allow-lan, ports, remote keyfile, etc.)
// are strictly excluded and preserved untouched on every machine.
var proxydProxyKeys = []string{
	"subscriptions",
	"proxies",
	"manual_nodes",
	"manual-nodes",
	"proxy-groups",
	"proxy_groups",
	"rules",
	"rule-providers",
	"rule_providers",
	"rule-urls",
	"rule_urls",
	"adblock",
}

// ProxydAdapter syncs only the portable proxy subset of proxyd configuration split into
// sub-collection entities with canonical hashing (zero YAML re-serialization ping-pong).
type ProxydAdapter struct {
	st     *store.Store
	client ProxydClient

	mu sync.Mutex
}

func NewProxydAdapter(st *store.Store, client ProxydClient) *ProxydAdapter {
	return &ProxydAdapter{st: st, client: client}
}

func (a *ProxydAdapter) Module() string { return store.SyncModProxyd }

// proxydCredentialSections carry subscription auth URLs or node passwords/UUIDs/private keys and
// are only exported/applied when opts.IncludeCredentials is true.
var proxydCredentialSections = map[string]bool{
	"subscriptions": true,
	"proxies":       true,
	"manual_nodes":  true,
	"manual-nodes":  true,
}

func isProxydCredentialRecord(rec syncer.ChangeRecord) bool {
	if rec.EntityType == "section_item" {
		sec, _, ok := strings.Cut(rec.EntityID, ":")
		return ok && proxydCredentialSections[sec]
	}
	if rec.EntityType == "section" {
		return proxydCredentialSections[rec.EntityID]
	}
	return false
}

// extractProxyEntities parses proxyd YAML into canonical sub-collection ChangeRecords.
// When includeCredentials is false, credential-bearing sections (subscriptions/proxies/manual_nodes)
// are omitted so subscription tokens and node secrets are never uploaded.
func extractProxyEntities(yamlText string, includeCredentials bool) ([]syncer.ChangeRecord, error) {
	if strings.TrimSpace(yamlText) == "" {
		return nil, nil
	}
	var root map[string]any
	if err := yaml.Unmarshal([]byte(yamlText), &root); err != nil {
		return nil, fmt.Errorf("解析 proxyd YAML 失败: %w", err)
	}
	if root == nil {
		return nil, nil
	}

	var out []syncer.ChangeRecord
	for _, key := range proxydProxyKeys {
		if !includeCredentials && proxydCredentialSections[key] {
			continue
		}
		val, ok := root[key]
		if !ok || val == nil {
			continue
		}
		norm := normalizeYAMLValue(val)
		switch key {
		case "subscriptions", "proxies", "manual_nodes", "manual-nodes", "proxy-groups", "proxy_groups":
			if list, ok := norm.([]any); ok {
				for idx, item := range list {
					name := extractItemKey(item, idx)
					raw, _ := json.Marshal(map[string]any{"section": key, "item": item})
					h, _ := syncer.CanonicalHash(map[string]any{"section": key, "item": item})
					out = append(out, syncer.ChangeRecord{
						EntityType: "section_item",
						EntityID:   key + ":" + name,
						Hash:       h,
						Payload:    raw,
					})
				}
				continue
			}
		}
		raw, _ := json.Marshal(map[string]any{"section": key, "value": norm})
		h, _ := syncer.CanonicalHash(map[string]any{"section": key, "value": norm})
		out = append(out, syncer.ChangeRecord{
			EntityType: "section",
			EntityID:   key,
			Hash:       h,
			Payload:    raw,
		})
	}

	// Extract tailscale_compat.control_hosts (or tailscale-compat.control-hosts) as a sorted set.
	if hosts := extractControlHosts(root); len(hosts) > 0 {
		raw, _ := json.Marshal(map[string]any{"control_hosts": hosts})
		h, _ := syncer.CanonicalHash(map[string]any{"control_hosts": hosts})
		out = append(out, syncer.ChangeRecord{
			EntityType: "control_hosts",
			EntityID:   "tailscale_compat",
			Hash:       h,
			Payload:    raw,
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].EntityType != out[j].EntityType {
			return out[i].EntityType < out[j].EntityType
		}
		return out[i].EntityID < out[j].EntityID
	})
	return out, nil
}

func extractItemKey(item any, idx int) string {
	if m, ok := item.(map[string]any); ok {
		for _, k := range []string{"name", "id", "url"} {
			if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return fmt.Sprintf("idx-%d", idx)
}

func extractControlHosts(root map[string]any) []string {
	for _, topKey := range []string{"tailscale_compat", "tailscale-compat"} {
		sub, ok := normalizeYAMLValue(root[topKey]).(map[string]any)
		if !ok {
			continue
		}
		for _, subKey := range []string{"control_hosts", "control-hosts"} {
			list, ok := sub[subKey].([]any)
			if !ok {
				continue
			}
			set := map[string]bool{}
			for _, it := range list {
				if s, ok := it.(string); ok {
					s = strings.TrimSpace(s)
					if s != "" {
						set[s] = true
					}
				}
			}
			out := make([]string, 0, len(set))
			for s := range set {
				out = append(out, s)
			}
			sort.Strings(out)
			return out
		}
	}
	return nil
}

// normalizeYAMLValue converts YAML decoded values into JSON-safe canonical Go types.
func normalizeYAMLValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = normalizeYAMLValue(val)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[fmt.Sprint(k)] = normalizeYAMLValue(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = normalizeYAMLValue(val)
		}
		return out
	default:
		return v
	}
}

// spliceProxySubset merges the given proxy ChangeRecords onto localYAML while preserving
// all non-proxy local fields (api-listen, api-secret, tun, system-proxy, remote, etc.).
func spliceProxySubset(localYAML string, records []syncer.ChangeRecord) (string, error) {
	root := map[string]any{}
	if strings.TrimSpace(localYAML) != "" {
		if err := yaml.Unmarshal([]byte(localYAML), &root); err != nil {
			return "", fmt.Errorf("解析本机 proxyd YAML 失败: %w", err)
		}
		if root == nil {
			root = map[string]any{}
		}
	}

	sectionItems := map[string]map[string]any{}
	sectionDeleted := map[string]map[string]bool{}

	// Seed existing local items for sections touched by section_item records.
	for _, rec := range records {
		if rec.EntityType == "section_item" {
			sec, itemKey, ok := strings.Cut(rec.EntityID, ":")
			if !ok {
				continue
			}
			if _, init := sectionItems[sec]; !init {
				sectionItems[sec] = map[string]any{}
				sectionDeleted[sec] = map[string]bool{}
				if curList, ok := normalizeYAMLValue(root[sec]).([]any); ok {
					for idx, it := range curList {
						sectionItems[sec][extractItemKey(it, idx)] = it
					}
				}
			}
			if rec.Deleted {
				delete(sectionItems[sec], itemKey)
				sectionDeleted[sec][itemKey] = true
			} else {
				var p struct {
					Section string `json:"section"`
					Item    any    `json:"item"`
				}
				if json.Unmarshal(rec.Payload, &p) == nil && p.Item != nil {
					sectionItems[sec][itemKey] = p.Item
				}
			}
		} else if rec.EntityType == "section" {
			if rec.Deleted {
				delete(root, rec.EntityID)
			} else {
				var p struct {
					Section string `json:"section"`
					Value   any    `json:"value"`
				}
				if json.Unmarshal(rec.Payload, &p) == nil {
					root[rec.EntityID] = p.Value
				}
			}
		} else if rec.EntityType == "control_hosts" {
			var p struct {
				ControlHosts []string `json:"control_hosts"`
			}
			if rec.Deleted || json.Unmarshal(rec.Payload, &p) == nil {
				mergedSet := map[string]bool{}
				if !rec.Deleted {
					for _, h := range p.ControlHosts {
						if h = strings.TrimSpace(h); h != "" {
							mergedSet[h] = true
						}
					}
				}
				merged := make([]string, 0, len(mergedSet))
				for h := range mergedSet {
					merged = append(merged, h)
				}
				sort.Strings(merged)
				topKey := "tailscale_compat"
				if _, hasKebab := root["tailscale-compat"]; hasKebab {
					topKey = "tailscale-compat"
				}
				sub, ok := normalizeYAMLValue(root[topKey]).(map[string]any)
				if !ok || sub == nil {
					sub = map[string]any{}
				}
				subKey := "control_hosts"
				if _, hasKebab := sub["control-hosts"]; hasKebab {
					subKey = "control-hosts"
				}
				sub[subKey] = merged
				root[topKey] = sub
			}
		}
	}

	for sec, items := range sectionItems {
		keys := make([]string, 0, len(items))
		for k := range items {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		arr := make([]any, 0, len(keys))
		for _, k := range keys {
			arr = append(arr, items[k])
		}
		root[sec] = arr
	}

	outBytes, err := yaml.Marshal(root)
	if err != nil {
		return "", err
	}
	return string(outBytes), nil
}

// IncludeInDeviceBackupV1 接收 ctx（整机备份上下文），返回是否纳入本机代理配置或读取错误。
// 未配置的工作台不能把默认端口上的服务当作用户绑定。已保存配置即使临时离线也不得静默跳过。
func (a *ProxydAdapter) IncludeInDeviceBackupV1(ctx context.Context) (bool, error) {
	if a.st == nil {
		return false, errors.New("无法核对本机代理连接")
	}
	saved, err := a.st.HasSavedConnector(ctx, store.SyncModProxyd)
	if err == nil && saved && a.client == nil {
		return false, errors.New("已配置的代理服务缺少导出客户端")
	}
	return saved, err
}

// ExportAll 接收 ctx（请求上下文）与 opts（导出授权），返回代理便携配置或服务与解析错误。
// 未装配客户端时保留普通同步的空集合行为，整机备份会先核对本机选择。
func (a *ProxydAdapter) ExportAll(ctx context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	if a.client == nil {
		return nil, nil
	}
	yamlText, _, err := a.client.ExportConfigYAML(ctx)
	if err != nil {
		return nil, err
	}
	return extractProxyEntities(yamlText, opts.IncludeCredentials)
}

func (a *ProxydAdapter) ExportEntity(ctx context.Context, entityType, entityID string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	all, err := a.ExportAll(ctx, opts)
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

type proxydPendingPayload struct {
	Records   []syncer.ChangeRecord `json:"records"`
	UpdatedAt time.Time             `json:"updated_at"`
}

func (a *ProxydAdapter) ApplyRemote(ctx context.Context, rec syncer.ChangeRecord, base *store.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	if a.client == nil {
		return syncer.ApplyResult{Applied: false}, nil
	}
	if !opts.IncludeCredentials && isProxydCredentialRecord(rec) {
		return syncer.ApplyResult{Applied: false}, nil
	}
	localHLC := syncer.EffectiveLocalHLC(base, opts.LocalDeviceID)
	if base != nil && !base.LocalDirty && syncer.CompareHLC(rec.HLC, localHLC) <= 0 {
		return syncer.ApplyResult{Applied: false}, nil
	}
	if localHLC != "" && syncer.CompareHLC(rec.HLC, localHLC) < 0 {
		return syncer.ApplyResult{Applied: false}, nil
	}

	// Check if local proxyd already matches this record's canonical hash (zero ping-pong!).
	localYAML, _, err := a.client.ExportConfigYAML(ctx)
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	localRecs, _ := extractProxyEntities(localYAML, opts.IncludeCredentials)
	for _, lr := range localRecs {
		if lr.EntityType == rec.EntityType && lr.EntityID == rec.EntityID && lr.Hash == rec.Hash && !rec.Deleted {
			return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
		}
	}

	if opts.ApplyMode == "auto" {
		mergedYAML, err := spliceProxySubset(localYAML, []syncer.ChangeRecord{rec})
		if err != nil {
			return syncer.ApplyResult{}, err
		}
		if _, err := a.previewAndImport(ctx, mergedYAML, ""); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
	}

	// Default safe mode ("preview"): stage into pending conflict record for user review & apply.
	a.mu.Lock()
	defer a.mu.Unlock()
	var pending proxydPendingPayload
	if existing, err := a.st.GetSyncConflict(proxydPendingConflictID); err == nil && existing != nil && !existing.Resolved && existing.PayloadJSON != "" {
		_ = json.Unmarshal([]byte(existing.PayloadJSON), &pending)
	}
	// Replace existing record for same entity or append.
	replaced := false
	for i := range pending.Records {
		if pending.Records[i].EntityType == rec.EntityType && pending.Records[i].EntityID == rec.EntityID {
			pending.Records[i] = rec
			replaced = true
			break
		}
	}
	if !replaced {
		pending.Records = append(pending.Records, rec)
	}
	pending.UpdatedAt = time.Now().UTC()
	rawPayload, _ := json.Marshal(pending)
	_ = a.st.AddSyncConflict(store.SyncConflict{
		ID:          proxydPendingConflictID,
		Module:      store.SyncModProxyd,
		EntityType:  "proxyd_pending",
		EntityID:    "config",
		Summary:     fmt.Sprintf("收到 %d 项远端 proxyd 代理配置变更，等待预览并确认应用", len(pending.Records)),
		PayloadJSON: string(rawPayload),
		Resolved:    false,
		CreatedAt:   time.Now().UTC(),
	})

	// Do NOT mark sync_state as applied yet until the user clicks "确认应用" (so preview remains accurate).
	return syncer.ApplyResult{
		Applied:      false,
		PendingEvent: events.TypeSyncProxydPending,
	}, nil
}

// PendingPreview returns the staged remote proxyd changes along with proxyd's live import/preview diff.
func (a *ProxydAdapter) PendingPreview(ctx context.Context) (any, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c, err := a.st.GetSyncConflict(proxydPendingConflictID)
	if errors.Is(err, store.ErrNotFound) || c == nil || c.Resolved {
		return map[string]any{"pending": false}, nil
	}
	if err != nil {
		return nil, err
	}
	var pending proxydPendingPayload
	if err := json.Unmarshal([]byte(c.PayloadJSON), &pending); err != nil || len(pending.Records) == 0 {
		return map[string]any{"pending": false}, nil
	}
	out := map[string]any{
		"pending":    true,
		"summary":    c.Summary,
		"count":      len(pending.Records),
		"updated_at": pending.UpdatedAt,
		"items":      summarizeProxydRecords(pending.Records),
	}
	if a.client != nil {
		localYAML, _, err := a.client.ExportConfigYAML(ctx)
		if err == nil {
			if mergedYAML, err := spliceProxySubset(localYAML, pending.Records); err == nil {
				if preview, err := a.client.PreviewImportYAML(ctx, mergedYAML); err == nil {
					out["preview"] = preview
				} else {
					out["preview_error"] = err.Error()
				}
			}
		} else {
			out["preview_error"] = err.Error()
		}
	}
	return out, nil
}

// previewAndImport runs proxyd's preflight preview for mergedYAML to obtain its candidate digest,
// optionally verifies it matches the digest the user reviewed, and then submits the import using
// that preflight digest in X-Proxyd-Config-Digest.
func (a *ProxydAdapter) previewAndImport(ctx context.Context, mergedYAML, expectedDigest string) (map[string]any, error) {
	preview, err := a.client.PreviewImportYAML(ctx, mergedYAML)
	if err != nil {
		return nil, err
	}
	liveDigest, _ := preview["digest"].(string)
	liveDigest = strings.TrimSpace(liveDigest)
	if liveDigest == "" {
		return nil, errors.New("proxyd 预检未返回配置摘要 (digest)，请检查 proxyd 版本后重试")
	}
	if expectedDigest != "" && liveDigest != expectedDigest {
		return nil, syncer.ErrPendingPreviewStale
	}
	return a.client.ImportConfigYAML(ctx, mergedYAML, liveDigest)
}

// ApplyPending splices the staged remote proxy changes onto the local proxyd YAML and imports it.
func (a *ProxydAdapter) ApplyPending(ctx context.Context, expectedDigest string) (any, error) {
	if a.client == nil {
		return nil, errors.New("proxyd 未连接")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	c, err := a.st.GetSyncConflict(proxydPendingConflictID)
	if err != nil || c == nil || c.Resolved {
		return nil, errors.New("当前没有待应用的 proxyd 变更")
	}
	var pending proxydPendingPayload
	if err := json.Unmarshal([]byte(c.PayloadJSON), &pending); err != nil || len(pending.Records) == 0 {
		return nil, errors.New("待应用的 proxyd 变更为空")
	}
	localYAML, _, err := a.client.ExportConfigYAML(ctx)
	if err != nil {
		return nil, err
	}
	mergedYAML, err := spliceProxySubset(localYAML, pending.Records)
	if err != nil {
		return nil, err
	}
	res, err := a.previewAndImport(ctx, mergedYAML, strings.TrimSpace(expectedDigest))
	if err != nil {
		return nil, err
	}
	for _, rec := range pending.Records {
		_ = a.st.UpsertSyncState(store.SyncState{
			Module:     store.SyncModProxyd,
			EntityType: rec.EntityType,
			EntityID:   rec.EntityID,
			BaseHash:   rec.Hash,
			BaseHLC:    rec.HLC,
			LocalDirty: false,
			Deleted:    rec.Deleted,
		})
	}
	_ = a.st.ResolveSyncConflict(proxydPendingConflictID)
	return map[string]any{"ok": true, "applied": len(pending.Records), "proxyd": res}, nil
}

// DismissPending discards the staged proxyd changes without modifying local proxyd.
func (a *ProxydAdapter) DismissPending(_ context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	_ = a.st.ResolveSyncConflict(proxydPendingConflictID)
	return nil
}

func summarizeProxydRecords(recs []syncer.ChangeRecord) []map[string]any {
	out := make([]map[string]any, 0, len(recs))
	for _, r := range recs {
		action := "更新"
		if r.Deleted {
			action = "删除"
		}
		out = append(out, map[string]any{
			"entity_type": r.EntityType,
			"entity_id":   r.EntityID,
			"action":      action,
			"device_name": r.DeviceName,
		})
	}
	return out
}

func (a *ProxydAdapter) RestoreSnapshot(ctx context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	if a.client == nil {
		return syncer.RestoreResult{Warnings: []string{"proxyd 未连接，跳过恢复"}}, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	filtered := make([]syncer.ChangeRecord, 0, len(records))
	for _, rec := range records {
		if !opts.IncludeCredentials && isProxydCredentialRecord(rec) {
			continue
		}
		filtered = append(filtered, rec)
	}
	records = filtered
	if opts.ApplyMode == "auto" {
		localYAML, _, err := a.client.ExportConfigYAML(ctx)
		if err != nil {
			return syncer.RestoreResult{}, err
		}
		mergedYAML, err := spliceProxySubset(localYAML, records)
		if err != nil {
			return syncer.RestoreResult{}, err
		}
		if _, err := a.previewAndImport(ctx, mergedYAML, ""); err != nil {
			return syncer.RestoreResult{}, err
		}
		return syncer.RestoreResult{Restored: len(records)}, nil
	}
	// Stage into preview queue so restore never blindly disrupts live networking.
	raw, _ := json.Marshal(proxydPendingPayload{Records: records, UpdatedAt: time.Now().UTC()})
	_ = a.st.AddSyncConflict(store.SyncConflict{
		ID:          proxydPendingConflictID,
		Module:      store.SyncModProxyd,
		EntityType:  "proxyd_pending",
		EntityID:    "config",
		Summary:     fmt.Sprintf("已暂存 %d 项 proxyd 恢复配置，请点击「预览并应用」下发到本机 proxyd", len(records)),
		PayloadJSON: string(raw),
		Resolved:    false,
		CreatedAt:   time.Now().UTC(),
	})
	return syncer.RestoreResult{Restored: len(records), Warnings: []string{"proxyd 配置已暂存至预览队列，请确认后应用"}}, nil
}
