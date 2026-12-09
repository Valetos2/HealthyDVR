package main

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const archiveEpochDay = "1970-01-01"

type dayProbe func(from, through time.Time) (bool, error)

// Search inclusive day ranges by existence, not by the order returned by DVR.
// A failed or ambiguous range query is never treated as an empty range.
func earliestDay(ctx context.Context, from, through time.Time, probe dayProbe) (string, error) {
	if through.Before(from) {
		return "", errors.New("invalid archive bounds")
	}
	exists, e := probe(from, through)
	if e != nil || !exists {
		return "", e
	}
	for from.Before(through) {
		if e = ctx.Err(); e != nil {
			return "", e
		}
		mid := from.AddDate(0, 0, int(through.Sub(from)/(24*time.Hour))/2)
		yes, e := probe(from, mid)
		if e != nil {
			return "", e
		}
		if yes {
			through = mid
		} else {
			from = mid.AddDate(0, 0, 1)
		}
	}
	return from.Format("2006-01-02"), nil
}

func latestDay(ctx context.Context, from, through time.Time, probe dayProbe) (string, error) {
	if through.Before(from) {
		return "", errors.New("invalid archive bounds")
	}
	exists, e := probe(from, through)
	if e != nil || !exists {
		return "", e
	}
	for from.Before(through) {
		if e = ctx.Err(); e != nil {
			return "", e
		}
		mid := from.AddDate(0, 0, (int(through.Sub(from)/(24*time.Hour))+1)/2)
		yes, e := probe(mid, through)
		if e != nil {
			return "", e
		}
		if yes {
			from = mid
		} else {
			through = mid.AddDate(0, 0, -1)
		}
	}
	return from.Format("2006-01-02"), nil
}

// Probe recent ranges first, then verify every earlier range, including sparse
// archives. Epoch day is checked separately so a clock reset is not missed.
func backwardOldestDay(ctx context.Context, from, through time.Time, hint string, probe dayProbe) (string, error) {
	if through.Before(from) {
		return "", errors.New("invalid archive bounds")
	}
	check := func(a, b time.Time) (bool, error) {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		return probe(a, b)
	}
	epoch := from
	from = from.AddDate(0, 0, 1)
	best := ""
	h, err := time.Parse("2006-01-02", hint)
	cursor := through
	if err == nil && !h.Before(from) && !h.After(through) {
		lo, hi := h.AddDate(0, 0, -7), h.AddDate(0, 0, 7)
		if lo.Before(from) {
			lo = from
		}
		if hi.After(through) {
			hi = through
		}
		best, err = earliestDay(ctx, lo, hi, check)
		if err != nil {
			return "", err
		}
		if best != "" {
			cursor = lo.AddDate(0, 0, -1)
		}
	}
	// Disjoint, progressively larger windows. Remember the oldest nonempty
	// window and refine it only once, after all older windows are checked.
	var foundLo, foundHi time.Time
	for span := 7; !cursor.Before(from); span *= 2 {
		lo := cursor.AddDate(0, 0, 1-span)
		if lo.Before(from) {
			lo = from
		}
		yes, err := check(lo, cursor)
		if err != nil {
			return "", err
		}
		if yes {
			foundLo, foundHi = lo, cursor
		}
		cursor = lo.AddDate(0, 0, -1)
	}
	yes, err := check(epoch, epoch)
	if err != nil {
		return "", err
	}
	if yes {
		return epoch.Format("2006-01-02"), nil
	}
	if !foundLo.IsZero() {
		return earliestDay(ctx, foundLo, foundHi, check)
	}
	return best, nil
}

