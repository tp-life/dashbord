// Markdown 与工作簿仅交换一张书目表。不同外部格式先规范为相同单元格，再交给已有的列映射、公式防护和资料校验。
package practice

import (
	"encoding/csv"
	"fmt"
	"html"
	"strings"

	"dashbord/modules/practice/domain"
)

// tabularDocument 接收表头和记录，返回供映射器读取的有界 CSV 或错误。拒绝不齐整的行，避免后半行错位写入定位。
func tabularDocument(rows [][]string) (string, error) {
	if len(rows) < 2 || len(rows) > 201 || len(rows[0]) == 0 || len(rows[0]) > 64 {
		return "", domain.ExchangeIssue("请提供一行表头、1 至 200 条资料和至多 64 列")
	}
	var out strings.Builder
	w := csv.NewWriter(&out)
	for _, row := range rows {
		if len(row) != len(rows[0]) {
			return "", domain.ExchangeIssue("表格各行列数不一致，请核对空白列")
		}
		if err := w.Write(row); err != nil {
			return "", err
		}
		if out.Len() > 1<<20 {
			return "", domain.ExchangeIssue("表格内容超过 1 MiB，请分批导入")
		}
	}
	w.Flush()
	if out.Len() > 1<<20 {
		return "", domain.ExchangeIssue("表格内容超过 1 MiB，请分批导入")
	}
	return out.String(), w.Error()
}

// markdownTable 接收经过公式保护的二维表，返回一张纯文本 Markdown 表格，无外部错误。
// 对可能触发链接、图片、内联标签或分列的字符使用数值实体，保留单元格内部的换行和首尾空白。
func markdownTable(rows [][]string) string {
	var out strings.Builder
	for i, row := range rows {
		out.WriteString("|")
		for _, cell := range row {
			out.WriteString(" ")
			for offset, c := range cell {
				if strings.ContainsRune("&<>|[]()\\*`~_!\r\n\t", c) || c == ' ' && (offset == 0 || offset == len(cell)-1) {
					fmt.Fprintf(&out, "&#%d;", c)
				} else {
					out.WriteRune(c)
				}
			}
			out.WriteString(" |")
		}
		out.WriteByte('\n')
		if i == 0 {
			out.WriteString("|" + strings.Repeat(" --- |", len(row)) + "\n")
		}
	}
	return out.String()
}

// markdownCells 接收单行表格，返回解析后的单元格或边界错误。只识别竖线转义与字符实体，绝不解释 HTML 或外部资源。
func markdownCells(line string) ([]string, error) {
	text := strings.TrimSpace(line)
	if strings.HasPrefix(text, "|") {
		text = text[1:]
	}
	if strings.HasSuffix(text, "|") && !strings.HasSuffix(text, "\\|") {
		text = text[:len(text)-1]
	}
	var cells []string
	var current strings.Builder
	for i := 0; i < len(text); i++ {
		if text[i] == '\\' && i+1 < len(text) && text[i+1] == '|' {
			current.WriteByte('|')
			i++
			continue
		}
		if text[i] != '|' {
			current.WriteByte(text[i])
			continue
		}
		if len(cells) >= 63 {
			return nil, domain.ExchangeIssue("Markdown 表格最多 64 列")
		}
		cells = append(cells, html.UnescapeString(strings.TrimSpace(current.String())))
		current.Reset()
	}
	return append(cells, html.UnescapeString(strings.TrimSpace(current.String()))), nil
}

// readMarkdownTable 接收一张带分隔行的 Markdown 表格，返回映射用文本或格式错误。拒绝混入说明段落和多张表格，避免误导入无关内容。
func readMarkdownTable(text string) (string, error) {
	lines := strings.SplitN(strings.TrimSpace(text), "\n", 203)
	if len(lines) < 3 || len(lines) > 202 {
		return "", domain.ExchangeIssue("请只保留一张带表头和分隔行的 Markdown 表格，最多 200 条")
	}
	var rows [][]string
	for i, line := range lines {
		cells, err := markdownCells(line)
		if err != nil {
			return "", err
		}
		if i == 1 {
			if len(cells) != len(rows[0]) {
				return "", domain.ExchangeIssue("Markdown 表头与分隔行列数不一致")
			}
			for _, v := range cells {
				if d := strings.Trim(v, ":"); len(d) < 3 || strings.Trim(d, "-") != "" {
					return "", domain.ExchangeIssue("Markdown 第二行请使用 --- 分隔各列")
				}
			}
			continue
		}
		rows = append(rows, cells)
	}
	return tabularDocument(rows)
}
