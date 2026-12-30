// 外部卡片文本只做数据转换。标签、声音、图片和模板均不作为浏览器指令执行，也不会在预览时请求外站。
package practice

import (
	"encoding/csv"
	"html"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"dashbord/modules/practice/domain"
	xhtml "golang.org/x/net/html"
)

// cardColumns 使用从一开始的列号，零表示忽略。Anki 笔记标签独立于字段，不能用外部列指定本地牌组号。
type cardColumns struct {
	Front int `json:"front"`
	Back  int `json:"back"`
	Tags  int `json:"tags"`
}

var soundMark = regexp.MustCompile(`(?i)\[sound:[^\]\r\n]+\]`)

// plainCardField 接收原始字段、是否来自 HTML 和媒体提示，返回纯文本。保留换行，忽略脚本、样式和外部资源，不访问磁盘，无外部错误。
func plainCardField(src string, rich bool, media *bool) string {
	if rich {
		var out strings.Builder
		z := xhtml.NewTokenizer(strings.NewReader(src))
		skip := ""
		for {
			typ := z.Next()
			if typ == xhtml.ErrorToken {
				break
			}
			if typ == xhtml.TextToken {
				if skip == "" {
					out.Write(z.Text())
				}
				continue
			}
			if typ != xhtml.StartTagToken && typ != xhtml.SelfClosingTagToken && typ != xhtml.EndTagToken {
				continue
			}
			raw, _ := z.TagName()
			name := string(raw)
			if skip != "" {
				if typ == xhtml.EndTagToken && name == skip {
					skip = ""
				}
				continue
			}
			switch name {
			case "script", "style", "iframe", "object", "template":
				if typ == xhtml.StartTagToken {
					skip = name
				}
			case "img", "audio", "video", "source", "svg":
				*media = true
			case "br":
				out.WriteByte('\n')
			case "div", "p", "li", "tr":
				if typ == xhtml.EndTagToken {
					out.WriteByte('\n')
				}
			}
		}
		src = out.String()
	}
	// 本地卡背使用 Markdown 渲染。移除媒体引用，禁止把外来 HTML 重新解释为可自动请求资源的标签。
	if soundMark.MatchString(src) {
		*media = true
		src = soundMark.ReplaceAllString(src, "")
	}
	if strings.Contains(src, "![") {
		*media = true
		src = strings.ReplaceAll(src, "![", "！[")
	}
	return strings.TrimSpace(src)
}

// mapNote 接收笔记的字段、列映射、是否含 HTML 和原始属性，返回经过降级的普通卡候选。越界或重复映射仅影响当前行。
func mapNote(fields []string, m cardColumns, rich bool, c domain.IncomingCard) domain.IncomingCard {
	if m.Front < 1 || m.Front > len(fields) || m.Back < 0 || m.Back > len(fields) || m.Tags < 0 || m.Tags > len(fields) || m.Front == m.Back || m.Front == m.Tags || m.Back != 0 && m.Back == m.Tags {
		c.Issue = "请核对正反面及标签列，列号越界或重复"
		return c
	}
	c.Front = plainCardField(fields[m.Front-1], rich, &c.Media)
	if m.Back > 0 {
		c.Back = plainCardField(fields[m.Back-1], rich, &c.Media)
	}
	if m.Tags > 0 {
		c.Tags = append(c.Tags, strings.Fields(fields[m.Tags-1])...)
	}
	return c
}

