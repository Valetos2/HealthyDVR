package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestProbe(t *testing.T) {
	var logout atomic.Int32
	d := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ISAPI/Security/sessionLogin/capabilities":
			w.Write([]byte(`<SessionLoginCap><sessionID>synthetic</sessionID><challenge>test</challenge><iterations>1</iterations><isIrreversible>false</isIrreversible></SessionLoginCap>`))
		case "/ISAPI/Security/sessionLogin":
			w.Write([]byte(`<SessionLogin><sessionID>synthetic-session</sessionID><statusValue>200</statusValue></SessionLogin>`))
		case "/ISAPI/System/Video/inputs/channels":
			w.Write([]byte(`<VideoInputChannelList><VideoInputChannel><id>5</id><name>Test</name></VideoInputChannel></VideoInputChannelList>`))
		case "/ISAPI/Security/sessionLogout":
			logout.Add(1)
			w.Write([]byte(`<ResponseStatus/>`))
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer d.Close()
	a := &app{root: t.TempDir(), token: "test-key"}
	b, _ := json.Marshal(Options{Address: d.URL, User: "test", Password: "synthetic-password"})
	r := httptest.NewRequest("POST", "/probe", strings.NewReader(string(b)))
	r.Header.Set("X-Bridge-Key", a.token)
	w := httptest.NewRecorder()
	a.serve(w, r)
	var v struct {
		OK       bool
		Channels []Channel
		Error    string
	}
	if e := json.Unmarshal(w.Body.Bytes(), &v); e != nil || !v.OK || len(v.Channels) != 1 || v.Channels[0].ID != 5 || logout.Load() != 1 || strings.Contains(w.Body.String(), "synthetic-password") {
		t.Fatal(w.Body.String())
	}
}
