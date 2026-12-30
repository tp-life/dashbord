// 表格交换仅处理 UTF-8 文本。文件内容不作为公式、脚本、路径或请求执行。可选定位列与资料库使用相同的单位与校验规则。
package practice

import (
	"dashbord/modules/practice/domain"
	"encoding/csv"
	"io"
	"slices"
	"strconv"
	"strings"
)

// 第一列用于标识本程序的转义约定。普通外部表格中的英文单引号不应被当作控制字符删除。
var materialColumns = []string{"practice.materials.csv.v1", "title", "subject", "format", "tags", "origin", "url", "edition", "anchor", "page", "start_ms", "end_ms", "path", "symbol", "line", "last_line"}

// protectCell 接收单元格原文，返回可安全写入表格的文字，无错误。首字符检查绕过前置空白，已有保护前缀也须转义以便往返。
func protectCell(v string) string {
	trimmed := strings.TrimSpace(v)
	if strings.HasPrefix(v, "'") || strings.HasPrefix(v, "\t") || strings.HasPrefix(v, "\n") || strings.HasPrefix(v, "\r") || strings.IndexAny(trimmed, "=+-@＝＋－＠") == 0 {
		return "'" + v
	}
	return v
}

// materialCSV 接收逐项裁剪后的清单，返回带字节序标记的 CSV 或编码错误。标签规则不允许逗号，因此使用逗号拼接仍可逆。
func materialCSV(pack domain.MaterialPack) (string, error) {
	var out strings.Builder
	out.WriteString("\ufeff")
	writer := csv.NewWriter(&out)
	if err := writer.Write(materialColumns); err != nil {
		return "", err
	}
	for _, e := range pack.Items {
		s := e.Source
		row := []string{e.Ref, e.Title, e.Subject, s.Format, strings.Join(e.Tags, ","), s.Origin, s.URL, s.Edition, s.Anchor, strconv.Itoa(s.Page), strconv.FormatInt(s.StartMS, 10), strconv.FormatInt(s.EndMS, 10), s.Path, s.Symbol, strconv.Itoa(s.Line), strconv.Itoa(s.LastLine)}
		for i, v := range row {
			row[i] = protectCell(v)
		}
		if err := writer.Write(row); err != nil {
			return "", err
		}
	}
	writer.Flush()
	return out.String(), writer.Error()
}

// readMaterialCSV 接收已限制大小的正文及字段到列下标的映射，返回表头、实际映射、书目、逐行问题或整包错误。
// 仅自动采用完全匹配的标准列名。缺少标题或定位数字错误不能在预览中暗自修正，用户可改映射或跳过该行。
func readMaterialCSV(text string, mapping map[string]int) ([]string, map[string]int, []domain.PublicMaterial, map[int]string, error) {
	reader := csv.NewReader(strings.NewReader(text))
	headers, err := reader.Read()
	if err != nil || len(headers) < 1 || len(headers) > 64 {
		return nil, nil, nil, nil, domain.ExchangeIssue("CSV 首行须为 1 至 64 列的表头")
	}
	native := headers[0] == materialColumns[0]
	if mapping == nil {
		mapping = map[string]int{}
		// 规范化后同名的列不能由最后一列覆盖前一列，保留列号供用户在预览中明确选择。
		seen := map[string]bool{}
		for i, name := range headers {
			name = strings.ToLower(strings.TrimSpace(name))
			if seen[name] {
				delete(mapping, name)
			} else if slices.Contains(materialColumns[1:], name) {
				mapping[name] = i
				seen[name] = true
			}
		}
	}
	used := map[int]bool{}
	for name, index := range mapping {
		if index < 0 || index >= len(headers) || used[index] || !slices.Contains(materialColumns[1:], name) {
			return nil, nil, nil, nil, domain.ExchangeIssue("每个字段须对应不同的有效列")
		}
		used[index] = true
	}
	var items []domain.PublicMaterial
	issues := map[int]string{}
	for {
		fields, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil || len(items) >= 200 {
			return nil, nil, nil, nil, domain.ExchangeIssue("请核对 CSV 引号、列数和记录数，最多 200 条")
		}
		// cell 接收字段名，返回对应文字或空串。仅对本程序导出的表格解除一层公式保护，不修改外部文件，无错误。
		cell := func(name string) string {
			index, ok := mapping[name]
			if !ok {
				return ""
			}
			value := fields[index]
			if native && strings.HasPrefix(value, "'") && protectCell(value[1:]) == value {
				return value[1:]
			}
			return value
		}
		// number 接收定位字段名，返回非负整数。空值代表未提供，非法数字写入本行问题，整行不可确认。
		number := func(name string) int64 {
			v := strings.TrimSpace(cell(name))
			if v == "" {
				return 0
			}
			n, err := strconv.ParseInt(v, 10, 54)
			if err != nil || n < 0 {
				issues[len(items)] = "页码、行号和毫秒必须是非负整数"
				return 0
			}
			return n
		}
		s := domain.MaterialSource{Format: cell("format"), Origin: cell("origin"), URL: cell("url"), Edition: cell("edition"), Anchor: cell("anchor"), Page: int(number("page")), StartMS: number("start_ms"), EndMS: number("end_ms"), Path: cell("path"), Symbol: cell("symbol"), Line: int(number("line")), LastLine: int(number("last_line"))}
		if s.Format == "" {
			s.Format = "other"
		}
		item := domain.PublicMaterial{Title: cell("title"), Subject: cell("subject"), Source: s, Tags: []string{}}
		if native {
			item.Ref = fields[0]
		}
		if tags := cell("tags"); tags != "" {
			for _, tag := range strings.Split(strings.ReplaceAll(tags, "，", ","), ",") {
				item.Tags = append(item.Tags, strings.TrimSpace(tag))
			}
		}
		items = append(items, item)
	}
	return headers, mapping, items, issues, nil
}
