// 学习资料聚合拥有用户录入的书目信息、来源定位和个人停点。关联只指向本模块的稳定目标及步骤号，
// 不把手填来源当作访问授权，也不读取原件、复制正文或修改原阅读器的进度。
package domain

import (
	"cmp"
	"encoding/hex"
	"errors"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

// MaterialSource 将来源版本和定位作为整体。原件改版时不能把另一端基于旧版的页码、行号或时间段套用到新版。
type MaterialSource struct {
	// 仓库弱引用仅用于本机核对。旧资料不生成该字段，提交版本和符号沿用既有定位字段。
	Repo string `json:"repo,omitempty"`
	// 与原件关联时只带所有者范围内的标记号和版本指纹。省略空值以保持旧同步载荷的摘要不变。
	Mark     string `json:"mark,omitempty"`
	Stamp    string `json:"stamp,omitempty"`
	Format   string `json:"format"`
	Origin   string `json:"origin"`
	URL      string `json:"url"`
	Edition  string `json:"edition"`
	Anchor   string `json:"anchor"`
	Page     int    `json:"page"`
	StartMS  int64  `json:"start_ms"`
	EndMS    int64  `json:"end_ms"`
	Path     string `json:"path"`
	Symbol   string `json:"symbol"`
	Line     int    `json:"line"`
	LastLine int    `json:"last_line"`
}

// MaterialLink 引用整个目标或其中一步。目标临时缺失时仍保留编号，重新同步或恢复后可再次显示。
type MaterialLink struct {
	Goal string `json:"goal"`
	Node string `json:"node"`
}

// MaterialProgress 仅表示学习者自己的进度。允许主动回读，不按页码或时间大小覆盖并发停点。
type MaterialProgress struct {
	// 使用可比较的零值维持并发合并语义，未使用媒体时旧修订的规范编码逐字节不变。
	Point  PlaybackPoint `json:"point,omitzero"`
	State  string        `json:"state"`
	Resume string        `json:"resume"`
}

// MaterialValue 是某一版本的全部便携内容。标签、关联和进度均可独立变化，删除通过新修订表示。
type MaterialValue struct {
	Outline  *MediaOutline    `json:"outline,omitempty"`
	Title    string           `json:"title"`
	Subject  string           `json:"subject"`
	Tags     []string         `json:"tags"`
	Source   MaterialSource   `json:"source"`
	Progress MaterialProgress `json:"progress"`
	Links    []MaterialLink   `json:"links"`
}

// MaterialCommand 通过操作号防重试，首次操作号同时作为资料号。父项是用户实际核对过的全部当前版本。
type MaterialCommand struct {
	ID       string        `json:"id"`
	Material string        `json:"material"`
	Parents  []string      `json:"parents"`
	Value    MaterialValue `json:"value"`
	Removed  bool          `json:"removed"`
	Citation *CardCitation `json:"citation,omitempty"`
}

// MaterialRevision 是可独立同步和恢复的资料修订，设备时间仅供展示，因果关系由父项决定。
type MaterialRevision struct {
	// 移除与反向修订引用同一个核对操作，便于乱序同步后识别半份回执。
	MatchRef string `json:"match_ref,omitempty"`
	// 核对操作只登记双方版本与选择。书目和恢复依据继续使用原资料历史，旧记录省略此字段。
	Match *MaterialMatch `json:"match,omitempty"`
	// 仅由导入事务登记公开内容摘要，不从普通编辑请求接受。保护点和书目按独立键同步，旧修订省略本字段。
	ImportKey  string `json:"import_key,omitempty"`
	UndoImport bool   `json:"undo_import,omitempty"`
	MaterialCommand
	Seq int64 `json:"seq"`
	At  int64 `json:"at"`
}

// MaterialState 保留完整历史，状态为可用、已移除、需要用户选择或缺少父版本。待核对时不把某一端的内容当成最终版本。
type MaterialState struct {
	Material  string             `json:"material"`
	Heads     []string           `json:"heads"`
	Value     MaterialValue      `json:"value"`
	History   []MaterialRevision `json:"history"`
	Status    string             `json:"status"`
	Citations []CitationState    `json:"citations,omitempty"`
}

// CompareMaterialLinks 接收两个关联，返回目标和步骤号的字典序比较结果，无错误。顺序独立于目标显示名称和设备语言。
func CompareMaterialLinks(a, b MaterialLink) int {
	return cmp.Or(cmp.Compare(a.Goal, b.Goal), cmp.Compare(a.Node, b.Node))
}

// normalized 无参数，返回规范顺序的独立副本，无外部错误。只消除顺序差异，不静默删除用户输入的重复项。
func (c MaterialCommand) normalized() MaterialCommand {
	// 目录随修订成为不可变快照。调用方继续编辑原命令时，不得透过指针或底层数组修改已生成的修订。
	if c.Value.Outline != nil {
		o := *c.Value.Outline
		o.Chapters = slices.Clone(o.Chapters)
		c.Value.Outline = &o
	}
	c.Value.Links = append([]MaterialLink{}, c.Value.Links...)
	c.Value.Tags = append([]string{}, c.Value.Tags...)
	c.Parents = append([]string{}, c.Parents...)
	slices.SortFunc(c.Value.Links, CompareMaterialLinks)
	slices.Sort(c.Value.Tags)
	slices.Sort(c.Parents)
	return c
}

// SameMaterial 接收两份资料，返回各字段是否一致，无错误。空集合与缺省集合等价。
func SameMaterial(a, b MaterialValue) bool {
	return a.Outline.same(b.Outline) && a.Title == b.Title && a.Subject == b.Subject && a.Progress == b.Progress && a.Source == b.Source && slices.Equal(a.Tags, b.Tags) && slices.Equal(a.Links, b.Links)
}

// Matches 接收用户请求，返回该操作是否已经原样完成，无外部错误。回执丢失后即使其他设备继续编辑，旧请求也不重复写入。
func (r MaterialRevision) Matches(c MaterialCommand) bool {
	c = c.normalized()
	return c.ID == r.ID && c.Material == r.Material && slices.Equal(c.Parents, r.Parents) && c.Removed == r.Removed && sameCitation(c.Citation, r.Citation) && SameMaterial(c.Value, r.Value)
}

// validate 无参数，返回资料格式与定位的错误。格式只用于选择字段，不能由此推断本机已安装解析器。
func (s MaterialSource) validate() error {
	if s.Mark != "" || s.Stamp != "" {
		return s.ValidateMark()
	}
	media, code, document := false, false, false
	switch s.Format {
	case "pdf", "markdown", "word", "ppt", "txt", "epub", "book":
		document = true
	case "video", "audio", "course", "podcast":
		media = true
	case "repository", "snippet":
		code = true
	case "web", "rss", "bookmark", "tutorial", "note", "excerpt", "qa", "bank", "deck", "route", "other":
	default:
		return errors.New("未知资料类型")
	}
	// 私有仓库定位失败时不得降级打开用户未核对的公共链接。入口行由源码能力给出，不允许手填偏移。
	if s.Repo != "" && (!code || !studyRecordUUID.MatchString(s.Repo) || !researchSHA.MatchString(s.Edition) ||
		!researchName.MatchString(s.Symbol) || !validSourcePosition(s.Path, s.Line) || s.LastLine != 0 || s.URL != "") {
		return errors.New("请核对仓库、完整提交号和函数位置，不能混用公开链接")
	}
	if len(s.URL) > 2048 || utf8.RuneCountInString(s.Origin) > 120 || utf8.RuneCountInString(s.Edition) > 160 || utf8.RuneCountInString(s.Anchor) > 500 || len(s.Path) > 512 || len(s.Symbol) > 256 {
		return errors.New("来源、版本或定位过长，请缩短后再保存")
	}
	if s.Page < 0 || s.Page > 10000000 || !document && s.Page != 0 {
		return errors.New("页码只适用于文档，须为正整数")
	}
	if s.StartMS < 0 || s.EndMS < 0 || s.StartMS > 1<<53-1 || s.EndMS > 1<<53-1 || s.EndMS != 0 && s.EndMS <= s.StartMS || !media && (s.StartMS != 0 || s.EndMS != 0) {
		return errors.New("音视频结束时间应晚于开始时间，请按毫秒填写")
	}
	if !code && (s.Path != "" || s.Symbol != "" || s.Line != 0 || s.LastLine != 0) || s.Line < 0 || s.Line > 100000000 || s.LastLine > 100000000 || s.LastLine != 0 && (s.Line == 0 || s.LastLine < s.Line) {
		return errors.New("请核对源码定位及起止行号")
	}
	// 只允许仓库内部相对路径，防止把设备目录当作便携引用。版本可填提交号，缺失时页面不宣称精确匹配。
	if s.Path != "" && (path.Clean(s.Path) != s.Path || s.Path == "." || s.Path == ".." || strings.HasPrefix(s.Path, "../") || strings.HasPrefix(s.Path, "/") || strings.HasPrefix(s.Path, "~") || strings.ContainsAny(s.Path, "\\:\x00")) {
		return errors.New("请填写仓库内相对路径，不要填写本机路径")
	}
	return nil
}

// Validate 无参数，返回修订和内容错误。父项存在性留到回放时验证，允许先收到解除关联、移除或恢复事件。
func (r MaterialRevision) Validate() error {
	if len(r.ID) != 36 || len(r.Material) != 36 || r.At <= 0 || r.Seq < 1 || r.Seq > 1<<53-1 || len(r.Parents) > 1024 || !validParents(r.ID, r.Parents) || !slices.IsSorted(r.Parents) || (r.ID == r.Material) != (r.Seq == 1) || (r.Seq == 1) != (len(r.Parents) == 0) || r.Seq == 1 && r.Removed {
		return errors.New("资料版本、操作号或父版本无效")
	}
	if !r.validMatch() {
		return errors.New("资料核对回执无效")
	}
	if !r.validImport() {
		return errors.New("资料导入标记无效")
	}
	if !r.Value.Outline.validFor(r.Value) {
		return errors.New("请核对课程文件版本、章节标题和时间范围，章节不可重叠，最多 200 章")
	}
	if !r.Value.Progress.Point.validFor(r.Value.Source) {
		return errors.New("请核对媒体版本、停点与时间范围，停点笔记最多 500 字")
	}
	if !validCitation(r.Citation, r.Seq, r.Removed) || !r.Citation.validMedia(r.Value) {
		return errors.New("卡片来源声明无效")
	}
	v := r.Value
	if strings.TrimSpace(v.Title) == "" || utf8.RuneCountInString(v.Title) > 160 || utf8.RuneCountInString(v.Subject) > 80 || utf8.RuneCountInString(v.Progress.Resume) > 500 {
		return errors.New("请填写资料名称，名称、学科、续学位置最多分别为 160、80、500 字")
	}
	switch v.Progress.State {
	case "new", "reading", "done":
	default:
		return errors.New("请选择有效的个人学习进度")
	}
	if len(v.Tags) > 32 || !slices.IsSorted(v.Tags) || len(v.Links) > 500 || !slices.IsSortedFunc(v.Links, CompareMaterialLinks) {
		return errors.New("标签最多 32 个，关联最多 500 处，请核对顺序")
	}
	for i, t := range v.Tags {
		if t == "" || strings.TrimSpace(t) != t || utf8.RuneCountInString(t) > 40 || strings.ContainsAny(t, ",，\n") || i > 0 && t == v.Tags[i-1] {
			return errors.New("标签不可重复，每个标签限 40 字")
		}
	}
	for i, l := range v.Links {
		if l.Goal == "" || len(l.Goal) > 128 || len(l.Node) > 128 || i > 0 && l == v.Links[i-1] {
			return errors.New("目标或步骤关联无效或重复")
		}
	}
	return v.Source.validate()
}

// ValidateMark 无参数，返回弱引用格式错误。独立定位和原件引用不能混用，避免借公开链接绕过原件复核。
func (s MaterialSource) ValidateMark() error {
	if _, err := hex.DecodeString(s.Stamp); err != nil || len(s.Stamp) != 64 || strings.ToLower(s.Stamp) != s.Stamp || !studyRecordUUID.MatchString(s.Mark) || (s.Format != "book" && s.Format != "rss" && s.Format != "bookmark") || s != (MaterialSource{Format: s.Format, Mark: s.Mark, Stamp: s.Stamp}) {
		return errors.New("请重新选择阅读标记，不能混用手填定位")
	}
	return nil
}

// NeedsCodeCheck 接收本资料已知修订 rows，返回本次是否新建或改动源码引用，无外部错误。
// 不改动定位的个人编辑和同号重放可以保留未克隆的弱引用，任何改绑均需重新核对。
func (c MaterialCommand) NeedsCodeCheck(rows []MaterialRevision) bool {
	next := c.Value.Source
	if next.Repo == "" {
		return false
	}
	for _, r := range rows {
		old := r.Value.Source
		if r.Matches(c) || r.Material == c.Material && slices.Contains(c.Parents, r.ID) && old.Repo == next.Repo && old.Edition == next.Edition && old.Path == next.Path && old.Symbol == next.Symbol && old.Line == next.Line {
			return false
		}
	}
	return true
}

// NeedsMarkCheck 接收本资料的已知修订，返回是否新建或改绑原件，无外部错误。
// 原样重试、沿用当前父项和离线解除不依赖原件可见性。后续写事务仍核对所有父项，不能据此绕过并发检查。
func (c MaterialCommand) NeedsMarkCheck(rows []MaterialRevision) bool {
	if c.Value.Source.Mark == "" {
		return false
	}
	for _, r := range rows {
		if r.Matches(c) || r.Material == c.Material && slices.Contains(c.Parents, r.ID) && r.Value.Source == c.Value.Source {
			return false
		}
	}
	return true
}
