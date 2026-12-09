package main

import (
	"crypto/md5"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestProbe(t *testing.T) {
	var authenticated atomic.Int32
	d := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			w.Header().Set("WWW-Authenticate", `Digest realm="test", nonce="abc", qop="auth", algorithm=MD5`)
			w.WriteHeader(401)
			return
		}
		p := map[string]string{}
		for _, m := range digestField.FindAllStringSubmatch(r.Header.Get("Authorization"), -1) {
			v := m[2]
			if v == "" {
				v = m[3]
			}
			p[m[1]] = v
		}
		h := func(s string) string { return fmt.Sprintf("%x", md5.Sum([]byte(s))) }
		want := h(h("test:test:synthetic-password") + ":abc:" + p["nc"] + ":" + p["cnonce"] + ":auth:" + h("GET:"+r.URL.Path))
		if p["response"] != want || p["uri"] != r.URL.Path {
			w.WriteHeader(401)
			return
		}
		authenticated.Add(1)
		switch r.URL.Path {
		case "/ISAPI/System/deviceInfo":
			fmt.Fprint(w, `<DeviceInfo><deviceType>NVR</deviceType><model>DS-7732NXI-I4/S</model></DeviceInfo>`)
		case "/ISAPI/ContentMgmt/InputProxy/channels":
			fmt.Fprint(w, `<InputProxyChannelList size="0">`)
			for i := 1; i <= 32; i++ {
				fmt.Fprintf(w, `<InputProxyChannel><id>%d</id><name>Test %d</name></InputProxyChannel>`, i, i)
			}
			fmt.Fprint(w, `</InputProxyChannelList>`)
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
	if e := json.Unmarshal(w.Body.Bytes(), &v); e != nil || !v.OK || len(v.Channels) != 32 || v.Channels[31].ID != 32 || authenticated.Load() != 2 || strings.Contains(w.Body.String(), "synthetic-password") {
		t.Fatal(w.Body.String())
	}
	// Wrong credentials must fail after exactly one authenticated attempt, not enumerate channels.
	b, _ = json.Marshal(Options{Address: d.URL, User: "test", Password: "wrong"})
	r = httptest.NewRequest("POST", "/probe", strings.NewReader(string(b)))
	r.Header.Set("X-Bridge-Key", a.token)
	w = httptest.NewRecorder()
	a.serve(w, r)
	if !strings.Contains(w.Body.String(), "HTTP 401") || authenticated.Load() != 2 {
		t.Fatal(w.Body.String())
	}
}
