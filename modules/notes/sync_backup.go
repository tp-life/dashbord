package notes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tp-life/workbench/syncer"
)

// BackupPurpose 显式区分普通同步、模块快照与整机备份场景，禁止通过 IncludeCredentials
// 或调用顺序隐式推断用途（见 docs/plans/notes-v2-sync.md）。
type BackupPurpose string

const (
	PurposeSync            BackupPurpose = "sync"
	PurposeModuleSnapshot  BackupPurpose = "module_snapshot"
	PurposeFullBackup      BackupPurpose = "full_backup"
	PurposePreRestoreGuard BackupPurpose = "pre_restore_guard"
)

// BackupExportOpts 控制备份导出的显式选项。
type BackupExportOpts struct {
	Purpose            BackupPurpose
	IncludeCredentials bool
	IncludeRevisions   bool
	IncludeAssets      bool
	// AssetsDir 指定本地附件目录；整机备份开启 IncludeAssets 时从此目录读取并核验原件。
	AssetsDir  string
	DeviceID   string
	DeviceName string
}

// BackupAssetBlob 表示归档内自足的本地附件原件及其校验信息。
type BackupAssetBlob struct {
	Filename        string `json:"filename"`
	SHA256          string `json:"sha256"`
	SizeBytes       int64  `json:"size_bytes"`
	ProtectionScope string `json:"protection_scope,omitempty"`
	Data            []byte `json:"data"`
}

// BackupManifest 记录一次笔记备份涵盖的类别、版本及缺失项说明。
type BackupManifest struct {
	RecordsDigest      string          `json:"records_sha256,omitempty"`
	FormatVersion      int             `json:"format_version"`
	Purpose            BackupPurpose   `json:"purpose"`
	ExportedAt         time.Time       `json:"exported_at"`
	CoveredTypes       []string        `json:"covered_types"`
	MissingItems       []BackupMissing `json:"missing_items,omitempty"`
	ExternalAssetLinks []string        `json:"external_asset_links,omitempty"`
}

// BackupMissing 描述本次备份未能完整覆盖的类别或文件，避免将不完整归档标记为完整。
type BackupMissing struct {
	Category string `json:"category"`
	Reason   string `json:"reason"`
}

// BackupBundle 承载显式带清单的笔记备份数据包。
type BackupBundle struct {
	Manifest BackupManifest        `json:"manifest"`
	Records  []syncer.ChangeRecord `json:"records"`
	Assets   []BackupAssetBlob     `json:"assets,omitempty"`
}

