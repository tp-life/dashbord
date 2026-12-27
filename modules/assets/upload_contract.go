package assets

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"

	"dashbord/modules/assets/contract"
)

// provideUploads publishes the compiled-only upload capabilities other modules (notes' image
// store) use to write into an asset source: assets.upload_source.v1, assets.resolve_upload.v1 and
// assets.register_upload.v1.
func (m *Module) provideUploads(b *broker.Broker) {
	man := m.Manifest()
	_ = contract.UploadSourceV1.Provide(b, contract.ModuleID, man.MustCapability(contract.UploadSourceV1.ID), func(_ context.Context, _ broker.Caller, req contract.UploadSourceReq) (contract.UploadSource, error) {
		src, err := m.st.GetAssetSource(strings.TrimSpace(req.ID), true)
		if err != nil {
			return contract.UploadSource{}, err
		}
		return contract.UploadSource{
			ID: src.ID, Name: src.Name, Kind: src.Kind, ReadOnly: src.ReadOnly, UploadPrefix: src.UploadPrefix,
			Endpoint: src.Endpoint, Region: src.Region, Bucket: src.Bucket, AccessKey: src.AccessKey, SecretKey: src.SecretKey,
			PathStyle: src.PathStyle, PublicACL: src.PublicACL, PublicBase: src.PublicBase,
		}, nil
	})

	_ = contract.ResolveUploadV1.Provide(b, contract.ModuleID, man.MustCapability(contract.ResolveUploadV1.ID), func(_ context.Context, _ broker.Caller, req contract.ResolveUploadReq) (contract.ResolveUploadRes, error) {
		key, err := m.resolveUploadKey(req)
		return contract.ResolveUploadRes{Key: key}, err
	})

	_ = contract.RegisterUploadV1.Provide(b, contract.ModuleID, man.MustCapability(contract.RegisterUploadV1.ID), func(_ context.Context, caller broker.Caller, rec contract.Upload) (contract.RegisterUploadRes, error) {
		m.registerUpload(caller.ID, rec)
		return contract.RegisterUploadRes{}, nil
	})
}

func (m *Module) resolveUploadKey(req contract.ResolveUploadReq) (string, error) {
	raw, err := m.st.GetAssetSource(strings.TrimSpace(req.SourceID), false)
	if err != nil {
		return "", err
	}
	now := req.At
	if now.IsZero() {
		now = time.Now()
	}
	tpl := strings.TrimSpace(req.CustomPrefix)
	if tpl == "" {
		tpl = strings.TrimSpace(raw.UploadPrefix)
	}
	if tpl == "" {
		tpl = "notes/{yyyy}/{mm}/"
	}
	expanded := strings.NewReplacer(
		"{yyyy}", now.Format("2006"),
		"{mm}", now.Format("01"),
		"{dd}", now.Format("02"),
	).Replace(tpl)
	expanded = strings.Trim(expanded, "/")
	if expanded != "" {
		expanded += "/"
	}
	key := NormalizeAssetObjectKey(expanded + req.FileName)
	if !raw.AllowsKey(key) {
		return "", fmt.Errorf("上传路径 %q 不在素材源「%s」的前缀白名单内，请调整笔记图床路径前缀", key, raw.Name)
	}
	return key, nil
}

func (m *Module) registerUpload(origin string, rec contract.Upload) {
	if origin == "" {
		origin = "notes"
	}
	metaStatus := AssetMetaReady
	if rec.Kind == AssetKindImage && (rec.Width <= 0 || rec.Height <= 0) {
		metaStatus = AssetMetaPending
	}
	_, _, _ = m.st.UpsertAsset(Asset{
		SourceID:    rec.SourceID,
		ObjectKey:   rec.ObjectKey,
		Kind:        rec.Kind,
		Title:       rec.Title,
		Filename:    rec.Filename,
		MimeType:    rec.MimeType,
		SizeBytes:   rec.SizeBytes,
		SHA256:      rec.SHA256,
		Width:       rec.Width,
		Height:      rec.Height,
		AspectRatio: ClassifyAspectRatio(rec.Width, rec.Height),
		LicenseType: AssetLicenseOwned,
		Origin:      origin,
		MetaStatus:  metaStatus,
	}, nil)
}
