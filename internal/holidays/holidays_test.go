package holidays

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestBundled(t *testing.T) {
	for date, want := range map[string]bool{
		"2027-02-05": false, // 除夕, Friday
		"2027-02-14": true,  // Sunday worked
		"2027-10-09": true,  // Saturday worked
		"2027-10-08": true,
		"2027-10-10": false,
		"2035-10-01": true, // no data: Monday
		"2035-10-06": false,
	} {
		d, _ := time.Parse(time.DateOnly, date)
		if IsWorkday(d) != want {
			t.Errorf("%s: workday = %v", date, !want)
		}
	}
}

func TestFetch(t *testing.T) {
	old := Sources
	defer func() { Sources = old }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok/2040.json":
			_, _ = w.Write([]byte(`{"year":2040,"days":[{"name":"元旦","date":"2040-01-02","isOffDay":true}]}`))
		case "/ok/2041.json":
			_, _ = w.Write([]byte(`{"year":2041,"days":[]}`))
		case "/ok/2042.json":
			_, _ = w.Write([]byte(`<html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	Sources = []string{srv.URL + "/none/%d.json", srv.URL + "/ok/%d.json"}
	raw, err := Fetch(context.Background(), srv.Client(), 2040)
	if err != nil {
		t.Fatal(err)
	}
	y, days, _ := Parse(raw)
	if !Set(y, days) || Set(y, days) {
		t.Fatal("Set must report changes only")
	}
	if d, _ := time.Parse(time.DateOnly, "2040-01-02"); IsWorkday(d) {
		t.Fatal("fetched year not used")
	}
	for _, y := range []int{2041, 2043} {
		if _, err := Fetch(context.Background(), srv.Client(), y); !errors.Is(err, ErrNotPublished) {
			t.Fatalf("%d: %v", y, err)
		}
	}
	if _, err := Fetch(context.Background(), srv.Client(), 2042); err == nil || errors.Is(err, ErrNotPublished) {
		t.Fatalf("broken file accepted: %v", err)
	}
}
