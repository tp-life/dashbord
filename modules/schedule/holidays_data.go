package schedule

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

// holidayDataFS bundles mainland China statutory holiday & make-up workday arrangements
// from https://github.com/NateScarlet/holiday-cn (MIT, see holidays_data/LICENSE-holiday-cn).
//
//go:embed holidays_data/*.json
var holidayDataFS embed.FS

// HolidayDay describes one date that differs from the ordinary Monday–Friday week.
type HolidayDay struct {
	Name string `json:"name"`
	Off  bool   `json:"off"` // false = a weekend day worked to make up for a holiday
}

// HolidayYear maps dates ("2006-01-02") to their special days.
type HolidayYear map[string]HolidayDay

// ErrHolidaysNotPublished means the dataset has no arrangement for that year yet.
var ErrHolidaysNotPublished = errors.New("该年的放假安排尚未公布")

var holidayYears atomic.Pointer[map[int]HolidayYear]

func init() {
	all := map[int]HolidayYear{}
	files, _ := holidayDataFS.ReadDir("holidays_data")
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		raw, _ := holidayDataFS.ReadFile(path.Join("holidays_data", f.Name()))
		y, days, err := ParseHolidayYear(raw)
		if err != nil {
			panic("schedule/holidays_data: " + f.Name() + ": " + err.Error())
		}
		all[y] = days
	}
	holidayYears.Store(&all)
}

// ParseHolidayYear parses one year JSON file of the holiday-cn dataset.
func ParseHolidayYear(raw []byte) (int, HolidayYear, error) {
	var in struct {
		Year int `json:"year"`
		Days []struct {
			Name string `json:"name"`
			Date string `json:"date"`
			Off  bool   `json:"isOffDay"`
		} `json:"days"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return 0, nil, err
	}
	if in.Year < 2000 || in.Year > 2100 || len(in.Days) > 200 {
		return 0, nil, errors.New("节假日数据格式不正确")
	}
	if len(in.Days) == 0 {
		return in.Year, nil, ErrHolidaysNotPublished
	}
	out := HolidayYear{}
	for _, d := range in.Days {
		t, err := time.Parse(time.DateOnly, d.Date)
		if err != nil || t.Year() < in.Year-1 || t.Year() > in.Year+1 || len([]rune(d.Name)) > 20 {
			return 0, nil, errors.New("节假日数据格式不正确")
		}
		out[d.Date] = HolidayDay{Name: d.Name, Off: d.Off}
	}
	return in.Year, out, nil
}

// SetHolidayYear replaces the arrangement of one year and reports whether anything changed.
func SetHolidayYear(year int, days HolidayYear) bool {
	for {
		cur := holidayYears.Load()
		if maps.Equal((*cur)[year], days) {
			return false
		}
		next := maps.Clone(*cur)
		next[year] = days
		if holidayYears.CompareAndSwap(cur, &next) {
			return true
		}
	}
}

// AllHolidays returns every known special day and the sorted years they cover.
func AllHolidays() (HolidayYear, []int) {
	cur := *holidayYears.Load()
	out := HolidayYear{}
	for _, y := range cur {
		maps.Copy(out, y)
	}
	return out, slices.Sorted(maps.Keys(cur))
}

// IsWorkday reports whether t's local date is worked: by the official arrangement where known,
// otherwise Monday to Friday.
func IsWorkday(t time.Time) bool {
	if d, ok := (*holidayYears.Load())[t.Year()][t.Format(time.DateOnly)]; ok {
		return !d.Off
	}
	return t.Weekday() != time.Saturday && t.Weekday() != time.Sunday
}

var HolidaySources = []string{
	"https://cdn.jsdelivr.net/gh/NateScarlet/holiday-cn@master/%d.json",
	"https://raw.githubusercontent.com/NateScarlet/holiday-cn/master/%d.json",
}

// FetchHolidayYear downloads one year's JSON file from public mirrors.
func FetchHolidayYear(ctx context.Context, client *http.Client, year int) ([]byte, error) {
	var last error
	for _, src := range HolidaySources {
		raw, err := fetchOneHolidayYear(ctx, client, fmt.Sprintf(src, year), year)
		if err == nil {
			return raw, nil
		}
		if last == nil || !errors.Is(err, ErrHolidaysNotPublished) {
			last = err
		}
	}
	return nil, last
}

func fetchOneHolidayYear(ctx context.Context, client *http.Client, url string, year int) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrHolidaysNotPublished
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("节假日数据源返回 %s", resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return nil, err
	}
	y, _, err := ParseHolidayYear(raw)
	if err != nil {
		return nil, err
	}
	if y != year {
		return nil, errors.New("节假日数据年份不符")
	}
	return raw, nil
}