// A hint only changes the order and size of probes, never the meaning of an
// empty response. Check the outside range too: disks may be replaced or restored.
func hintedBoundaryDay(ctx context.Context, from, through time.Time, hint string, latest bool, probe dayProbe) (string, error) {
	if !latest {
		return backwardOldestDay(ctx, from, through, hint, probe)
	}
	search := earliestDay
	if latest {
		search = latestDay
		yes, err := probe(through, through)
		if err != nil {
			return "", err
		}
		if yes {
			return through.Format("2006-01-02"), nil
		}
		through = through.AddDate(0, 0, -1)
		if through.Before(from) {
			return "", nil
		}
	}
	h, err := time.Parse("2006-01-02", hint)
	if err == nil && latest && h.Equal(through.AddDate(0, 0, 1)) {
		h = through
	}
	if err != nil || h.Before(from) || h.After(through) {
		return search(ctx, from, through, probe)
	}
	lo, hi := h.AddDate(0, 0, -7), h.AddDate(0, 0, 7)
	if lo.Before(from) {
		lo = from
	}
	if hi.After(through) {
		hi = through
	}
	near, err := search(ctx, lo, hi, probe)
	if err != nil {
		return "", err
	}
	firstA, firstB := from, lo.AddDate(0, 0, -1)
	lastA, lastB := hi.AddDate(0, 0, 1), through
	if latest {
		firstA, firstB, lastA, lastB = lastA, lastB, firstA, firstB
	}
	if !firstB.Before(firstA) {
		v, err := search(ctx, firstA, firstB, probe)
		if err != nil || v != "" {
			return v, err
		}
	}
	if near != "" {
		return near, nil
	}
	if !lastB.Before(lastA) {
		return search(ctx, lastA, lastB, probe)
	}
	return "", nil
}

func boundaryRecording(ctx context.Context, c *http.Client, u *url.URL, session string, o ArchiveOptions, l *logger, latest bool, hint string) (string, error) {
	from, _ := time.Parse("2006-01-02", archiveEpochDay)
	through, e := time.Parse("2006-01-02", o.Day)
	if e != nil || through.Before(from) || through.After(time.Now().UTC().AddDate(0, 0, 2)) {
		return "", errors.New("invalid archive upper bound")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return hintedBoundaryDay(ctx, from, through, hint, latest, func(a, b time.Time) (bool, error) {
		// Only one browser worker, with a cancellable pause between DVR requests.
		// This limits index request rate without throttling the foreground video.
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
		id := randomToken()[:32]
		id = id[:8] + "-" + id[8:12] + "-" + id[12:16] + "-" + id[16:20] + "-" + id[20:]
		end := b.AddDate(0, 0, 1).Add(-time.Second)
		body := fmt.Sprintf("<CMSearchDescription><searchID>%s</searchID><trackList><trackID>%d</trackID></trackList><timeSpanList><timeSpan><startTime>%s</startTime><endTime>%s</endTime></timeSpan></timeSpanList><maxResults>1</maxResults><searchResultPostion>0</searchResultPostion><metadataList><metadataDescriptor>//recordType.meta.std-cgi.com</metadataDescriptor></metadataList></CMSearchDescription>", id, track(o.Options), a.Format(time.RFC3339), end.Format(time.RFC3339))
		raw, e := nvrRequest(ctx, c, u, o.Options, "POST", "/ISAPI/ContentMgmt/search", []byte(body), l)
		if e != nil {
			return false, e
		}
		var d struct {
			Status  string       `xml:"responseStatusStrg"`
			Matches []RecordSpan `xml:"matchList>searchMatchItem"`
		}
		if e = xml.Unmarshal(raw, &d); e != nil {
			return false, e
		}
		switch strings.ToUpper(strings.TrimSpace(d.Status)) {
		case "NO MATCHES", "NOMATCHES", "NO_MATCHES":
			if len(d.Matches) == 0 {
				return false, nil
			}
		case "OK", "MORE":
			if len(d.Matches) == 0 {
				if strings.EqualFold(d.Status, "OK") {
					return false, nil
				}
				return false, errors.New("empty MORE page")
			}
			for _, m := range d.Matches {
				start, e1 := time.Parse(time.RFC3339, m.Start)
				stop, e2 := time.Parse(time.RFC3339, m.End)
				if e1 != nil || e2 != nil || !stop.After(start) || start.After(end) || !stop.After(a) {
					return false, errors.New("DVR returned recording outside queried bounds")
				}
			}
			return true, nil
		}
		return false, fmt.Errorf("archive range search: %s", d.Status)
	})
}
