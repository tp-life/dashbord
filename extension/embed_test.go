package extension

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strings"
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
	for _, name := range []string{"manifest.json", "background.js", "lib.js", "content.js", "popup.html", "options.html", "extractors/index.js", "extractors/twitter.js", "extractors/wechat.js", "extractors/zhihu.js", "extractors/github.js", "icons/icon-128.png", "media.js", "sidepanel.html", "sidepanel.js", "sidepanel.css"} {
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

	// Every page the manifest names and every script injected into tabs must be in the zip.
	read := func(name string) string {
		f := files["dashbord-extension/"+name]
		if f == nil {
			t.Fatalf("zip is missing %s", name)
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		defer rc.Close()
		b, _ := io.ReadAll(rc)
		return string(b)
	}
	var refs []string
	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`"(?:default_popup|service_worker|page|default_path)":\s*"([^"]+)"`),
	} {
		for _, mm := range re.FindAllStringSubmatch(string(raw), -1) {
			refs = append(refs, mm[1])
		}
	}
	ps := regexp.MustCompile(`PAGE_SCRIPTS = \[([^\]]*)\]`).FindStringSubmatch(read("lib.js"))
	if ps == nil {
		t.Fatal("PAGE_SCRIPTS not found in lib.js")
	}
	for _, mm := range regexp.MustCompile(`'([^']+)'`).FindAllStringSubmatch(ps[1], -1) {
		refs = append(refs, mm[1])
	}
	if len(refs) < 8 {
		t.Fatalf("too few references found: %v", refs)
	}
	for _, r := range refs {
		if files["dashbord-extension/"+strings.TrimPrefix(r, "./")] == nil {
			t.Errorf("%s is referenced but not packed", r)
		}
	}
}
