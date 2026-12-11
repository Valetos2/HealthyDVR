package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

type preferences struct {
	ArchiveBounds      map[string]string `json:"archiveBounds,omitempty"`
	Decoder            string            `json:"decoder"`
	CPUThreads         int               `json:"cpuThreads"`
	PreviewFPS         int               `json:"previewFPS"`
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
	Rotations map[string]int `json:"rotations,omitempty"`
	FixedTiles bool `json:"fixedTiles,omitempty"`
	History []connectionHistory `json:"history,omitempty"`
	WallProfiles map[string][]wallProfile `json:"wallProfiles,omitempty"`
}
type settingsStore struct {
	mu      sync.Mutex
	path    string
	value   preferences
	logging atomic.Bool
}

func loadSettings(root string) *settingsStore {
	s := &settingsStore{path: filepath.Join(root, "settings.json"), value: preferences{Decoder:"cpu",CPUThreads:2,PreviewFPS:10,FPSLimit: true, Logging: false, Codecs: map[string]string{}, Aspect: true, Layout: "3", FragmentsCollapsed: true, Aspects: map[string]bool{}}}
	if b, e := os.ReadFile(s.path); e == nil {
		_ = json.Unmarshal(b, &s.value)
	}
	if s.value.Codecs == nil {
		s.value.Codecs = map[string]string{}
	}
	if s.value.Aspects == nil {
		s.value.Aspects = map[string]bool{}
	}
	if s.value.Decoder!="cpu"&&s.value.Decoder!="d3d11va"{s.value.Decoder="cpu"}
	if runtime.GOOS=="darwin"{s.value.Decoder="cpu";s.value.FFCheckOnStart=false}
	if s.value.CPUThreads<0||s.value.CPUThreads>2{s.value.CPUThreads=2}
	if s.value.PreviewFPS!=0&&s.value.PreviewFPS!=5&&s.value.PreviewFPS!=10{s.value.PreviewFPS=10}
	s.logging.Store(s.value.Logging)
	return s
}
func (s *settingsStore) get() preferences {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.value
	p.ArchiveBounds = nil // server-owned; ordinary UI preference saves cannot overwrite it
	p.History=append([]connectionHistory{},s.value.History...)
	p.Rotations=map[string]int{}
	for k,v:=range s.value.Rotations{p.Rotations[k]=v}
	p.WallProfiles=cloneWallProfiles(s.value.WallProfiles)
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
	if p.Decoder==""{p.Decoder="cpu"}
	if runtime.GOOS=="darwin"{p.Decoder="cpu";p.FFCheckOnStart=false}
	if (p.Decoder!="cpu"&&p.Decoder!="d3d11va")||p.CPUThreads<0||p.CPUThreads>2||(p.PreviewFPS!=0&&p.PreviewFPS!=5&&p.PreviewFPS!=10){return fmt.Errorf("invalid decoder preferences")}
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
	if len(p.Rotations)>4096{return fmt.Errorf("too many rotation preferences")}
	for _,v:=range p.Rotations{if !validRotation(v){return fmt.Errorf("invalid rotation")}}
	if e:=validateWallProfiles(p.WallProfiles);e!=nil{return e}
	p.ArchiveBounds=s.value.ArchiveBounds
	p.History=s.value.History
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
