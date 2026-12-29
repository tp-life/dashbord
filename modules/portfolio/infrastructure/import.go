// 本机导入只读取用户提交的表格，不访问外部链接，不运行公式、宏或嵌入对象。
package infrastructure

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"dashbord/modules/portfolio/domain"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
)

// sheetText 兼容普通字符串和由富文本组成的单元格。
type sheetText struct {
	Text string   `xml:"t"`
	Runs []string `xml:"r>t"`
}

// value 无参数，返回扁平文本，无外部错误。
func (s sheetText) value() string { return s.Text + strings.Join(s.Runs, "") }

// Table 保存表头和原始行供重新映射，指纹按原文件字节确定。
type Table struct {
	Header []string
	Rows   [][]string
	Digest string
}

// ReadTable 输入 CSV 或 XLSX 原始字节，返回本机解析预览。限制压缩后大小、展开体积、行列数，格式异常停止。
func ReadTable(data []byte) (Table, error) {
	var t Table
	var rows [][]string
	var err error
	if len(data) > 2<<20 {
		return t, errors.New("文件过大，请分批导入")
	}
	if bytes.HasPrefix(data, []byte("PK")) {
		rows, err = xlsx(data)
	} else {
		rd := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, []byte{239, 187, 191})))
		rd.TrimLeadingSpace = true
		rows, err = rd.ReadAll()
	}
	if err != nil {
		return t, err
	}
	if len(rows) < 2 || len(rows) > 5001 || len(rows[0]) > 128 {
		return t, errors.New("需要表头和 1 至 5000 条记录，最多 128 列")
	}
	t.Header = rows[0]
	t.Rows = rows[1:]
	t.Digest = fmt.Sprintf("%x", sha256.Sum256(data))
	return t, nil
}

// xlsx 输入压缩文件，返回首张表按列坐标还原的二维文本。只读取必要 XML，不解压到文件系统。
func xlsx(data []byte) ([][]string, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	var shared struct {
		Items []sheetText `xml:"si"`
	}
	var sheet struct {
		Rows []struct {
			Cells []struct {
				Pos     string    `xml:"r,attr"`
				Type    string    `xml:"t,attr"`
				Value   string    `xml:"v"`
				Inline  sheetText `xml:"is"`
				Formula *string   `xml:"f"`
			} `xml:"c"`
		} `xml:"sheetData>row"`
	}
	remaining := int64(8 << 20)
	for _, f := range z.File {
		var dst any
		switch f.Name {
		case "xl/sharedStrings.xml":
			dst = &shared
		case "xl/worksheets/sheet1.xml":
			dst = &sheet
		default:
			continue
		}
		r, err := f.Open()
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(io.LimitReader(r, remaining+1))
		r.Close()
		remaining -= int64(len(b))
		if err != nil || remaining < 0 || xml.Unmarshal(b, dst) != nil {
			return nil, errors.New("工作表损坏或超过展开上限")
		}
	}
	var result [][]string
	for _, row := range sheet.Rows {
		var values []string
		for _, cell := range row.Cells {
			col := 0
			for _, ch := range cell.Pos {
				if ch < 'A' || ch > 'Z' {
					break
				}
				col = col*26 + int(ch-'A'+1)
				if col > 128 {
					return nil, errors.New("列数超过上限")
				}
			}
			if col < 1 || cell.Formula != nil {
				return nil, errors.New("请将公式转换为静态值并核对列号")
			}
			for len(values) < col {
				values = append(values, "")
			}
			v := cell.Value
			switch cell.Type {
			case "s":
				n, err := strconv.Atoi(v)
				if err != nil || n < 0 || n >= len(shared.Items) {
					return nil, errors.New("工作表字符串索引无效")
				}
				v = shared.Items[n].value()
			case "inlineStr":
				v = cell.Inline.value()
			}
			values[col-1] = v
		}
		result = append(result, values)
	}
	return result, nil
}

// ImportRequest 允许用户重新指定每个业务字段的列序号，并按原文件行号跳过重叠项。
type ImportRequest struct {
	Data                            []byte
	Account, Zone, Source, Currency string
	Map                             map[string]int
	Skip                            []int
}

// ImportResult 仅供当前请求显示，预览不会改变账本。
type ImportResult struct {
	Header []string
	Map    map[string]int
	Batch  domain.Batch
	Issues map[int]string
	Rows   []int
}

