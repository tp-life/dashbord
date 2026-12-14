package notes

import (
	"context"
	"strings"
	"testing"
	"time"
)

type fakeCal struct{ now time.Time }

func (f fakeCal) Range(from, to time.Time) ([]CalendarItem, error) {
	return []CalendarItem{
		{Title: "周会 <b>", Start: f.now.Add(time.Hour), End: f.now.Add(2 * time.Hour)},
		{Title: "假期", Start: dayStart(f.now), End: dayStart(f.now).AddDate(0, 0, 2), AllDay: true},
	}, nil
}
func (f fakeCal) Event(id string) (CalendarItem, bool) {
	if id != "ev1" {
		return CalendarItem{}, false
	}
	return CalendarItem{Title: "发版", Start: time.Date(2026, 12, 4, 15, 0, 0, 0, time.Local)}, true
}
func (fakeCal) Location() *time.Location { return time.Local }

func TestRichTagsAllowlist(t *testing.T) {
	md := `<span data-color="red">红</span> <mark data-color="yellow">黄</mark> <u>下划线</u> <time datetime="2026-12-01">12月1日</time>
<span style="color:red" onclick="x()">坏</span> <script>alert(1)</script> <span data-color="evil">x</span>

<div data-calendar="upcoming"></div>

<div onclick="x"></div>

<span data-event="ev1">旧标题</span> <span data-event="gone">保留</span>
`
	body, err := RenderBody(md, PageOptions{Calendar: fakeCal{time.Now()}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`<span data-color="red">红</span>`, `<mark data-color="yellow">黄</mark>`, `<u>下划线</u>`, `<time datetime="2026-12-01">12月1日</time>`, `class="note-cal"`, `周会 &lt;b&gt;`, `假期`, `<span data-event="ev1">📅 发版 · 12月4日 周五 15:00</span>`, `<span data-event="gone">保留</span>`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in\n%s", want, body)
		}
	}
	for _, bad := range []string{"onclick", "<script", `style=`, `data-color="evil"`, "旧标题"} {
		if strings.Contains(body, bad) {
			t.Errorf("unexpected %q in\n%s", bad, body)
		}
	}
}

func TestCalendarViews(t *testing.T) {
	for _, v := range []string{"week", "month"} {
		body, err := RenderBody(`<div data-calendar="`+v+`"></div>`, PageOptions{Calendar: fakeCal{time.Now()}})
		if err != nil || !strings.Contains(body, "周会") {
			t.Fatalf("%s: %v\n%s", v, err, body)
		}
	}
	body, _ := RenderBody(`<div data-calendar="week"></div>`, PageOptions{})
	if !strings.Contains(body, "note-cal-empty") {
		t.Fatal(body)
	}
}

type fakeMarket struct{}

func (fakeMarket) Snapshot(_ context.Context, ref, period string) (MarketSnapshot, error) {
	return MarketSnapshot{
		Ref:       ref,
		Name:      "贵州茅台",
		Code:      "600519",
		Exchange:  "A 股",
		Period:    period,
		Price:     "1483.31",
		Change:    "+2.25",
		ChangePct: 0.15,
		Time:      "2026-12-02 15:00",
		Series:    []float64{1480, 1482, 1481, 1483.31},
		Base:      1481.06,
	}, nil
}

func TestCustomColorsAndMarketBlock(t *testing.T) {
	md := `<span data-color="teal">青绿</span> <span data-color="#FF6B35">自定义红</span> <mark data-color="#FDE04755">自定义底</mark> <span data-color="#bad">坏</span>

<div data-market="cn:sh600519" data-period="1d"></div>
`
	body, err := RenderBody(md, PageOptions{Market: fakeMarket{}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`<span data-color="teal">青绿</span>`,
		`<span data-color="#ff6b35" style="color:#ff6b35">自定义红</span>`,
		`<mark data-color="#fde04755" style="background-color:#fde04755">自定义底</mark>`,
		`class="note-mkt"`,
		`贵州茅台`,
		`1483.31`,
		`+0.15%`,
		`<svg class="note-mkt-svg"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in\n%s", want, body)
		}
	}
	if strings.Contains(body, `data-color="#bad"`) {
		t.Errorf("invalid hex should be omitted:\n%s", body)
	}
	fallback, err := RenderBody(`<div data-market="us:AAPL"></div>`, PageOptions{})
	if err != nil || !strings.Contains(fallback, "us:AAPL") {
		t.Fatalf("fallback: %v\n%s", err, fallback)
	}
}

func TestAudioAndFileRichBlocks(t *testing.T) {
	md := `<div data-audio="/api/notes/assets/0123456789abcdef01234567.webm" data-name="语音 &lt;测试&gt;" data-size="2048" data-duration="65"></div>

<div data-file="https://cdn.example.com/files/spec.pdf" data-name="需求文档.pdf" data-size="1048576" data-mime="application/pdf"></div>

<div data-audio="javascript:alert(1)" data-name="bad"></div>

<div data-file="javascript:alert(2)" onclick="evil()"></div>
`
	body, err := RenderBody(md, PageOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`class="note-audio"`,
		`语音 &lt;测试&gt;`,
		`01:05 · 2.0 KB`,
		`<audio controls preload="metadata" src="/api/notes/assets/0123456789abcdef01234567.webm"></audio>`,
		`download=1`,
		`class="note-file"`,
		`需求文档.pdf`,
		`1.00 MB`,
		`href="https://cdn.example.com/files/spec.pdf"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in\n%s", want, body)
		}
	}
	for _, bad := range []string{"javascript:", "onclick="} {
		if strings.Contains(body, bad) {
			t.Errorf("unexpected %q in\n%s", bad, body)
		}
	}
}
