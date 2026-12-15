package books

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// bookMeta is what the server can read cheaply from a file; the browser fills the rest (cover, PDF
// title / page count) the first time it opens the book.
type bookMeta struct {
	Title     string
	Author    string
	Language  string
	Publisher string
	Pages     int
}

// sniffFormat recognises EPUB (zip with the epub mimetype) and PDF by content, not by name.
func sniffFormat(head []byte) string {
	switch {
	case bytes.HasPrefix(head, []byte("%PDF-")):
		return "pdf"
	case bytes.HasPrefix(head, []byte("PK\x03\x04")) && bytes.Contains(head[:min(len(head), 128)], []byte("application/epub+zip")):
		return "epub"
	case bytes.HasPrefix(head, []byte("PK\x03\x04")):
		return "zip"
	}
	return ""
}

func readMeta(p, format string) bookMeta {
	switch format {
	case "epub":
		return readEPUBMeta(p)
	case "pdf":
		return readPDFMeta(p)
	}
	return bookMeta{}
}

type opfPackage struct {
	Metadata struct {
		Title     []string `xml:"title"`
		Creator   []string `xml:"creator"`
		Language  []string `xml:"language"`
		Publisher []string `xml:"publisher"`
	} `xml:"metadata"`
}

type epubContainer struct {
	Rootfiles []struct {
		FullPath string `xml:"full-path,attr"`
	} `xml:"rootfiles>rootfile"`
}

func readZipFile(zr *zip.Reader, name string, limit int64) []byte {
	for _, f := range zr.File {
		if f.Name == name {
			rc, err := f.Open()
			if err != nil {
				return nil
			}
			defer rc.Close()
			b, _ := io.ReadAll(io.LimitReader(rc, limit))
			return b
		}
	}
	return nil
}

func readEPUBMeta(p string) bookMeta {
	var m bookMeta
	f, err := os.Open(p)
	if err != nil {
		return m
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return m
	}
	zr, err := zip.NewReader(f, st.Size())
	if err != nil {
		return m
	}
	var c epubContainer
	if err := xml.Unmarshal(readZipFile(zr, "META-INF/container.xml", 1<<20), &c); err != nil || len(c.Rootfiles) == 0 {
		return m
	}
	opfPath := path.Clean(c.Rootfiles[0].FullPath)
	var pkg opfPackage
	if err := xml.Unmarshal(readZipFile(zr, opfPath, 4<<20), &pkg); err != nil {
		return m
	}
	first := func(v []string) string {
		for _, s := range v {
			if s = strings.TrimSpace(s); s != "" {
				return s
			}
		}
		return ""
	}
	m.Title = first(pkg.Metadata.Title)
	var authors []string
	for _, a := range pkg.Metadata.Creator {
		if a = strings.TrimSpace(a); a != "" {
			authors = append(authors, a)
		}
	}
	m.Author = strings.Join(authors, "、")
	m.Language = first(pkg.Metadata.Language)
	m.Publisher = first(pkg.Metadata.Publisher)
	return m
}

var (
	pdfCountRe = regexp.MustCompile(`/Type\s*/Pages\b[^>]*?/Count\s+(\d+)`)
	pdfTitleRe = regexp.MustCompile(`/Title\s*\(((?:\\.|[^\\)])*)\)`)
)

// readPDFMeta makes a best-effort guess from an uncompressed page tree and Info dictionary (many
// PDFs compress both; the browser corrects the page count and title on first open).
func readPDFMeta(p string) bookMeta {
	var m bookMeta
	f, err := os.Open(p)
	if err != nil {
		return m
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, 4<<20))
	for _, sm := range pdfCountRe.FindAllSubmatch(b, -1) {
		if n, err := strconv.Atoi(string(sm[1])); err == nil && n > m.Pages {
			m.Pages = n
		}
	}
	if sm := pdfTitleRe.FindSubmatch(b); sm != nil {
		t := string(sm[1])
		// Only plain ASCII / UTF-8 literal titles; UTF-16 (BOM) titles are left to the browser.
		if !strings.HasPrefix(t, "\xfe\xff") && !strings.HasPrefix(t, `\376\377`) {
			t = strings.NewReplacer(`\(`, "(", `\)`, ")", `\\`, `\`).Replace(t)
			m.Title = strings.TrimSpace(t)
		}
	}
	return m
}
