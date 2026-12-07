package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
)

type preferences struct {
	FPSLimit           bool              `json:"fpsLimit"`
	FFCheckOnStart     bool              `json:"ffCheckOnStart"`
	Logging            bool              `json:"logging"`
	Codecs             map[string]string `json:"codecs"`
	Aspect             bool              `json:"aspect"`
	Layout             string            `json:"layout"`
	LogCollapsed       bool              `json:"logCollapsed"`
	StatsCollapsed     bool              `json:"statsCollapsed"`
	FragmentsCollapsed bool              `json:"fragmentsCollapsed"`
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
	s := &settingsStore{path: filepath.Join(root, "settings.json"), value: preferences{FPSLimit: true, Logging: true, Codecs: map[string]string{}, Aspect: true, Layout: "3", FragmentsCollapsed: true, Aspects: map[string]bool{}}}
	if b, e := os.ReadFile(s.path); e == nil {
		_ = json.Unmarshal(b, &s.value)
	}
	if s.value.Codecs == nil {
		s.value.Codecs = map[string]string{}
	}
	if s.value.Aspects == nil {
		s.value.Aspects = map[string]bool{}
	}
	s.logging.Store(s.value.Logging)
	return s
}
func (s *settingsStore) get() preferences {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.value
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
func (s *settingsStore) set(p preferences) error {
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
