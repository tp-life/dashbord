// Package extension embeds the browser extension (Chrome / Edge, Manifest V3) so the panel can
// offer it as a zip download (收藏 › 设置 › 浏览器扩展). The extension itself is plain JS with no
// build step: load this folder unpacked, or unzip the download and load that.
package extension

import (
	"archive/zip"
	"embed"
	"encoding/json"
	"io"
	"io/fs"
	"sync"
)

//go:embed manifest.json *.js *.html *.css icons extractors
var files embed.FS

var version = sync.OnceValue(func() string {
	var m struct {
		Version string `json:"version"`
	}
	if raw, err := files.ReadFile("manifest.json"); err == nil {
		_ = json.Unmarshal(raw, &m)
	}
	return m.Version
})

// Version is the bundled extension's manifest version; the extension compares it with its own to
// suggest downloading the newer build.
func Version() string { return version() }

// WriteZip writes the extension as a zip archive (files at the archive root).
func WriteZip(w io.Writer) error {
	zw := zip.NewWriter(w)
	err := fs.WalkDir(files, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := files.ReadFile(path)
		if err != nil {
			return err
		}
		f, err := zw.Create("dashbord-extension/" + path)
		if err != nil {
			return err
		}
		_, err = f.Write(data)
		return err
	})
	if err != nil {
		return err
	}
	return zw.Close()
}
