package assets

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/tp-life/workbench/moduletest"

	"dashbord/modules/assets/contract"
)

// The wire shape of every typed assets capability is locked (a .v1 capability only gains optional fields).
func TestContractGoldenJSON(t *testing.T) {
	golden := func(name string, v any) {
		t.Helper()
		moduletest.GoldenJSON(t, filepath.Join("testdata", "contract", name+".json"), v)
	}
	at := time.Date(2026, 12, 23, 8, 30, 0, 0, time.UTC)
	golden(contract.UploadSourceV1.ID+".req", contract.UploadSourceReq{ID: "s1"})
	golden(contract.UploadSourceV1.ID+".res", contract.UploadSource{
		ID: "s1", Name: "图床", Kind: "s3", UploadPrefix: "notes/{yyyy}/{mm}/", Endpoint: "https://r2.example", Region: "auto",
		Bucket: "b", AccessKey: "ak", SecretKey: "sk", PathStyle: true, PublicACL: true, PublicBase: "https://cdn.example",
	})
	golden(contract.ResolveUploadV1.ID+".req", contract.ResolveUploadReq{SourceID: "s1", CustomPrefix: "img/", FileName: "a.png", At: at})
	golden(contract.ResolveUploadV1.ID+".res", contract.ResolveUploadRes{Key: "img/a.png"})
	golden(contract.RegisterUploadV1.ID+".req", contract.Upload{
		SourceID: "s1", ObjectKey: "img/a.png", Kind: "image", Title: "a", Filename: "a.png", MimeType: "image/png",
		SizeBytes: 1024, SHA256: "abc", Width: 640, Height: 480,
	})
	golden(contract.RegisterUploadV1.ID+".res", contract.RegisterUploadRes{})
}
