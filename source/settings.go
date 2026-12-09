package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

type preferences struct {
	MaxLiveSlots       int               `json:"maxLiveSlots"`
	WallLayout         string            `json:"wallLayout"`
	Borderless         bool              `json:"borderless"`
	ArchiveBounds      map[string]string `json:"archiveBounds,omitempty"`
	FPSLimit           bool              `json:"fpsLimit"`
	FFCheckOnStart     bool              `json:"ffCheckOnStart"`
	Logging            bool              `json:"logging"`
	Codecs             map[string]string `json:"codecs"`
	Aspect             bool              `json:"aspect"`
	Layout             string            `json:"layout"`
	LogCollapsed       bool              `json:"logCollapsed"`
	StatsCollapsed     bool              `json:"statsCollapsed"`
	FragmentsCollapsed bool              `json:"fragmentsCollapsed"`
	ArchiveCollapsed   bool              `json:"archiveCollapsed"`
	CamerasCollapsed   bool              `json:"camerasCollapsed"`
	Aspects            map[string]bool   `json:"aspects"`
	AspectModes        map[string]string `json:"aspectModes"`
}
type settingsStore struct {
	mu      sync.Mutex
	path    string
	value   preferences
	logging atomic.Bool
}

func loadSettings(root string) *settingsStore {
	s := &settingsStore{path: filepath.Join(root, "settings.json"), value: preferences{MaxLiveSlots: 4, WallLayout: "auto", FPSLimit: true, FFCheckOnStart: true, Logging: false, Codecs: map[string]string{}, Aspect: true, Layout: "3", FragmentsCollapsed: true, LogCollapsed: true, Aspects: map[string]bool{}}}
	if b, e := os.ReadFile(s.path); e == nil {
		_ = json.Unmarshal(b, &s.value)
	}
	if s.value.Codecs == nil {
		s.value.Codecs = map[string]string{}
	}
	if s.value.Aspects == nil {
		s.value.Aspects = map[string]bool{}
	}
	if !validLiveLimit(s.value.MaxLiveSlots) {
		s.value.MaxLiveSlots = 4
	}
	if !validWallLayout(s.value.WallLayout) {
		s.value.WallLayout = "auto"
	}
	s.logging.Store(s.value.Logging)
	return s
}
func (s *settingsStore) get() preferences {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.value
	p.ArchiveBounds = nil // server-owned; ordinary UI preference saves cannot overwrite it
	p.Codecs = map[string]string{}
	for k, v := range s.value.Codecs {
		p.Codecs[k] = v
	}
	p.AspectModes = map[string]string{}
	for k, v := range s.value.AspectModes {
		p.AspectModes[k] = v
	}
	p.Aspects = map[string]bool{}
	for k, v := range s.value.Aspects {
		p.Aspects[k] = v
	}
	return p
}
func validLiveLimit(n int) bool { return n == 4 || n == 8 || n == 16 || n == 32 }
func validWallLayout(s string) bool {
	switch s {
	case "auto", "1", "4", "9", "16", "25", "36":
		return true
	}
	return false
}
func (s *settingsStore) set(p preferences) error {
	if p.MaxLiveSlots == 0 {
		p.MaxLiveSlots = 4
	}
	if p.WallLayout == "" {
		p.WallLayout = "auto"
	}
	if !validLiveLimit(p.MaxLiveSlots) || !validWallLayout(p.WallLayout) {
		return fmt.Errorf("invalid live limit or layout")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(p.Codecs) > 4096 {
		return fmt.Errorf("too many codec preferences")
	}
	for _, v := range p.Codecs {
		if v != "hevc" && v != "h264" {
			return fmt.Errorf("invalid codec")
		}
	}
	if len(p.AspectModes) > 4096 {
		return fmt.Errorf("too many aspect preferences")
	}
	for _, v := range p.AspectModes {
		if !validAspect(v) {
			return fmt.Errorf("invalid aspect")
		}
	}
	p.ArchiveBounds = s.value.ArchiveBounds
	return s.writeLocked(p)
}

func (s *settingsStore) writeLocked(p preferences) error {
	b, e := json.MarshalIndent(p, "", "  ")
	if e != nil {
		return e
	}
	tmp, e := os.CreateTemp(filepath.Dir(s.path), "settings-*.tmp")
	if e != nil {
		return e
	}
	defer os.Remove(tmp.Name())
	if _, e = tmp.Write(b); e != nil {
		tmp.Close()
		return e
	}
	if e = tmp.Close(); e != nil {
		return e
	}
	if e = os.Rename(tmp.Name(), s.path); e != nil {
		return e
	}
	s.value = p
	s.logging.Store(p.Logging)
	return nil
}

// Hash the recorder/account/channel identity; never store the password or token.
func archiveBoundaryKey(address, user string, channel int, kind string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%q|%q|%d|%s", address, user, channel, kind))))
}
func (s *settingsStore) boundaryHint(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.value.ArchiveBounds[key]
}
func (s *settingsStore) rememberBoundary(key, day string) error {
	if _, e := time.Parse("2006-01-02", day); e != nil {
		return e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.value.ArchiveBounds[key] == day {
		return nil
	}
	p := s.value
	p.ArchiveBounds = make(map[string]string, len(s.value.ArchiveBounds)+1)
	if len(s.value.ArchiveBounds) < 8192 {
		for k, v := range s.value.ArchiveBounds {
			p.ArchiveBounds[k] = v
		}
	}
	p.ArchiveBounds[key] = day
	return s.writeLocked(p)
}
