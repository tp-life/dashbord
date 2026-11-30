package notes

import (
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