// ExportBackup 按显式目的导出笔记备份数据包与清单。
// 整机备份默认包含修订与本地附件原件，独立于实时同步开关。
func (a *NotesAdapter) ExportBackup(ctx context.Context, opts BackupExportOpts) (BackupBundle, error) {
	if opts.Purpose == "" {
		return BackupBundle{}, errors.New("必须显式指定备份用途 Purpose")
	}
	recs, err := a.exportLive(syncer.ExportOpts{
		IncludeCredentials: opts.IncludeCredentials,
		DeviceID:           opts.DeviceID,
		DeviceName:         opts.DeviceName,
	})
	if err != nil {
		return BackupBundle{}, err
	}
	covered := []string{"note", "settings", "note_digest", "note_diagram", "reading", "saved_view", "note_pref", "capture", "capture_action", "attachment"}
	var missing []BackupMissing
	var assets []BackupAssetBlob
	var externalLinks []string

	if opts.IncludeRevisions {
		seenRev := map[string]bool{}
		for _, r := range recs {
			if r.EntityType == "revision" {
				seenRev[r.EntityID] = true
			}
		}
		revs, err := a.st.ListAllNoteRevisionsForSync()
		if err != nil {
			return BackupBundle{}, err
		}
		for _, rev := range revs {
			if seenRev[rev.ID] {
				continue
			}
			rp := toNoteRevisionPayload(rev)
			raw, err := json.Marshal(rp)
			if err != nil {
				return BackupBundle{}, err
			}
			h, err := syncer.CanonicalHash(rp)
			if err != nil {
				return BackupBundle{}, err
			}
			recs = append(recs, syncer.ChangeRecord{
				EntityType: "revision",
				EntityID:   rev.ID,
				Hash:       h,
				Payload:    raw,
			})
		}
		covered = append(covered, "revision")
	}

	if opts.IncludeAssets {
		// 整机备份独立打包本地附件原件（即使实时附件同步开关关闭）。
		if strings.TrimSpace(opts.AssetsDir) == "" {
			missing = append(missing, BackupMissing{
				Category: "attachment_blob",
				Reason:   "未提供本地附件目录 AssetsDir，无法打包本地附件原件",
			})
		} else {
			attList, err := a.st.ListAllAttachmentsForSync()
			if err != nil {
				return BackupBundle{}, err
			}
			expected := map[string]NoteAttachment{}
			scopeByFile := map[string]string{}
			seenExt := map[string]bool{}
			for _, att := range attList {
				if att.ExternalURL != "" && !seenExt[att.ExternalURL] {
					seenExt[att.ExternalURL] = true
					externalLinks = append(externalLinks, att.ExternalURL)
				}
				if att.Filename != "" && att.ExternalURL == "" {
					if filepath.Base(att.Filename) != att.Filename {
						return BackupBundle{}, errors.New("附件清单含非法文件名")
					}
					if att.ProtectionScope == "plain" {
						allowed, err := a.st.maySharePlainAsset(att.Filename)
						if err != nil {
							return BackupBundle{}, err
						}
						if !allowed {
							continue
						}
					}
					expected[att.Filename] = att
					scopeByFile[att.Filename] = att.ProtectionScope
				}
			}
			entries, rerr := os.ReadDir(opts.AssetsDir)
			if rerr != nil && !os.IsNotExist(rerr) {
				return BackupBundle{}, rerr
			}
			if rerr == nil {
				for _, ent := range entries {
					if !ent.Type().IsRegular() || strings.HasPrefix(ent.Name(), ".") {
						continue
					}
					if err := ctx.Err(); err != nil {
						return BackupBundle{}, err
					}
					meta, registered := expected[ent.Name()]
					// 兼容只有内容地址、尚未登记的旧原件。其他文件和不明密文禁止进入便携包。
					if !registered && protectedAssetNameRe.MatchString(ent.Name()) {
						missing = append(missing, BackupMissing{Category: "attachment", Reason: "未登记保护范围，已跳过 " + ent.Name()})
						continue
					}
					if !registered && !assetNameRe.MatchString(ent.Name()) {
						continue
					}
					if scopeByFile[ent.Name()] == "" || scopeByFile[ent.Name()] == "plain" {
						allowed, err := a.st.maySharePlainAsset(ent.Name())
						if err != nil {
							return BackupBundle{}, err
						}
						if !allowed {
							delete(expected, ent.Name())
							continue
						}
					}
					data, ferr := os.ReadFile(filepath.Join(opts.AssetsDir, ent.Name()))
					if ferr != nil {
						missing = append(missing, BackupMissing{
							Category: "attachment_blob",
							Reason:   fmt.Sprintf("读取本地附件 %s 失败: %v", ent.Name(), ferr),
						})
						continue
					}
					if registered && (meta.SHA256 != "" && meta.SHA256 != SHA256Hex(data) || meta.SizeBytes > 0 && meta.SizeBytes != int64(len(data))) {
						return BackupBundle{}, fmt.Errorf("本机附件 %s 与登记摘要或长度不符", ent.Name())
					}
					delete(expected, ent.Name())
					scope := scopeByFile[ent.Name()]
					if scope == "" {
						scope = "plain"
					}
					if (scope != "plain") != bytes.HasPrefix(data, []byte(protectedAssetMagic)) {
						return BackupBundle{}, fmt.Errorf("附件 %s 保护范围与实际内容不符", ent.Name())
					}
					assets = append(assets, BackupAssetBlob{
						Filename:        ent.Name(),
						SHA256:          SHA256Hex(data),
						SizeBytes:       int64(len(data)),
						ProtectionScope: scope,
						Data:            data,
					})
				}
			}
			// 逐项列出尚未下载的原件，按文件名排序避免相同备份因遍历顺序而产生不同摘要。
			var absent []string
			for name := range expected {
				absent = append(absent, name)
			}
			sort.Strings(absent)
			for _, name := range absent {
				missing = append(missing, BackupMissing{Category: "attachment_blob", Reason: "本机缺少原件 " + name})
			}
			covered = append(covered, "attachment_blob")
			if len(externalLinks) > 0 {
				missing = append(missing, BackupMissing{
					Category: "external_asset_links",
					Reason:   fmt.Sprintf("包含 %d 个外部图床链接（仅保留引用地址，无法离线打包第三方原件）", len(externalLinks)),
				})
			}
		}
	}

	// 对整组实体做规范化摘要。可检测结构仍合法的改写、缺行、乱序和清单截断，文件内容另按原件摘要逐一校验。
	digest, err := syncer.CanonicalHash(recs)
	if err != nil {
		return BackupBundle{}, err
	}
	return BackupBundle{
		Manifest: BackupManifest{
			RecordsDigest:      digest,
			FormatVersion:      NotesSyncProtocolVersion,
			Purpose:            opts.Purpose,
			ExportedAt:         time.Now().UTC().Truncate(time.Second),
			CoveredTypes:       covered,
			MissingItems:       missing,
			ExternalAssetLinks: externalLinks,
		},
		Records: recs,
		Assets:  assets,
	}, nil
}

