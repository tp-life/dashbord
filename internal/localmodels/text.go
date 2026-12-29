package localmodels

import (
	"bytes"
	"encoding/binary"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// 固定使用单声道 24 千赫采样。
	SampleRate = 24000
	// 中文片段预留三十秒输出上限的余量，
	// 避免数字和日期展开后导致最后几个词被截断。
	MaxChunkRunesZH = 72
	// 英文按独立字符上限拆分。
	MaxChunkRunesEN = 200
	// 限制拆分下限，防止极短片段反复递归。
	MinSplitRunes = 8
	// 片段间插入约八十毫秒静音，避免两个词首尾紧贴。
	SubChunkPauseSamples = SampleRate * 80 / 1000
)

// detectTextLanguage 根据正文字符串 text 中汉字与拉丁词数量选择中文或英文，返回语言代码，不确定时默认中文。
func detectTextLanguage(text string) string {
	han := 0
	latinWords := 0
	inLatin := false
	for _, r := range text {
		if unicode.Is(unicode.Han, r) {
			han++
			inLatin = false
			continue
		}
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
			if !inLatin {
				latinWords++
				inLatin = true
			}
		} else {
			inLatin = false
		}
	}
	if han > 0 && han >= latinWords {
		return "zh"
	}
	if latinWords > 0 {
		return "en"
	}
	return "zh"
}

// normalizeSpeakText 规范化字符串 text 的换行、空白和不可见分隔符，返回清理后的正文，无错误。
func normalizeSpeakText(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	var b strings.Builder
	b.Grow(len(text))
	lastSpace := false
	for _, r := range text {
		if r == 0 || r == '\u200b' || r == '\ufeff' {
			continue
		}
		if unicode.IsSpace(r) {
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		b.WriteRune(r)
		lastSpace = false
	}
	return strings.TrimSpace(b.String())
}

// splitTextMidpoint 拆分正文字符串 text，返回左右两段和是否成功，长度不足或没有安全边界时返回假。
func splitTextMidpoint(text string) (string, string, bool) {
	runes := []rune(strings.TrimSpace(text))
	n := len(runes)
	if n <= MinSplitRunes {
		return text, "", false
	}
	mid := n / 2
	lo := n / 3
	hi := (n * 2) / 3
	if lo < 1 {
		lo = 1
	}
	if hi >= n {
		hi = n - 1
	}

	isMajorPunct := func(r rune) bool {
		return strings.ContainsRune("。！？!?；;", r)
	}
	isMinorPunct := func(r rune) bool {
		return strings.ContainsRune("，、,：:—）)]」』”’", r)
	}
	isBreakSafe := func(pos int) bool {
		if pos <= 0 || pos >= n {
			return false
		}
		prev, next := runes[pos-1], runes[pos]
		// 不在小数、连续数字或英文单词之间切分。
		if (unicode.IsDigit(prev) && (unicode.IsDigit(next) || next == '.' || next == ',')) ||
			((prev == '.' || prev == ',') && unicode.IsDigit(next)) {
			return false
		}
		if isASCIIAlpha(prev) && isASCIIAlpha(next) {
			return false
		}
		return true
	}

	bestCut := -1
	bestDist := n + 1
	pick := func(match func(rune) bool) {
		for i := lo; i <= hi; i++ {
			r := runes[i-1]
			if !match(r) || !isBreakSafe(i) {
				continue
			}
			d := i - mid
			if d < 0 {
				d = -d
			}
			if d < bestDist {
				bestDist = d
				bestCut = i
			}
		}
	}

	pick(isMajorPunct)
	if bestCut < 0 {
		pick(isMinorPunct)
	}
	if bestCut < 0 {
		pick(unicode.IsSpace)
	}
	if bestCut < 0 {
		// 从中点向两边寻找不打断词或数字的安全边界。
		for delta := 0; delta <= n/2; delta++ {
			for _, cand := range []int{mid + delta, mid - delta} {
				if cand >= 2 && cand <= n-2 && isBreakSafe(cand) {
					bestCut = cand
					break
				}
			}
			if bestCut > 0 {
				break
			}
		}
	}
	if bestCut < 0 {
		bestCut = mid
	}
	left := strings.TrimSpace(string(runes[:bestCut]))
	right := strings.TrimSpace(string(runes[bestCut:]))
	if left == "" || right == "" {
		return text, "", false
	}
	return left, right, true
}

// isASCIIAlpha 判断字符 r 是否为英文字母，返回布尔值，无错误。
func isASCIIAlpha(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

// maxRunesForLang 接收语言代码字符串 lang，返回单次推理的保守字符上限，无错误。
func maxRunesForLang(lang string) int {
	if strings.HasPrefix(strings.ToLower(lang), "zh") {
		return MaxChunkRunesZH
	}
	return MaxChunkRunesEN
}

// shouldPreSplit 接收正文及语言字符串，返回是否先切分以避免引擎截断，无错误。
func shouldPreSplit(text, lang string) bool {
	return utf8.RuneCountInString(text) > maxRunesForLang(lang)
}

// encodeFloat32ToWAV 将浮点样本切片 samples 和整数采样率 sampleRate 编码为单声道音频字节，越界样本限幅，无外部编码错误。
func encodeFloat32ToWAV(samples []float32, sampleRate int) []byte {
	const channels = 1
	dataBytes := len(samples) * 2
	var b bytes.Buffer
	b.Grow(44 + dataBytes)
	le := binary.LittleEndian

	b.WriteString("RIFF")
	_ = binary.Write(&b, le, uint32(36+dataBytes))
	b.WriteString("WAVEfmt ")
	_ = binary.Write(&b, le, uint32(16))
	_ = binary.Write(&b, le, uint16(1)) // 线性脉冲编码。
	_ = binary.Write(&b, le, uint16(channels))
	_ = binary.Write(&b, le, uint32(sampleRate))
	_ = binary.Write(&b, le, uint32(sampleRate*channels*2))
	_ = binary.Write(&b, le, uint16(channels*2))
	_ = binary.Write(&b, le, uint16(16))
	b.WriteString("data")
	_ = binary.Write(&b, le, uint32(dataBytes))

	var pair [2]byte
	for _, s := range samples {
		if math.IsNaN(float64(s)) {
			s = 0
		} else if s > 1 {
			s = 1
		} else if s < -1 {
			s = -1
		}
		v := int16(math.Round(float64(s) * 32767.0))
		le.PutUint16(pair[:], uint16(v))
		b.Write(pair[:])
	}
	return b.Bytes()
}
