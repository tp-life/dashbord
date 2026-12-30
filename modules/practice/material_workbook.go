// Excel 适配器只接收一个可见工作表的纯值。所有 ZIP 项仅在内存受限读取，不解压到磁盘、不解析外部关系、不执行公式或宏。
package practice

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"

	"dashbord/modules/practice/domain"
)

const workbookIssue = domain.ExchangeIssue("请使用只有一张可见纯值表的 XLSX 文件，去掉公式、宏、隐藏区域、附件及合并单元格")
const workbookNS = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"

// workbookColumn 接收从零开始的列号，返回 Excel 列名。调用方已限制在 64 列，范围内无错误。
func workbookColumn(index int) string {
	name := ""
	for n := index + 1; n > 0; n = (n - 1) / 26 {
		name = string(rune('A'+(n-1)%26)) + name
	}
	return name
}

// writeWorkbook 接收经过裁剪和保护的表头及记录，返回 XLSX 的 Base64 或编码错误。所有内容均作为文字存放，防止日期、长编号或公式被自动计算。
func writeWorkbook(rows [][]string) (string, error) {
	var sheet bytes.Buffer
	fmt.Fprintf(&sheet, `<worksheet xmlns="%s"><sheetViews><sheetView workbookViewId="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews><cols><col min="1" max="1" width="22" customWidth="1"/><col min="2" max="16" width="26" customWidth="1"/></cols><sheetData>`, workbookNS)
	for i, row := range rows {
		fmt.Fprintf(&sheet, `<row r="%d">`, i+1)
		for k, value := range row {
			if len(value) > 32767 {
				return "", domain.ExchangeIssue("单元格超出工作簿限制，请选择 JSON")
			}
			for _, c := range value {
				if c < 32 && c != '\t' && c != '\n' && c != '\r' || c == 0xfffe || c == 0xffff {
					return "", domain.ExchangeIssue("工作表含无法保存的控制字符")
				}
			}
			fmt.Fprintf(&sheet, `<c r="%s%d" t="inlineStr"><is><t xml:space="preserve">`, workbookColumn(k), i+1)
			if err := xml.EscapeText(&sheet, []byte(value)); err != nil {
				return "", err
			}
			sheet.WriteString("</t></is></c>")
		}
		sheet.WriteString("</row>")
	}
	sheet.WriteString("</sheetData></worksheet>")
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	// 只生成工作簿和工作表所需的固定内部关系，书目内容永远不会被写入路径、超链接、宏或外部连接。
	for _, part := range []struct{ key, body string }{
		{"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>`},
		{"_rels/.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", `<workbook xmlns="` + workbookNS + `" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="学习资料" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`},
		{"xl/worksheets/sheet1.xml", sheet.String()},
	} {
		w, err := z.Create(part.key)
		if err != nil {
			return "", err
		}
		if _, err = io.WriteString(w, part.body); err != nil {
			return "", err
		}
	}
	if err := z.Close(); err != nil {
		return "", err
	}
	if buf.Len() > 1<<20 {
		return "", domain.ExchangeIssue("工作簿超过 1 MiB，请分批选择")
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

// workbookParts 接收浏览器传来的工作簿文本，返回限定的三份 XML 或安全范围错误。压缩前后分别限制大小及文件数，防止展开时耗尽内存。
// 不跟随任意文件路径或资源关系，只接受固定的首张表。工作表以外的主题、样式、文档属性等不进入预览或持久化。
func workbookParts(encoded string) (map[string][]byte, error) {
	if len(encoded) > base64.StdEncoding.EncodedLen(1<<20) {
		return nil, workbookIssue
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(raw) > 1<<20 {
		return nil, workbookIssue
	}
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || len(z.File) > 128 {
		return nil, workbookIssue
	}
	left := uint64(8 << 20)
	files := map[string][]byte{}
	seen := map[string]bool{}
	for _, f := range z.File {
		name := f.Name
		if path.Clean(name) != strings.TrimSuffix(name, "/") || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "../") || strings.ContainsAny(name, "\\:\x00") || seen[name] || f.Flags&1 != 0 || f.UncompressedSize64 > left {
			return nil, workbookIssue
		}
		seen[name] = true
		left -= f.UncompressedSize64
		if f.FileInfo().IsDir() {
			continue
		}
		if !f.Mode().IsRegular() || (!strings.HasSuffix(name, ".xml") && !strings.HasSuffix(name, ".rels")) || strings.HasPrefix(name, "xl/externalLinks/") || strings.HasPrefix(name, "xl/embeddings/") {
			return nil, workbookIssue
		}
		if strings.HasPrefix(name, "xl/worksheets/") && name != "xl/worksheets/sheet1.xml" {
			return nil, workbookIssue
		}
		if name != "xl/workbook.xml" && name != "xl/sharedStrings.xml" && name != "xl/worksheets/sheet1.xml" {
			continue
		}
		rd, err := f.Open()
		if err != nil {
			return nil, workbookIssue
		}
		data, err := io.ReadAll(io.LimitReader(rd, int64(f.UncompressedSize64)+1))
		rd.Close()
		if err != nil || uint64(len(data)) != f.UncompressedSize64 {
			return nil, workbookIssue
		}
		files[name] = data
	}
	var book struct {
		XMLName xml.Name `xml:"workbook"`
		Sheets  []struct {
			State string `xml:"state,attr"`
		} `xml:"sheets>sheet"`
	}
	if xml.Unmarshal(files["xl/workbook.xml"], &book) != nil || len(book.Sheets) != 1 || book.Sheets[0].State != "" && book.Sheets[0].State != "visible" {
		return nil, workbookIssue
	}
	return files, nil
}

// workbookText 只允许纯值字符串，拒绝部分富文本被默默丢弃。导入前可在表格软件中粘贴为纯值。
type workbookText struct {
	Text string    `xml:"t"`
	Rich *struct{} `xml:"r"`
}

// workbookCell 仅接收显示所需的值、字符串下标和坐标。即使公式带有缓存结果，也必须提示用户先转换为纯值。
type workbookCell struct {
	Ref     string       `xml:"r,attr"`
	Kind    string       `xml:"t,attr"`
	Formula *struct{}    `xml:"f"`
	Inline  workbookText `xml:"is"`
	Value   string       `xml:"v"`
}

// readWorkbook 接收工作簿编码，返回映射用的表格文本或可读错误。逐项读取时限制行列及引用展开后的总量，稀疏行按实际坐标补空。
func readWorkbook(encoded string) (string, error) {
	files, err := workbookParts(encoded)
	if err != nil {
		return "", err
	}
	var shared []string
	var rows [][]string
	width, total, cells, row := 0, 0, 0, 0
	for _, name := range []string{"xl/sharedStrings.xml", "xl/worksheets/sheet1.xml"} {
		dec := xml.NewDecoder(bytes.NewReader(files[name]))
		for {
			token, err := dec.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				return "", workbookIssue
			}
			start, ok := token.(xml.StartElement)
			if !ok {
				continue
			}
			if name == "xl/sharedStrings.xml" {
				if start.Name.Local == "si" {
					var item workbookText
					if len(shared) >= 16384 || dec.DecodeElement(&item, &start) != nil || item.Rich != nil {
						return "", workbookIssue
					}
					shared = append(shared, item.Text)
				}
				continue
			}
			switch start.Name.Local {
			case "mergeCell", "f", "hyperlink", "drawing", "oleObject":
				return "", workbookIssue
			case "col", "row":
				for _, a := range start.Attr {
					if a.Name.Local == "hidden" && a.Value != "0" && a.Value != "false" {
						return "", workbookIssue
					}
				}
				if start.Name.Local != "row" {
					continue
				}
				if len(rows) >= 201 {
					return "", workbookIssue
				}
				row++
				for _, a := range start.Attr {
					if a.Name.Local == "r" && a.Value != strconv.Itoa(row) {
						return "", domain.ExchangeIssue("工作表不能跳行，请整理为连续的书目表")
					}
				}
				rows = append(rows, []string{})
			case "c":
				var c workbookCell
				cells++
				if row == 0 || cells > 201*64 || dec.DecodeElement(&c, &start) != nil || c.Formula != nil || c.Inline.Rich != nil {
					return "", workbookIssue
				}
				index := len(rows[row-1])
				if c.Ref != "" {
					col := 0
					for col < len(c.Ref) && c.Ref[col] >= 'A' && c.Ref[col] <= 'Z' {
						col++
					}
					if col == 0 || col > 2 || c.Ref[col:] != strconv.Itoa(row) {
						return "", workbookIssue
					}
					for index < 64 && workbookColumn(index) != c.Ref[:col] {
						index++
					}
				}
				if index >= 64 {
					return "", workbookIssue
				}
				value := c.Value
				switch c.Kind {
				case "s":
					i, err := strconv.Atoi(value)
					if err != nil || i < 0 || i >= len(shared) {
						return "", workbookIssue
					}
					value = shared[i]
				case "inlineStr":
					value = c.Inline.Text
				case "", "str", "n", "b", "d":
				default:
					return "", workbookIssue
				}
				total += len(value)
				if total > 1<<20 {
					return "", workbookIssue
				}
				for len(rows[row-1]) < index {
					rows[row-1] = append(rows[row-1], "")
				}
				rows[row-1] = append(rows[row-1], value)
				width = max(width, index+1)
			}
		}
	}
	for i := range rows {
		for len(rows[i]) < width {
			rows[i] = append(rows[i], "")
		}
	}
	return tabularDocument(rows)
}
