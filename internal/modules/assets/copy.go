package assets

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"dashbord/internal/objstore"
	"dashbord/internal/store"
)

// itemFailure is one asset a batch operation could not handle. The others go on.
type itemFailure struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Error string `json:"error"`
}

// copyPartSize is how much of an object a cross-source copy holds in memory; larger ones go up in parts.
var copyPartSize int64 = 16 << 20

const maxMultipartParts = 9000 // S3 allows 10000

func sameETag(a, b string) bool {
	norm := func(s string) string { return strings.Trim(strings.TrimPrefix(strings.TrimSpace(s), "W/"), `"`) }
	return strings.EqualFold(norm(a), norm(b))
}

func localFingerprint(info fs.FileInfo) string {
	return fmt.Sprintf("%s%d:%d", legacyLocalETagPrefix, info.Size(), info.ModTime().Unix())
}

// checkStored compares the stored file of an asset with the index. It returns an error if the file is
// missing or differs. certain is false if only the size could be compared.
func (m *Module) checkStored(ctx context.Context, a store.Asset, src store.AssetSource) (size int64, certain bool, err error) {
	errChanged := errors.New("原文件与索引记录不一致，请先重新扫描该存储源")
	if src.Kind == store.AssetSourceLocal {
		if !m.localAllowed() {
			return 0, false, errors.New("当前服务端运行模式不支持读取本机目录")
		}
		abs, err := m.resolveLocalAssetPath(src, a.ObjectKey)
		if err != nil {
			return 0, false, fmt.Errorf("本机文件不可访问: %w", err)
		}
		info, err := os.Stat(abs)
		if err != nil {
			return 0, false, err
		}
		if !info.Mode().IsRegular() || info.Size() != a.SizeBytes {
			return 0, false, errChanged
		}
		if a.LocalFP != "" && a.LocalFP == localFingerprint(info) {
			return info.Size(), true, nil
		}
		if a.SHA256 == "" {
			return info.Size(), false, nil
		}
		sum, err := computeFileSHA256(abs)
		if err != nil {
			return 0, false, err
		}
		if sum != a.SHA256 {
			return 0, false, errChanged
		}
		return info.Size(), true, nil
	}
	cli, err := s3ClientFromSource(src)
	if err != nil {
		return 0, false, err
	}
	info, err := cli.Head(ctx, a.ObjectKey)
	if errors.Is(err, objstore.ErrNotFound) {
		return 0, false, fmt.Errorf("存储源里没有这个文件: %w", err)
	}
	if err != nil {
		return 0, false, err
	}
	if info.Size != a.SizeBytes || (a.ETag != "" && !sameETag(info.ETag, a.ETag)) {
		return 0, false, errChanged
	}
	return info.Size, a.ETag != "", nil
}

func (m *Module) batchCopyToSource(ctx context.Context, ids []string, dstSourceID, dstPrefix string) (int, []itemFailure, error) {
	dst, err := m.st.GetAssetSource(dstSourceID, true)
	if err != nil {
		return 0, nil, errors.New("目标存储源不存在")
	}
	if dst.ReadOnly {
		return 0, nil, errors.New("目标存储源已设为只读")
	}
	if dst.Kind != store.AssetSourceS3 {
		return 0, nil, errors.New("目标存储源仅支持 S3/OSS 桶")
	}
	cli, err := s3ClientFromSource(dst)
	if err != nil {
		return 0, nil, err
	}
	copied, failed := 0, []itemFailure{}
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return copied, failed, err
		}
		a, err := m.st.GetAsset(id)
		if err != nil {
			failed = append(failed, itemFailure{ID: id, Error: "素材不存在"})
			continue
		}
		if err := m.copyAsset(ctx, a, dst, cli, dstPrefix); err != nil {
			failed = append(failed, itemFailure{ID: id, Title: a.Title, Error: err.Error()})
			continue
		}
		copied++
	}
	return copied, failed, nil
}

