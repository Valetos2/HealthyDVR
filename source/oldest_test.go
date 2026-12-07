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
