package assets

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"dashbord/internal/objstore"
	"dashbord/internal/store"
)

// What a batch delete may touch. The selection on screen can be out of date by the time it arrives, so
// the trash and the missing-files view say what they mean and everything else is left alone.
const (
	purgeTrashed = "trashed"
	purgeMissing = "missing"
)

type purgeResult struct {
	Affected      int           `json:"affected"`
	RemoteDeleted int           `json:"remote_deleted"`
	KeptFiles     int           `json:"kept_files"` // still in storage although the caller asked to delete them
	Failed        []itemFailure `json:"failed"`
}

// remoteDeleteBlocked tells why the stored file of an asset must not be deleted from here, or nil.
func remoteDeleteBlocked(src store.AssetSource, key string) error {
	switch {
	case src.Kind != store.AssetSourceS3:
		return errors.New("为防止误删原片，本机目录素材不支持从界面删除磁盘原文件（仅支持移出索引）")
	case src.ReadOnly:
		return errors.New("该存储源已设为只读，禁止删除远端 OSS 原文件")
	case !src.AllowsKey(key):
		return errors.New("对象路径不在白名单内，拒绝删除远端文件")
	}
	return nil
}

// errSharedObject means another asset still needs the stored file.
var errSharedObject = errors.New("同一个文件仍被其他素材使用")

// deleteStoredObject deletes the file of an asset from its bucket. Two sources can cover the same bucket;
// the file stays if an asset of the other one, not in the trash, still points at it.
func (m *Module) deleteStoredObject(ctx context.Context, a store.Asset, src store.AssetSource) error {
	others, err := m.st.ListAssetsByObjectKey(a.ObjectKey)
	if err != nil {
		return err
	}
	for _, o := range others {
		if o.ID == a.ID || o.TrashedAt != nil {
			continue
		}
		oSrc, err := m.st.GetAssetSource(o.SourceID, false)
		if err != nil {
			continue
		}
		if sameObject(src, a.ObjectKey, oSrc, o.ObjectKey) {
			return fmt.Errorf("%w：存储源「%s」的「%s」指向同一个桶里的同一路径，没有删除", errSharedObject, oSrc.Name, o.Title)
		}
	}
	cli, err := s3ClientFromSource(src)
	if err != nil {
		return err
	}
	return cli.Delete(ctx, a.ObjectKey)
}

// purgeAssets removes assets from the index for good, one by one: a failure leaves that asset as it was
// and the others go on. With deleteRemote the stored file goes first, where that is allowed.
func (m *Module) purgeAssets(ctx context.Context, ids []string, deleteRemote bool, only string) (purgeResult, error) {
	res := purgeResult{Failed: []itemFailure{}}
	switch only {
	case "", purgeTrashed, purgeMissing:
	default:
		return res, fmt.Errorf("不支持的删除范围: %s", only)
	}
	sources := map[string]store.AssetSource{}
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		a, err := m.st.GetAsset(id)
		if errors.Is(err, sql.ErrNoRows) {
			continue // already gone
		}
		if err == nil {
			var src store.AssetSource
			src, err = m.purgeSource(sources, a.SourceID)
			if err == nil {
				err = m.purgeOne(ctx, a, src, deleteRemote, only, &res)
			}
		}
		if err != nil {
			res.Failed = append(res.Failed, itemFailure{ID: id, Title: a.Title, Error: err.Error()})
		}
	}
	return res, nil
}

func (m *Module) purgeSource(cache map[string]store.AssetSource, id string) (store.AssetSource, error) {
	if src, ok := cache[id]; ok {
		return src, nil
	}
	src, err := m.st.GetAssetSource(id, true)
	if errors.Is(err, sql.ErrNoRows) {
		// The source was removed and its index kept: only the index entry is left to delete.
		src, err = store.AssetSource{}, nil
	}
	if err != nil {
		return src, fmt.Errorf("无法加载所属存储源: %w", err)
	}
	cache[id] = src
	return src, nil
}

func (m *Module) purgeOne(ctx context.Context, a store.Asset, src store.AssetSource, deleteRemote bool, only string, res *purgeResult) error {
	switch only {
	case purgeTrashed:
		if a.TrashedAt == nil {
			return errors.New("已不在回收站，没有删除")
		}
	case purgeMissing:
		if err := m.confirmMissing(ctx, a, src); err != nil {
			return err
		}
	}
	remote := deleteRemote && remoteDeleteBlocked(src, a.ObjectKey) == nil
	if remote {
		if err := m.deleteStoredObject(ctx, a, src); err != nil {
			return err
		}
	}
	// A file that stays in storage goes on the ignore list. One that a scan already missed does not: if
	// that path shows up again it is a new file.
	if err := m.st.HardDeleteAsset(a.ID, !remote && !a.RemoteMissing); err != nil {
		return err
	}
	m.dropMediaCacheFiles(a.ID)
	res.Affected++
	if remote {
		res.RemoteDeleted++
	} else if deleteRemote {
		res.KeptFiles++
	}
	return nil
}

// confirmMissing looks for the file once more before a missing asset loses its tags and notes: the disk
// may be unmounted right now, or the file may have come back since the last scan.
func (m *Module) confirmMissing(ctx context.Context, a store.Asset, src store.AssetSource) error {
	if !a.RemoteMissing || a.TrashedAt != nil {
		return errors.New("已不在缺失列表，没有移除")
	}
	if src.ID == "" {
		return nil // its source is gone, there is nowhere to look
	}
	found := true
	if src.Kind == store.AssetSourceS3 {
		cli, err := s3ClientFromSource(src)
		if err != nil {
			return err
		}
		if _, err := cli.Head(ctx, a.ObjectKey); errors.Is(err, objstore.ErrNotFound) {
			found = false
		} else if err != nil {
			return fmt.Errorf("无法确认文件是否还在: %w", err)
		}
	} else {
		root, err := (&scanRun{m: m, src: src}).resolveScanRoot()
		if err != nil {
			return err
		}
		if entries, err := os.ReadDir(root); err != nil || len(entries) == 0 {
			return errors.New("存储源目录是空的，磁盘可能没有挂载，没有移除")
		}
		if _, err := m.resolveLocalAssetPath(src, a.ObjectKey); errors.Is(err, fs.ErrNotExist) {
			found = false
		} else if err != nil {
			return fmt.Errorf("无法确认文件是否还在: %w", err)
		}
	}
	if found {
		if err := m.st.SetAssetRemoteMissing(a.ID, false); err != nil {
			return err
		}
		return errors.New("文件已经重新出现，没有移除")
	}
	return nil
}
