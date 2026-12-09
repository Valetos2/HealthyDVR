package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// A connection check authenticates, enumerates channels, and logs out without
// creating a media connection or storing the credentials.
func (a *app) serveProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method", 405)
		return
	}
	var o Options
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&o) != nil {
		http.Error(w, "Bad request", 400)
		return
	}
	reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	if e := validateEncryptionKey(o.EncryptionKey); e != nil {
		reply(map[string]string{"error": e.Error()})
		return
	}
	o.EncryptionKey = "" // ISAPI discovery never uses the encryption key.
	if strings.TrimSpace(o.Address) == "" || o.User == "" || o.Password == "" {
		reply(map[string]string{"error": "Введите адрес, логин и пароль"})
		return
	}
	u, e := baseURL(o.Address)
	if e != nil {
		reply(map[string]string{"error": e.Error()})
		return
	}
	l, e := a.newLogger("probe")
	if e != nil {
		reply(map[string]string{"error": e.Error()})
		return
	}
	defer l.close()
	c := client()
	defer c.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	channels, e := nvrProbe(ctx, c, u, o, l)
	o.Password = ""
	if e != nil {
		l.add("ERROR", "probe.failed", e.Error())
		reply(map[string]string{"error": e.Error()})
		return
	}
	reply(map[string]any{"ok": true, "channels": channels, "events": l.snapshot()})
}
