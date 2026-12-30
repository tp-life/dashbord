// 私有学习内容库以独立版本保存本人选定的文本。复习时固定原版并追加作答，绝不回写来源、授予掌握度或执行正文。
package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// LibraryUnit 固定一个可独立回忆的单元。提示与参考分离，让学习者能在揭示正文前先完成复述。
type LibraryUnit struct {
	Prompt    string `json:"prompt"`
	Reference string `json:"reference"`
}

// LibraryContent 是可以主动交换的最小正文。私有标签、原始标识、收藏、归档和学习过程均不在此类型中。
type LibraryContent struct {
	Kind    string        `json:"kind"`
	Title   string        `json:"title"`
	Summary string        `json:"summary,omitempty"`
	Units   []LibraryUnit `json:"units"`
}

// LibraryInput 是本人确认的操作。保存引用父版本，开始学习引用固定版本，作答只引用对应学习场次。
type LibraryInput struct {
	ID       string          `json:"id"`
	Action   string          `json:"action"`
	Parent   string          `json:"parent,omitempty"`
	Content  *LibraryContent `json:"content,omitempty"`
	Tags     []string        `json:"tags,omitempty"`
	Favorite bool            `json:"favorite,omitempty"`
	Archived bool            `json:"archived,omitempty"`
	Position int             `json:"position,omitempty"`
	Answer   string          `json:"answer,omitempty"`
	Grade    int             `json:"grade,omitempty"`
}

// LibraryEvent 的分类、版本、容量和时间只由领域生成。版本并发保留分支，作答按操作号并集，不依赖同秒时间先后。
type LibraryEvent struct {
	LibraryInput
	Kind string `json:"kind"`
	Root string `json:"root"`
	Seq  int    `json:"seq"`
	Size int    `json:"size"`
	At   int64  `json:"at"`
}

// Private 无参数，返回是否受到面试授权限制。运行记录与正文使用同一分类，乱序同步时无需读取尚未到达的父项。
func (e LibraryEvent) Private() bool { return privateLibraryKind(e.Kind) }

// privateLibraryKind 接收分类字符串 kind，返回是否需要额外的私人许可，无存储操作或错误。
func privateLibraryKind(kind string) bool { return kind == "interview" || kind == "design" }

// ExportPreview 接收已校验的正文，返回供核对的正文、摘要和非私有内容的兼容文件版本，无外部错误。
// 私人内容不生成可直接导入的文件，下载须另行指定当前工作区的记录和授权。
func (c LibraryContent) ExportPreview() LibraryPackage {
	p := c.Pack()
	if privateLibraryKind(c.Kind) {
		p.Format = ""
	}
	return p
}

// libraryKind 接收内容类别字符串，返回是否为声明性内容类型。未知扩展不能借导入触发运行器。
func libraryKind(kind string) bool {
	return slices.Contains([]string{"route", "course", "question", "solution", "interview", "design", "research", "project", "deck", "custom"}, kind)
}

// Validate 无参数，返回正文校验错误。按实际字节限制整个版本，给同步信封和个人元数据保留空间。
func (c LibraryContent) Validate() error {
	if !libraryKind(c.Kind) || !validLabels([]string{c.Title}, 1, 120) || len(c.Summary) > 16384 || len(c.Units) < 1 || len(c.Units) > 200 {
		return errors.New("请核对内容类型、标题、简介与单元数量（1 至 200）")
	}
	for _, u := range c.Units {
		if strings.TrimSpace(u.Prompt) == "" || strings.TrimSpace(u.Reference) == "" || len(u.Prompt) > 32768 || len(u.Reference) > 65536 {
			return errors.New("每个单元需填写回忆问题和参考内容，分别不超过 32 KiB 和 64 KiB")
		}
	}
	raw, err := json.Marshal(c)
	if err != nil || len(raw) > 512*1024 {
		return errors.New("单份内容不能超过 512 KiB，请拆成多份")
	}
	return nil
}

// Validate 无参数，独立检查操作形状并返回首个错误。所有父子关系另行校验，防止隐藏字段进入归档或把敏感作答伪装成普通版本。
func (e LibraryEvent) Validate() error {
	bad := errors.New("内容库记录编号、类型或版本关系无效")
	if !libraryKind(e.Kind) || !studyRecordUUID.MatchString(e.ID) || !studyRecordUUID.MatchString(e.Root) || e.At <= 0 || e.Size < 1 || e.Size > 200 || e.Seq < 1 || e.Seq > 1000000 {
		return bad
	}
	if e.Parent == "" {
		if e.Action != "save" || e.Root != e.ID || e.Seq != 1 || e.Archived {
			return bad
		}
	} else if !studyRecordUUID.MatchString(e.Parent) || e.Parent == e.ID || e.Root == e.ID {
		return bad
	}
	if e.Action != "recall" && (e.Answer != "" || e.Grade != 0 || e.Position != 0) {
		return bad
	}
	if e.Action != "save" && (e.Content != nil || len(e.Tags) != 0 || e.Favorite || e.Archived) {
		return bad
	}
	switch e.Action {
	case "save":
		if e.Content == nil || e.Content.Kind != e.Kind || e.Size != len(e.Content.Units) || e.Parent != "" && e.Seq == 1 {
			return bad
		}
		if !validLabels(e.Tags, 12, 40) {
			return errors.New("标签不超过 12 个，每个最多 40 字，不能重复")
		}
		return e.Content.Validate()
	case "start":
		return nil
	case "recall":
		if e.Position < 0 || e.Position >= e.Size || e.Grade < 1 || e.Grade > 4 || strings.TrimSpace(e.Answer) == "" || len(e.Answer) > 32768 {
			return errors.New("请填写本次复述并选择 1 至 4 档自评")
		}
		return nil
	}
	return bad
}

