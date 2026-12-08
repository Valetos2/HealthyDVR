package main

import "testing"

func TestBoundarySettingsPersistence(t *testing.T) {
	dir := t.TempDir()
	s := loadSettings(dir)
	k := archiveBoundaryKey("http://192.0.2.1", "viewer", 1, "oldest")
	k2 := archiveBoundaryKey("http://192.0.2.1", "viewer", 2, "oldest")
	k3 := archiveBoundaryKey("http://192.0.2.1", "other", 1, "oldest")
	if k == k2 || k == k3 || k == archiveBoundaryKey("http://192.0.2.2", "viewer", 1, "oldest") || k == archiveBoundaryKey("http://192.0.2.1", "viewer", 1, "latest") {
		t.Fatal("key collision")
	}
	stale := s.get()
	if e := s.rememberBoundary(k, "2026-11-15"); e != nil {
		t.Fatal(e)
	}
	stale.FPSLimit = false
	stale.ArchiveBounds = map[string]string{k: "1999-01-01"}
	if e := s.set(stale); e != nil {
		t.Fatal(e)
	}
	if e := s.rememberBoundary(k2, "2026-11-16"); e != nil {
		t.Fatal(e)
	}
	if e := s.rememberBoundary(k, "not a date"); e == nil {
		t.Fatal("invalid date accepted")
	}
	s = loadSettings(dir)
	if s.boundaryHint(k) != "2026-11-15" || s.boundaryHint(k2) != "2026-11-16" || s.boundaryHint(k3) != "" || s.get().FPSLimit || s.get().ArchiveBounds != nil {
		t.Fatal("cache or preferences lost")
	}
}
