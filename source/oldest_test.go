package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestEarliestDay(t *testing.T) {
	d := func(s string) time.Time {
		v, e := time.Parse("2006-01-02", s)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	lo, hi := d("1970-01-01"), d("2026-12-08")
	for _, want := range []string{"1970-01-01", "1998-06-02", "2003-10-11", "2026-12-08", ""} {
		n := 0
		got, e := earliestDay(context.Background(), lo, hi, func(a, b time.Time) (bool, error) {
			n++
			if want == "" {
				return false, nil
			}
			for _, x := range []time.Time{d(want), hi} {
				if !x.Before(a) && !x.After(b) {
					return true, nil
				}
			}
			return false, nil
		})
		if e != nil || got != want || n > 17 {
			t.Fatal(want, got, n, e)
		}
	}
	_, e := earliestDay(context.Background(), lo, hi, func(a, b time.Time) (bool, error) { return false, errors.New("unsupported") })
	if e == nil {
		t.Fatal("range failure suppressed")
	}
}

func TestLatestDay(t *testing.T) {
	lo, _ := time.Parse("2006-01-02", "1970-01-01")
	hi, _ := time.Parse("2006-01-02", "2026-12-08")
	for _, s := range []string{"1970-01-01", "1998-06-02", "2003-10-11", "2026-12-08", ""} {
		want, _ := time.Parse("2006-01-02", s)
		n := 0
		got, e := latestDay(context.Background(), lo, hi, func(a, b time.Time) (bool, error) {
			n++
			return s != "" && (!want.Before(a) && !want.After(b) || !lo.Before(a) && !lo.After(b)), nil
		})
		if e != nil || got != s || n > 17 {
			t.Fatal(s, got, n, e)
		}
	}
	_, e := latestDay(context.Background(), lo, hi, func(a, b time.Time) (bool, error) { return false, errors.New("unsupported") })
	if e == nil {
		t.Fatal("suppressed error")
	}
}

func TestHintedBoundaryDay(t *testing.T) {
	d := func(s string) time.Time {
		v, e := time.Parse("2006-01-02", s)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	lo, hi := d("1970-01-01"), d("2026-12-08")
	cases := []struct {
		name, hint, want string
		latest           bool
		days             []string
		max              int
	}{
		{"today fast", "2025-03-01", "2026-12-08", true, []string{"2025-03-01", "2026-12-08"}, 1},
		{"unchanged oldest", "2026-11-15", "2026-11-15", false, []string{"2026-11-15", "2026-12-01"}, 40},
		{"rollover", "2026-11-15", "2026-11-18", false, []string{"2026-11-18", "2026-12-01"}, 40},
		{"restored older disk", "2026-11-15", "2000-01-01", false, []string{"2000-01-01", "2026-11-15"}, 40},
		{"new disk", "2020-01-01", "2026-12-01", false, []string{"2026-12-01"}, 40},
		{"latest cached", "2026-11-15", "2026-11-16", true, []string{"2026-10-10", "2026-11-16"}, 7},
		{"latest newer outside hint", "2020-01-01", "2026-12-01", true, []string{"2020-01-01", "2026-12-01"}, 22},
		{"latest older outside hint", "2026-11-15", "2000-01-01", true, []string{"2000-01-01"}, 20},
		{"empty", "2026-11-15", "", false, nil, 40},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n := 0
			got, e := hintedBoundaryDay(context.Background(), lo, hi, c.hint, c.latest, func(a, b time.Time) (bool, error) {
				n++
				for _, s := range c.days {
					v := d(s)
					if !v.Before(a) && !v.After(b) {
						return true, nil
					}
				}
				return false, nil
			})
			if e != nil || got != c.want || n > c.max {
				t.Fatalf("got %q, want %q; probes=%d (max %d), error=%v", got, c.want, n, c.max, e)
			}
		})
	}
	// An unverified exterior interval is not proof of a global boundary.
	_, e := hintedBoundaryDay(context.Background(), lo, hi, "2026-11-15", false, func(a, b time.Time) (bool, error) {
		if a.Equal(lo) {
			return false, errors.New("DVR error")
		}
		return !d("2026-11-15").Before(a) && !d("2026-11-15").After(b), nil
	})
	if e == nil {
		t.Fatal("outside-range failure suppressed")
	}
}

func TestBackwardOldestOrder(t *testing.T) {
	lo,_ := time.Parse("2006-01-02","1970-01-01")
	hi,_ := time.Parse("2006-01-02","2026-12-08")
	for _, want := range []string{"1970-01-01","1970-01-03","2000-01-01","2026-12-01",""} {
		target,_ := time.Parse("2006-01-02",want)
		n := 0
		epochProbes := 0
		got,err := backwardOldestDay(context.Background(),lo,hi,"",func(a,b time.Time)(bool,error){
			n++
			if n == 1 && (!b.Equal(hi) || !a.Equal(hi.AddDate(0,0,-6))) { t.Fatal("not recent first",a,b) }
			if a.Equal(lo) { if !b.Equal(lo) { t.Fatal("epoch not isolated") }; epochProbes++ }
			return want != "" && !target.Before(a) && !target.After(b),nil
		})
		if err != nil || got != want || epochProbes != 1 { t.Fatal(got,want,epochProbes,err) }
	}
}
