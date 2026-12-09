package main

import (
	"net/url"
	"strings"
	"testing"
)

func TestNVRURL(t *testing.T) {
	u, _ := url.Parse("http://192.0.2.1:80")
	for _, tc := range []struct {
		ch   int
		sub  bool
		path string
	}{{1, false, "/101"}, {1, true, "/102"}, {32, false, "/3201"}, {32, true, "/3202"}} {
		s := nvrRTSPURL(u, Options{User: "test", Password: "x@:/#%", Channel: tc.ch, Sub: tc.sub})
		v, e := url.Parse(s)
		if e != nil || !strings.HasSuffix(v.Path, tc.path) || v.Port() != "554" {
			t.Fatal(s)
		}
		if p, _ := v.User.Password(); p != "x@:/#%" {
			t.Fatal("password escaping")
		}
	}
}
func TestNVRChannelErrors(t *testing.T) {
	for _, s := range []string{`<ResponseStatus><statusCode>4</statusCode></ResponseStatus>`, `<InputProxyChannelList size="0"/>`, `<invalid`} {
		if _, e := nvrChannels([]byte(s)); e == nil {
			t.Fatal("accepted invalid data")
		}
	}
}

func TestNVRDiagnosticRedaction(t *testing.T) {
	o := Options{User: "admin", Password: "x@:/#%"}
	for _, line := range []string{
		"Error opening input rtsp://admin:x%40%3A%2F%23%25@192.0.2.1:554/Streaming/Channels/102",
		"Error: x@:/#%", "Error: x%40%3A%2F%23%25", "Authorization: Digest username=admin, response=secret",
	} {
		safe := nvrSafeDiagnostic(line, o)
		for _, bad := range []string{o.Password, "x%40%3A%2F%23%25", "admin:", "response=secret"} {
			if strings.Contains(safe, bad) {
				t.Fatal("credential leak")
			}
		}
	}
	if nvrSafeDiagnostic("method DESCRIBE failed: 401 Unauthorized", o) != "method DESCRIBE failed: 401 Unauthorized" {
		t.Fatal("diagnosis lost")
	}
}