// CheckParent 接收父记录，返回血缘或权限错误。禁止更改类别绕过授权，归档不影响已开始的学习，旧版本允许重新开始。
func (e LibraryEvent) CheckParent(p LibraryEvent) error {
	if e.Parent == p.ID && p.ID != "" && e.Kind == p.Kind && e.Root == p.Root {
		if e.Action == "save" && p.Action == "save" && e.Seq == p.Seq+1 {
			return nil
		}
		if e.Size == p.Size && e.Seq == p.Seq && ((e.Action == "start" && p.Action == "save" && !p.Archived) || (e.Action == "recall" && p.Action == "start")) {
			return nil
		}
	}
	return errors.New("内容版本、学习场次或单元已失效，请检查归档与同步状态")
}

// NewLibraryEvent 接收用户输入、已读取的父记录和服务端时间戳，返回待提交操作或领域错误。复制使用空父号，原始进度不会被转移。
func NewLibraryEvent(in LibraryInput, p LibraryEvent, at int64) (LibraryEvent, error) {
	if len(in.Tags) == 0 {
		in.Tags = nil
	}
	e := LibraryEvent{LibraryInput: in, Root: p.Root, Kind: p.Kind, Size: p.Size, Seq: p.Seq, At: at}
	if in.Action == "save" && in.Content != nil {
		e.Kind = in.Content.Kind
		e.Size = len(in.Content.Units)
		e.Seq++
		if in.Parent == "" {
			e.Root = in.ID
		}
	}
	if err := e.Validate(); err != nil {
		return e, err
	}
	if in.Parent != "" {
		return e, e.CheckParent(p)
	}
	return e, nil
}

// LibraryPackage 只交换单份本人核对过的正文，摘要用于发现传输损坏，不能证明发布者身份。
type LibraryPackage struct {
	Format   string         `json:"format"`
	Content  LibraryContent `json:"content"`
	Checksum string         `json:"checksum"`
}

// Pack 无参数，返回正文交换文件。纯文本和固定字段可以确定性编码，不包含可执行入口。
func (c LibraryContent) Pack() LibraryPackage {
	data, _ := json.Marshal(c)
	digest := sha256.Sum256(data)
	return LibraryPackage{Format: "practice.library.v1", Content: c, Checksum: hex.EncodeToString(digest[:])}
}

// Check 无参数，返回版本、完整性或字段错误。导入始终产生可取消的草案，不替换已有版本。
func (p LibraryPackage) Check() error {
	if p.Format != "practice.library.v1" || p.Content.Pack().Checksum != p.Checksum {
		return errors.New("内容库文件版本不支持或校验失败")
	}
	return p.Content.Validate()
}

// LibraryDownload 是内容库单次文件核对。只接收不可变版本号和预览摘要，授权不落库、不随设置或备份继承。
type LibraryDownload struct {
	ID       string `json:"id"`
	Checksum string `json:"checksum"`
	Reviewed bool   `json:"reviewed"`
	Private  bool   `json:"private"`
}

// Package 接收当前工作区查出的记录 rows，返回可供本次下载的纯正文包或版本、授权错误。
// 预览只返回可见正文的摘要。正式下载必须与刚才核对的内容完全相同，不能用复述、学习场次或其他引用代替。
func (d LibraryDownload) Package(rows []LibraryEvent) (LibraryPackage, error) {
	if d.ID == "" || len(rows) != 1 || rows[0].ID != d.ID || rows[0].Action != "save" || rows[0].Content == nil {
		return LibraryPackage{}, errors.New("内容版本已不可用，请重新选择")
	}
	e := rows[0]
	if err := e.Validate(); err != nil {
		return LibraryPackage{}, err
	}
	pack := e.Content.Pack()
	if d.Checksum == "" || pack.Checksum != d.Checksum || !d.Reviewed || e.Private() != d.Private {
		return LibraryPackage{}, errors.New("请重新核对正文和本次私人内容导出许可")
	}
	return pack, nil
}
