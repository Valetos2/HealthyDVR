package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

const instanceAddr = "127.0.0.1:47684"

type lifecycle struct {
	mu      sync.Mutex
	tabs    int
	owner   string
	last    time.Time
	closing bool
	once    sync.Once
	cancel  context.CancelFunc
	ctx     context.Context
	server  *http.Server
	address string
	file    string
	jobs    int
}

func (a *app) stopAll() {
	a.stop()
	a.slotsMu.Lock()
	defer a.slotsMu.Unlock()
	for _, c := range a.slots {
		c.stop()
	}
}
func (a *app) activeStreams() bool {
	a.mu.Lock()
	r := a.s.Running
	a.mu.Unlock()
	a.slotsMu.Lock()
	defer a.slotsMu.Unlock()
	for _, c := range a.slots {
		c.mu.Lock()
		r = r || c.s.Running
		c.mu.Unlock()
	}
	return r
}
func (a *app) shutdown() {
	l := a.life
	if l == nil {
		return
	}
	l.once.Do(func() {
		l.mu.Lock()
		l.closing = true
		l.mu.Unlock()
		go func() {
			a.stopAll()
			l.cancel()
			for i := 0; i < 80 && a.activeStreams(); i++ {
				time.Sleep(100 * time.Millisecond)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			_ = l.server.Shutdown(ctx)
			b, _ := os.ReadFile(l.file)
			var saved struct{ Token string }
			if json.Unmarshal(b, &saved) == nil && saved.Token == a.token {
				_ = os.Remove(l.file)
			}
			stopTray()
			time.Sleep(100 * time.Millisecond)
			os.Exit(0)
		}()
	})
}
func (a *app) openUI() {
	l := a.life
	l.mu.Lock()
	if l.closing {
		l.mu.Unlock()
		return
	}
	l.last = time.Now()
	l.mu.Unlock()
	openBrowser(l.address)
}
func openBrowser(addr string) {
	if runtime.GOOS == "windows" {
		c := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", addr)
		configureCommand(c)
		_ = c.Start()
	} else if os.Getenv("BRIDGE_NO_BROWSER") != "1" {
		_ = exec.Command("xdg-open", addr).Start()
	}
}
func (a *app) lease(w http.ResponseWriter, r *http.Request) {
	l := a.life
	if l == nil || r.Method != "GET" {
		http.Error(w, "Unavailable", 503)
		return
	}
	f, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "No streaming", 500)
		return
	}
	l.mu.Lock()
	if l.closing {
		l.mu.Unlock()
		http.Error(w, "Closing", 503)
		return
	}
	tab := r.URL.Query().Get("tab")
	if tab == "" {
		tab = "legacy"
	}
	if len(tab) > 100 {
		l.mu.Unlock()
		http.Error(w, "Invalid tab", 400)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	if l.tabs > 0 && l.owner != tab {
		l.mu.Unlock()
		fmt.Fprint(w, "retry: 2000\ndata: busy\n\n")
		f.Flush()
		return
	}
	fresh := l.owner != "" && l.owner != tab
	l.owner = tab
	l.tabs++
	l.last = time.Now()
	l.mu.Unlock()
	defer func() { l.mu.Lock(); l.tabs--; l.last = time.Now(); l.mu.Unlock() }()
	if fresh {
		a.stopAll()
		for i := 0; i < 80 && a.activeStreams(); i++ {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	fmt.Fprint(w, "data: connected\n\n")
	f.Flush()
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-t.C:
			if _, e := fmt.Fprint(w, ": heartbeat\n\n"); e != nil {
				return
			}
			f.Flush()
		}
	}
}
func (a *app) watchTabs() {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	for range t.C {
		l := a.life
		l.mu.Lock()
		expired := l.tabs == 0 && l.jobs == 0 && time.Since(l.last) > 30*time.Second && !l.closing
		l.mu.Unlock()
		if expired {
			a.shutdown()
			return
		}
	}
}
func (a *app) jobCount() int {
	if a.life == nil {
		return 0
	}
	a.life.mu.Lock()
	defer a.life.mu.Unlock()
	return a.life.jobs
}
func (a *app) jobStart() func() {
	if a.life == nil {
		return func() {}
	}
	l := a.life
	l.mu.Lock()
	l.jobs++
	l.mu.Unlock()
	return func() { l.mu.Lock(); l.jobs--; l.last = time.Now(); l.mu.Unlock() }
}
func instanceFile() (string, error) {
	p, e := os.UserCacheDir()
	if e != nil {
		return "", e
	}
	p = filepath.Join(p, "HealthyDVR-NVR-Test")
	if e = os.MkdirAll(p, 0700); e != nil {
		return "", e
	}
	return filepath.Join(p, "instance.json"), nil
}
func runInstance(a *app) error {
	f, e := instanceFile()
	if e != nil {
		return e
	}
	ln, e := net.Listen("tcp4", instanceAddr)
	if e != nil {
		for i := 0; i < 20; i++ {
			b, _ := os.ReadFile(f)
			var v struct{ Token string }
			if json.Unmarshal(b, &v) == nil && len(v.Token) >= 32 {
				req, _ := http.NewRequest("POST", "http://"+instanceAddr+"/activate", nil)
				req.Header.Set("X-Bridge-Key", v.Token)
				c := http.Client{Timeout: time.Second}
				res, err := c.Do(req)
				if err == nil {
					res.Body.Close()
					if res.StatusCode == 200 {
						return nil
					}
				}
			}
			time.Sleep(200 * time.Millisecond)
		}
		return fmt.Errorf("port %s occupied; existing instance not verified", instanceAddr)
	}
	defer ln.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l := &lifecycle{cancel: cancel, ctx: ctx, address: "http://" + instanceAddr + "/?key=" + a.token, file: f, last: time.Now()}
	a.life = l
	srv := &http.Server{Handler: http.HandlerFunc(a.serve), ReadHeaderTimeout: 5 * time.Second, MaxHeaderBytes: 8192, BaseContext: func(net.Listener) context.Context { return ctx }}
	l.server = srv
	b, _ := json.Marshal(struct{ Token string }{a.token})
	if e = os.WriteFile(f, b, 0600); e != nil {
		return e
	}
	defer os.Remove(f)
	go a.watchTabs()
	go startTray(a)
	a.openUI()
	e = srv.Serve(ln)
	if e == http.ErrServerClosed {
		select {}
	}
	return e
}

func (a *app) runningSlotCount() int {
	a.slotsMu.Lock()
	defer a.slotsMu.Unlock()
	n := 0
	for _, c := range a.slots {
		c.mu.Lock()
		if c.s.Running {
			n++
		}
		c.mu.Unlock()
	}
	return n
}
