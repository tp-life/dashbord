package extension

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"testing"
)

func TestWriteZip(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteZip(&buf); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		files[f.Name] = f
	}
	for _, name := range []string{"manifest.json", "background.js", "lib.js", "content.js", "popup.html", "options.html", "extractors/index.js", "extractors/twitter.js", "extractors/wechat.js", "extractors/zhihu.js", "extractors/github.js", "icons/icon-128.png"} {
		if files["dashbord-extension/"+name] == nil {
			t.Errorf("zip is missing %s", name)
		}
	}
	rc, err := files["dashbord-extension/manifest.json"].Open()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(rc)
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("manifest.json: %v", err)
	}
	if m["manifest_version"] != float64(3) || Version() == "" || m["version"] != Version() {
		t.Fatalf("manifest version %v / Version() %q", m["version"], Version())
	}
}