// parseCardTSV 接收 UTF-8 文本和可选列映射，返回外部行、最终映射和格式错误。只读取制表符文件，双引号包裹的换行按单个字段处理。
func parseCardTSV(text string, mapping *cardColumns) ([]domain.IncomingCard, cardColumns, error) {
	var out []domain.IncomingCard
	var columns cardColumns
	if !utf8.ValidString(text) || strings.ContainsRune(text, 0) || len(text) > 2<<20 {
		return nil, columns, domain.ExchangeIssue("请提供 2 MiB 以内的 UTF-8 卡片文本")
	}
	text = strings.TrimPrefix(text, "\ufeff")
	directives := map[string]string{}
	for strings.HasPrefix(text, "#") {
		line, rest, _ := strings.Cut(text, "\n")
		key, value, ok := strings.Cut(strings.TrimSuffix(line, "\r"), ":")
		if strings.Contains(line, "\t") && (!ok || !strings.EqualFold(key, "#columns")) {
			break
		}
		if ok {
			directives[strings.ToLower(key)] = strings.TrimSpace(value)
		}
		text = rest
	}
	// 通用表头会复制到每一行，必须先限长，避免少量声明在预览中放大数百倍。
	if len(directives["#tags"]) > 4096 || len(directives["#columns"]) > 16384 {
		return nil, columns, domain.ExchangeIssue("请缩短列名与公共标签")
	}
	if sep := strings.ToLower(directives["#separator"]); sep != "" && sep != "tab" {
		return nil, columns, domain.ExchangeIssue("请从 Anki 导出制表符分隔的文本")
	}
	deck, _ := strconv.Atoi(directives["#deck column"])
	model, _ := strconv.Atoi(directives["#notetype column"])
	guid, _ := strconv.Atoi(directives["#guid column"])
	tags, _ := strconv.Atoi(directives["#tags column"])
	rich := strings.EqualFold(directives["#html"], "true")
	labels := strings.Split(directives["#columns"], "\t")
	reader := csv.NewReader(strings.NewReader(text))
	reader.Comma = '\t'
	reader.FieldsPerRecord = -1

	for {
		fields, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil || len(fields) > 64 || len(out) >= 500 {
			return nil, columns, domain.ExchangeIssue("请核对 TSV 引号和列数，最多 500 条、64 列")
		}
		if len(out) == 0 {
			// 外部声明的牌组、模型、编号不参与题面推断。无指令的三列表保留旧版正面、背面、标签约定。
			if tags == 0 && len(fields) == 3 && deck == 0 && model == 0 && guid == 0 && len(labels) < 3 {
				tags = 3
			}
			columns.Tags = tags
			for i := 1; i <= len(fields); i++ {
				if i == tags || i == deck || i == model || i == guid {
					continue
				}
				if columns.Front == 0 {
					columns.Front = i
				} else {
					columns.Back = i
					break
				}
			}
			if mapping != nil {
				columns = *mapping
			}
		}
		c := domain.IncomingCard{Deck: directives["#deck"], Model: directives["#notetype"]}
		if deck > 0 && deck <= len(fields) {
			c.Deck = fields[deck-1]
		}
		if model > 0 && model <= len(fields) {
			c.Model = fields[model-1]
		}
		c.Kind = ankiCardKind(c.Model)
		c.Deck = truncateRunes(c.Deck, 128)
		c.Model = truncateRunes(c.Model, 128)
		c.Tags = strings.Fields(directives["#tags"])
		for i := range fields {
			label := "列 " + strconv.Itoa(i+1)
			if i < len(labels) && labels[i] != "" {
				label = truncateRunes(labels[i], 64)
			}
			c.Fields = append(c.Fields, label)
		}
		m := columns
		if mapping == nil && tags == 3 && len(fields) == 2 && directives["#tags column"] == "" {
			m.Tags = 0
		}
		if len(fields) < 2 && mapping == nil {
			c.Issue = "至少需要两列，可在末尾添加制表符"
		}
		// 仅识别本模块导出文件自己的保护前缀，外部 Anki 文件的普通单引号仍是标签的一部分。
		if directives["#practice-tags"] == "escaped-v1" && m.Tags == tags && tags > 0 && tags <= len(fields) && strings.HasPrefix(fields[tags-1], "'") {
			fields[tags-1] = strings.TrimPrefix(fields[tags-1], "'")
		}
		out = append(out, mapNote(fields, m, rich, c))
	}
	return out, columns, nil
}

// ankiField 接收纯文本正反面，返回只含转义文字和换行的 HTML，无错误。制表符、首字符与声音语法按字符实体保留，避免导出文件激活公式或媒体。
func ankiField(value string) string {
	value = html.EscapeString(strings.TrimSpace(value))
	value = strings.NewReplacer("\n", "<br>", "\t", "&#9;", "\r", "&#13;", "[", "&#91;").Replace(value)
	if value != "" && strings.ContainsAny(value[:1], "#=+-@") {
		value = "&#" + strconv.Itoa(int(value[0])) + ";" + value[1:]
	}
	return value
}

// ankiTags 接收本地标签列表，返回用空格分隔的 Anki 标签。含空白字符的单个标签变为下划线形式，无外部错误。
func ankiTags(tags []string) string {
	out := []string{}
	for _, t := range tags {
		out = append(out, strings.Join(strings.Fields(t), "_"))
	}
	return strings.Join(out, " ")
}

// ankiCardKind 接收外部笔记类型名，返回支持的固定类型或默认问答，无错误。自定义模板依旧通过正文识别挖空。
func ankiCardKind(model string) string {
	switch strings.ToLower(model) {
	case "cloze", "practice cloze":
		return "cloze"
	case "practice concept":
		return "concept"
	default:
		return "qa"
	}
}
