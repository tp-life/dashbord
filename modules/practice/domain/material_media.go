// 学习资料内的媒体位置值对象。个人停点和片段引用分别随进度与卡片声明同步，原件、字幕正文、文件名和读取许可不进入领域。
package domain

import (
	"encoding/hex"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// PlaybackPoint 是本人明确保存的续播位置。零毫秒也可以作为有效起点，由非空文件版本区别于从未保存。
type PlaybackPoint struct {
	Version string `json:"version"`
	AtMS    int64  `json:"at_ms"`
	Note    string `json:"note,omitempty"`
}

// MediaClip 绑定媒体字节版本和左闭右开的区间。选自字幕时附上整轨版本与从一开始的段序号，手选区间没有字幕身份。
type MediaClip struct {
	Chapter string `json:"chapter,omitempty"`
	Version string `json:"version"`
	StartMS int64  `json:"start_ms"`
	EndMS   int64  `json:"end_ms"`
	Track   string `json:"track,omitempty"`
	Cue     int    `json:"cue,omitempty"`
}

// mediaVersion 接收文件摘要字符串，返回其是否为规范的三十二字节小写十六进制。非法文本直接拒绝，不接受路径或任意定位代码。
func mediaVersion(v string) bool {
	if len(v) != 64 || strings.ToLower(v) != v {
		return false
	}
	_, err := hex.DecodeString(v)
	return err == nil
}

// containsTime 接收起点和终点毫秒，返回是否落在资料允许的媒体范围内，无外部错误。
// 停点允许位于区间末尾，片段的非空约束另行校验。上限使用浏览器能精确交换的最大整数。
func (s MaterialSource) containsTime(start, end int64) bool {
	switch s.Format {
	case "audio", "video", "course", "podcast":
		return start >= s.StartMS && end >= start && end <= 1<<53-1 && (s.EndMS == 0 || end <= s.EndMS)
	}
	return false
}

// validFor 接收来源快照，返回个人位置是否有效。空对象与旧设备未提供字段等价，私有笔记须归属于具体文件版本。
func (p PlaybackPoint) validFor(s MaterialSource) bool {
	return p == (PlaybackPoint{}) || mediaVersion(p.Version) && s.containsTime(p.AtMS, p.AtMS) &&
		utf8.RuneCountInString(p.Note) <= 500 && !strings.ContainsRune(p.Note, 0)
}

// valid 接收空参数，返回制卡时间与字幕身份是否完整。轨道与序号必须成对，避免将另一个文件的同序号字幕当作原句。
func (c MediaClip) valid() bool {
	return (c.Chapter == "" || chapterIdentity.MatchString(c.Chapter)) && mediaVersion(c.Version) && c.StartMS >= 0 && c.EndMS > c.StartMS && c.EndMS <= 1<<53-1 &&
		(c.Track == "" && c.Cue == 0 || mediaVersion(c.Track) && c.Cue > 0 && c.Cue <= 50000)
}

// matches 接收当前资料快照，返回时间边界和已绑定文件是否均匹配，无外部错误。
// 片段卡和训练题共用同一范围校验。未记录停点时由本次用户选取的原件决定版本。
func (c MediaClip) matches(v MaterialValue) bool {
	if v.Outline != nil && c.Version != v.Outline.Version {
		return false
	}
	// 仅在新建时按当时目录核对完整包含，历史卡片与试卷继续使用各自的原始范围。
	if c.Chapter != "" {
		ch, ok := v.Outline.index()[c.Chapter]
		if !ok || ch.StartMS > c.StartMS || ch.EndMS < c.EndMS {
			return false
		}
	}
	return c.valid() && v.Source.containsTime(c.StartMS, c.EndMS) &&
		(v.Progress.Point.Version == "" || v.Progress.Point.Version == c.Version)
}

// validMedia 接收当前资料值，返回声明能否应用。制卡操作才能创建片段，解绑、普通引用和文本章节不能附带隐式播放指令。
func (c *CardCitation) validMedia(v MaterialValue) bool {
	if c == nil || c.Clip == (MediaClip{}) {
		return true
	}
	clip := c.Clip
	return !c.Detach && c.CreationKey != "" && c.Section == "" && clip.matches(v)
}

// requestKey 接收原有制卡摘要字符串，返回绑定完整片段后的防重键。值对象只包含整数和字符串，序列化没有外部错误。
// 旧卡沿用原摘要，避免客户端重发旧请求时被误判成修改了内容。
func (c MediaClip) requestKey(key string) string {
	if c == (MediaClip{}) {
		return key
	}
	raw, _ := json.Marshal(c)
	return stableKey("practice-clip-v1", key, string(raw))
}