// RestoreBackupOpts 控制备份恢复的附加参数（如本地附件恢复目标目录）。
type RestoreBackupOpts struct {
	ApplyOpts syncer.ApplyOpts
	AssetsDir string
}

// RestoreBackup 校验清单版本后恢复备份数据包；清单版本不支持或数据损坏时中止覆盖以保护原库。
func (a *NotesAdapter) RestoreBackup(ctx context.Context, bundle BackupBundle, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	return a.RestoreBackupWithAssets(ctx, bundle, RestoreBackupOpts{ApplyOpts: opts})
}

// RestoreBackupWithAssets 先校验附件原件与 JSON 完整性，再原子恢复附件文件与数据库记录。
func (a *NotesAdapter) RestoreBackupWithAssets(ctx context.Context, bundle BackupBundle, opts RestoreBackupOpts) (syncer.RestoreResult, error) {
	if bundle.Manifest.FormatVersion <= 0 {
		return syncer.RestoreResult{}, errors.New("备份清单缺少有效的 format_version")
	}
	if bundle.Manifest.FormatVersion > NotesSyncProtocolVersion {
		return syncer.RestoreResult{}, errors.New("备份清单版本高于当前客户端支持版本，已中止恢复以保护原库")
	}
	if bundle.Manifest.RecordsDigest != "" {
		digest, err := syncer.CanonicalHash(bundle.Records)
		if err != nil || digest != bundle.Manifest.RecordsDigest {
			return syncer.RestoreResult{}, errors.New("知识库记录摘要不符，已取消恢复")
		}
	}
	for _, rec := range bundle.Records {
		if rec.Deleted {
			continue
		}
		if len(rec.Payload) > 0 && !json.Valid(rec.Payload) {
			return syncer.RestoreResult{}, errors.New("备份包含损坏的 JSON 载荷，已中止恢复以保护原库")
		}
	}
	// 先校验全部附件原件的 SHA-256 与长度，任一失败立即中止恢复以保护原库。
	for _, blob := range bundle.Assets {
		if protectedAssetNameRe.MatchString(blob.Filename) || strings.HasPrefix(blob.ProtectionScope, "protected:") {
			if !protectedAssetNameRe.MatchString(blob.Filename) || !strings.HasPrefix(blob.ProtectionScope, "protected:") || !bytes.HasPrefix(blob.Data, []byte(protectedAssetMagic)) {
				return syncer.RestoreResult{}, fmt.Errorf("附件 %s 不符合受保护原件格式", blob.Filename)
			}
		}
		if int64(len(blob.Data)) != blob.SizeBytes {
			return syncer.RestoreResult{}, fmt.Errorf("附件 %s 长度校验失败，已中止恢复", blob.Filename)
		}
		if blob.SHA256 != "" && !strings.EqualFold(SHA256Hex(blob.Data), blob.SHA256) {
			return syncer.RestoreResult{}, fmt.Errorf("附件 %s SHA-256 校验失败，已中止恢复", blob.Filename)
		}
	}
	return a.restoreFiles(ctx, bundle, opts)
}