// ParseImport 输入文件及列映射，返回规范化批次、原行号和逐行异常。未知日期或业务必须人工核对，不猜测买卖方向。
func ParseImport(req ImportRequest) (ImportResult, error) {
	t, err := ReadTable(req.Data)
	if err != nil {
		return ImportResult{}, err
	}
	loc, err := time.LoadLocation(req.Zone)
	if err != nil || req.Zone == "" {
		return ImportResult{}, errors.New("请选择有效时区")
	}
	out := ImportResult{Header: t.Header, Map: req.Map, Issues: map[int]string{}, Batch: domain.Batch{File: req.Account + ":" + t.Digest}}
	if req.Map == nil {
		out.Map = map[string]int{}
		for i, key := range t.Header {
			key = strings.TrimSpace(key)
			// 交割单的日期和时钟可能分列。已有完整日期时间时保留它，不能被同名列无提示覆盖。
			if key == "成交时间" && slices.Contains(t.Header, "成交日期") {
				key = "Clock"
			}
			if alias := map[string]string{"成交均价": "Price", "证券数量": "Qty", "操作": "Kind", "委托方向": "Kind", "合同编号": "External", "佣金": "Commission", "过户费": "TransferFee", "印花税": "Tax", "币种名称": "Currency", "Date(UTC)": "At", "Date(UTC+8)": "At", "Time": "At", "Trade ID": "External", "TradeId": "External", "Symbol": "Ref", "Pair": "Ref", "Instrument": "Ref", "Side": "Kind", "Direction": "Kind", "Executed": "Qty", "Quantity": "Qty", "Trading Fee": "Fee", "Fee Coin": "FeeCurrency", "Position Side": "Side", "行业": "Industry"}[key]; alias != "" && (key != "Side" || !slices.Contains(t.Header, "Kind")) {
				key = alias
			}
			name := map[string]string{"日期": "At", "成交时间": "At", "成交日期": "At", "方向": "Kind", "买卖方向": "Kind", "业务": "Kind", "证券代码": "Ref", "标的": "Ref", "成交数量": "Qty", "数量": "Qty", "价格": "Price", "成交价格": "Price", "金额": "Amount", "手续费": "Fee", "费用币种": "FeeCurrency", "税费": "Tax", "币种": "Currency", "成交编号": "External", "交易ID": "External", "备注": "Note"}[key]
			if name == "" {
				name = key
			}
			out.Map[name] = i
		}
	}
	skip := map[int]bool{}
	for _, n := range req.Skip {
		skip[n] = true
	}
	for i, row := range t.Rows {
		line := i + 2
		if skip[line] {
			continue
		}
		// get 输入字段名，返回映射列文本。空列保留未知，不读取相邻字段填补。
		get := func(k string) string {
			if n, ok := out.Map[k]; ok && n >= 0 && n < len(row) {
				return strings.TrimSpace(row[n])
			}
			return ""
		}
		e := domain.Entry{Row: line, Review: get("Review"), Industry: get("Industry"), Account: req.Account, Kind: get("Kind"), Ref: get("Ref"), Qty: get("Qty"), Price: get("Price"), Fee: get("Fee"), FeeCurrency: get("FeeCurrency"), FeeRate: get("FeeRate"), Tax: get("Tax"), Currency: get("Currency"), Amount: get("Amount"), Note: get("Note"), Source: req.Source, External: get("External"), Side: get("Side"), Mode: get("Mode"), MarginMode: get("MarginMode"), Multiplier: get("Multiplier"), Settlement: get("Settlement"), Leverage: get("Leverage"), Other: get("Other"), To: get("To")}
		// 费用明细相加只在没有总手续费时进行，同时存在时提示消除映射歧义，避免重复扣款。
		if get("Commission") != "" || get("TransferFee") != "" {
			a, ea := domain.Parse(get("Commission"))
			b, eb := domain.Parse(get("TransferFee"))
			if ea != nil || eb != nil || e.Fee != "" || strings.HasPrefix(get("Commission"), "-") || strings.HasPrefix(get("TransferFee"), "-") {
				out.Issues[line] = "请核对费用，手续费总额和明细只能选择一种"
			} else {
				e.Fee = a.Add(b).String()
			}
		}
		if e.Currency == "人民币" {
			e.Currency = "CNY"
		}
		if e.Currency == "" {
			e.Currency = req.Currency
		}
		if k := map[string]string{"买入": "buy", "证券买入": "buy", "卖出": "sell", "证券卖出": "sell", "入金": "deposit", "出金": "withdraw", "分红": "dividend", "拆股": "split", "配股": "rights"}[e.Kind]; k != "" {
			e.Kind = k
		}
		e.Kind = strings.ToLower(e.Kind)
		e.Side = strings.ToLower(e.Side)
		rawTime := get("At")
		if clock := get("Clock"); clock != "" {
			rawTime += " " + clock
		}
		if col, ok := out.Map["At"]; ok && col >= 0 && col < len(t.Header) {
			if t.Header[col] == "Date(UTC)" {
				loc = time.UTC
			} else if t.Header[col] == "Date(UTC+8)" {
				loc = time.FixedZone("UTC+8", 8*3600)
			}
		}
		for _, layout := range []string{time.RFC3339Nano, "20060102 15:04:05", "20060102 150405", "2006-01-02 15:04:05", "2006/01/02 15:04:05", time.DateOnly, "20060102"} {
			if at, err := time.ParseInLocation(layout, rawTime, loc); err == nil {
				e.At = at
				break
			}
		}
		if e.At.IsZero() || e.Kind == "" || e.Source == "" {
			out.Issues[line] = "时间、方向或来源缺失，Excel 日期请先转成日期文本"
		}
		for _, n := range []string{e.Qty, e.Price, e.Amount, e.Fee, e.Tax, e.FeeRate} {
			if _, err := domain.Parse(n); err != nil {
				out.Issues[line] = err.Error()
			}
		}
		out.Batch.Entries = append(out.Batch.Entries, e)
		out.Rows = append(out.Rows, line)
	}
	return out, nil
}
