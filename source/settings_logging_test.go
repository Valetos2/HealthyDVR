package main

import "testing"

func TestLoggingDisabledByDefaultAndSavedChoicePreserved(t *testing.T) {
	dir := t.TempDir()
	s := loadSettings(dir)
	if s.get().Logging || s.logging.Load() {
		t.Fatal("first launch must not write diagnostic logs")
	}
	p := s.get()
	p.Logging = true
	if err := s.set(p); err != nil {
		t.Fatal(err)
	}
	s = loadSettings(dir)
	if !s.get().Logging || !s.logging.Load() {
		t.Fatal("explicit user preference lost")
	}
}