// copyAsset copies one file into a bucket and indexes the copy. The target key carries a hash of the
// content, so files that only share a name never replace each other.
func (m *Module) copyAsset(ctx context.Context, a store.Asset, dst store.AssetSource, cli *objstore.Client, prefix string) error {
	src, err := m.st.GetAssetSource(a.SourceID, true)
	if err != nil {
		return errors.New("原存储源不存在")
	}
	size, _, err := m.checkStored(ctx, a, src)
	if err != nil {
		return err
	}
	tag := a.SHA256
	if len(tag) < 8 {
		sum := sha256.Sum256([]byte(strings.Join([]string{a.ID, a.ETag, a.LocalFP, fmt.Sprint(size)}, "\x00")))
		tag = hex.EncodeToString(sum[:])
	}
	key := buildTargetObjectKey(dst, prefix, a.Filename, tag)
	if !dst.AllowsKey(key) {
		return fmt.Errorf("目标路径 %q 不在存储源允许的前缀白名单内", key)
	}
	if sameObject(src, a.ObjectKey, dst, key) {
		return errors.New("素材已经在目标位置")
	}

	info, err := cli.Head(ctx, key)
	switch {
	case err == nil && info.Size != size:
		return fmt.Errorf("目标路径 %q 已有另一个文件", key)
	case err == nil: // copied before: only the index entry may be missing
	case !errors.Is(err, objstore.ErrNotFound):
		return err
	default:
		if err := m.transfer(ctx, a, src, dst, cli, key, size); err != nil {
			return err
		}
		if info, err = cli.Head(ctx, key); err != nil {
			return err
		}
		if info.Size != size {
			return errors.New("复制后的文件大小不一致，未写入索引")
		}
	}

	clone := a
	clone.SourceID = dst.ID
	clone.ObjectKey = key
	clone.Filename = ""
	clone.SizeBytes = info.Size
	clone.ETag = info.ETag
	clone.RemoteModifiedAt = nil
	if !info.LastModified.IsZero() {
		clone.RemoteModifiedAt = &info.LastModified
	}
	clone.Origin = "copy"
	_, _, err = m.st.UpsertAsset(clone, a.TagIDs)
	return err
}

func (m *Module) transfer(ctx context.Context, a store.Asset, src, dst store.AssetSource, cli *objstore.Client, key string, size int64) error {
	mimeType := a.MimeType
	if mimeType == "" {
		mimeType = detectMime(a.Filename, nil)
	}
	if src.Kind == store.AssetSourceLocal {
		abs, err := m.resolveLocalAssetPath(src, a.ObjectKey)
		if err != nil {
			return err
		}
		f, err := os.Open(abs)
		if err != nil {
			return err
		}
		defer f.Close()
		return putObject(ctx, cli, key, f, size, mimeType, dst.PublicACL)
	}
	if src.Endpoint == dst.Endpoint && src.AccessKey == dst.AccessKey {
		err := cli.CopyObject(ctx, src.Bucket, a.ObjectKey, key, dst.PublicACL)
		if err == nil || ctx.Err() != nil {
			return err
		}
		// Some services refuse server-side copies between regions or above 5 GB: send the bytes instead.
	}
	srcCli, err := s3ClientFromSource(src)
	if err != nil {
		return err
	}
	resp, err := srcCli.GetStream(ctx, a.ObjectKey, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return putObject(ctx, cli, key, resp.Body, size, mimeType, dst.PublicACL)
}

// putObject uploads exactly size bytes of r while holding at most one part in memory.
func putObject(ctx context.Context, cli *objstore.Client, key string, r io.Reader, size int64, mimeType string, public bool) (err error) {
	partSize := max(copyPartSize, size/maxMultipartParts+1)
	r = io.LimitReader(r, size+1)
	errSize := errors.New("读取到的内容与文件大小不一致，已取消")
	if size <= partSize {
		data, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		if int64(len(data)) != size {
			return errSize
		}
		_, err = cli.PutStream(ctx, key, bytes.NewReader(data), size, mimeType, public)
		return err
	}

	uploadID, err := cli.CreateMultipartUpload(ctx, key, mimeType, public)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			bg, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			defer cancel()
			_ = cli.AbortMultipartUpload(bg, key, uploadID)
		}
	}()
	var parts []objstore.CompletedPart
	var total int64
	buf := make([]byte, partSize)
	for done := false; !done; {
		n, rErr := io.ReadFull(r, buf)
		if rErr != nil && rErr != io.EOF && rErr != io.ErrUnexpectedEOF {
			return rErr
		}
		done = rErr != nil
		if n == 0 {
			break
		}
		total += int64(n)
		if total > size {
			return errSize
		}
		etag, uErr := cli.UploadPart(ctx, key, uploadID, len(parts)+1, buf[:n])
		if uErr != nil {
			return uErr
		}
		parts = append(parts, objstore.CompletedPart{PartNumber: len(parts) + 1, ETag: etag})
	}
	if total != size {
		return errSize
	}
	_, err = cli.CompleteMultipartUpload(ctx, key, uploadID, parts)
	return err
}

// sameObject reports whether two keys may be one and the same stored file. The endpoint is left out on
// purpose: one bucket can be reached through several (public, internal, accelerated) addresses.
func sameObject(a store.AssetSource, keyA string, b store.AssetSource, keyB string) bool {
	if a.ID == b.ID {
		return keyA == keyB
	}
	return a.Kind == store.AssetSourceS3 && b.Kind == store.AssetSourceS3 && a.Bucket == b.Bucket && keyA == keyB
}
