// Package holidays knows the public holidays and make-up workdays of mainland China. A few years
// are bundled; newer ones are fetched from the same public dataset and kept in cache.db, so the
// data is never synced between devices (re-creatable everywhere).
package holidays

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
	"sync/atomic"
	"time"
)

// data holds files of https://github.com/NateScarlet/holiday-cn (MIT, see data/LICENSE-holiday-cn),
// which is generated from the notices of the State Council.
//
//go:embed data/*.json
var data embed.FS

// Day is one date that differs from the ordinary week.
type Day struct {
	Name string `json:"name"`
	Off  bool   `json:"off"` // false = a weekend day worked to make up for a holiday
}

// Year maps dates ("2006-01-02") to their special days.
type Year map[string]Day

// ErrNotPublished means the dataset has no arrangement for that year yet.
var ErrNotPublished = errors.New("该年的放假安排尚未公布")

// years is replaced as a whole, so lookups need no lock.
var years atomic.Pointer[map[int]Year]

func init() {
	all := map[int]Year{}
	files, _ := data.ReadDir("data")
	for _, f := range files {
		raw, _ := data.ReadFile(path.Join("data", f.Name()))
		y, days, err := Parse(raw)
		if err != nil {
			panic("holidays: " + f.Name() + ": " + err.Error())
		}
		all[y] = days
	}
	years.Store(&all)
}

// Parse reads one year file of the dataset.
func Parse(raw []byte) (int, Year, error) {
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
		return in.Year, nil, ErrNotPublished
	}
	out := Year{}
	for _, d := range in.Days {
		t, err := time.Parse(time.DateOnly, d.Date)
		if err != nil || t.Year() < in.Year-1 || t.Year() > in.Year+1 || len([]rune(d.Name)) > 20 {
			return 0, nil, errors.New("节假日数据格式不正确")
		}
		out[d.Date] = Day{Name: d.Name, Off: d.Off}
	}
	return in.Year, out, nil
}

// Set replaces the data of one year and reports whether anything changed.
func Set(year int, days Year) bool {
	for {
		cur := years.Load()
		if maps.Equal((*cur)[year], days) {
			return false
		}
		next := maps.Clone(*cur)
		next[year] = days
		if years.CompareAndSwap(cur, &next) {
			return true
		}
	}
}

// All returns every known special day and the years they cover.
func All() (Year, []int) {
	cur := *years.Load()
	out := Year{}
	for _, y := range cur {
		maps.Copy(out, y)
	}
	return out, slices.Sorted(maps.Keys(cur))
}

// IsWorkday reports whether t's local date is worked: by the official arrangement where it is
// known, otherwise Monday to Friday.
func IsWorkday(t time.Time) bool {
	if d, ok := (*years.Load())[t.Year()][t.Format(time.DateOnly)]; ok {
		return !d.Off
	}
	return t.Weekday() != time.Saturday && t.Weekday() != time.Sunday
}

// Sources are tried in order; %d is the year. The requests carry nothing but that.
var Sources = []string{
	"https://cdn.jsdelivr.net/gh/NateScarlet/holiday-cn@master/%d.json",
	"https://raw.githubusercontent.com/NateScarlet/holiday-cn/master/%d.json",
}

// Fetch downloads one year and returns the raw file. ErrNotPublished when no source has it.
func Fetch(ctx context.Context, client *http.Client, year int) ([]byte, error) {
	var last error
	for _, src := range Sources {
		raw, err := fetchOne(ctx, client, fmt.Sprintf(src, year), year)
		if err == nil {
			return raw, nil
		}
		if last == nil || !errors.Is(err, ErrNotPublished) {
			last = err
		}
	}
	return nil, last
}

func fetchOne(ctx context.Context, client *http.Client, url string, year int) ([]byte, error) {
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
		return nil, ErrNotPublished
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("节假日数据源返回 %s", resp.Status)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return nil, err
	}
	y, _, err := Parse(raw)
	if err != nil {
		return nil, err
	}
	if y != year {
		return nil, errors.New("节假日数据年份不符")
	}
	return raw, nil
}
