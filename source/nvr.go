package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Read-only ISAPI Digest authentication, one challenge and one authenticated request.
var digestField = regexp.MustCompile(`(?i)([a-z][a-z0-9_-]*)\s*=\s*(?:"((?:\\.|[^"\\])*)"|([^,\s]+))`)

func digestHeader(challenge, user, password, method, uri string) (string, error) {
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(challenge)), "digest ") {
		return "", errors.New("HTTP Digest challenge unavailable")
	}
	p := map[string]string{}
	for _, m := range digestField.FindAllStringSubmatch(challenge, -1) {
		v := m[2]
		if v == "" {
			v = m[3]
		}
		p[strings.ToLower(m[1])] = strings.NewReplacer(`\"`, `"`, `\\`, `\`).Replace(v)
	}
	if p["nonce"] == "" || p["realm"] == "" {
		return "", errors.New("incomplete HTTP Digest challenge")
	}
	alg := strings.ToUpper(p["algorithm"])
	if alg == "" {
		alg = "MD5"
	}
	hash := func(s string) string {
		if strings.HasPrefix(alg, "SHA-256") {
			v := sha256.Sum256([]byte(s))
			return hex.EncodeToString(v[:])
		}
		v := md5.Sum([]byte(s))
		return hex.EncodeToString(v[:])
	}
	switch alg {
	case "MD5", "MD5-SESS", "SHA-256", "SHA-256-SESS":
	default:
		return "", errors.New("unsupported HTTP Digest algorithm")
	}
	var nonce [16]byte
	if _, e := rand.Read(nonce[:]); e != nil {
		return "", e
	}
	cn := hex.EncodeToString(nonce[:])
	nc := "00000001"
	ha1 := hash(user + ":" + p["realm"] + ":" + password)
	if strings.HasSuffix(alg, "-SESS") {
		ha1 = hash(ha1 + ":" + p["nonce"] + ":" + cn)
	}
	ha2 := hash(method + ":" + uri)
	qop := ""
	if p["qop"] != "" {
		for _, q := range strings.Split(p["qop"], ",") {
			if strings.EqualFold(strings.TrimSpace(q), "auth") {
				qop = "auth"
			}
		}
		if qop == "" {
			return "", errors.New("unsupported HTTP Digest qop")
		}
	}
	response := hash(ha1 + ":" + p["nonce"] + ":" + ha2)
	if qop != "" {
		response = hash(ha1 + ":" + p["nonce"] + ":" + nc + ":" + cn + ":" + qop + ":" + ha2)
	}
	quote := func(s string) string { return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"` }
	h := "Digest username=" + quote(user) + ", realm=" + quote(p["realm"]) + ", nonce=" + quote(p["nonce"]) + ", uri=" + quote(uri) + ", response=" + quote(response) + ", algorithm=" + alg
	if p["opaque"] != "" {
		h += ", opaque=" + quote(p["opaque"])
	}
	if qop != "" {
		h += ", qop=auth, nc=" + nc + ", cnonce=" + quote(cn)
	} else if strings.HasSuffix(alg, "-SESS") {
		h += ", cnonce=" + quote(cn)
	}
	return h, nil
}
func nvrGet(ctx context.Context, c *http.Client, u *url.URL, o Options, path string, l *logger) ([]byte, error) {
	return nvrRequest(ctx, c, u, o, "GET", path, nil, l)
}
func nvrRequest(ctx context.Context, c *http.Client, u *url.URL, o Options, method, path string, body []byte, l *logger) ([]byte, error) {
	// POST is permitted solely for read-only archive indexing endpoints.
	if method != "GET" && !(method == "POST" && (path == "/ISAPI/ContentMgmt/search" || (strings.HasPrefix(path, "/ISAPI/ContentMgmt/record/tracks/") && strings.HasSuffix(path, "/dailyDistribution")))) {
		return nil, errors.New("unsupported NVR request")
	}

	request := func(auth string) (*http.Response, error) {
		r, e := http.NewRequestWithContext(ctx, method, u.String()+path, bytes.NewReader(body))
		if e != nil {
			return nil, e
		}
		r.Header.Set("Accept", "application/xml")
		if len(body) > 0 {
			r.Header.Set("Content-Type", "application/xml; charset=UTF-8")
		}
		if auth != "" {
			r.Header.Set("Authorization", auth)
		}
		return c.Do(r)
	}
	res, e := request("")
	if e != nil {
		return nil, fmt.Errorf("%s: network error", path)
	}
	if res.StatusCode == 401 {
		var challenge string
		for _, v := range res.Header.Values("WWW-Authenticate") {
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(v)), "digest ") {
				challenge = v
				break
			}
		}
		res.Body.Close()
		h, e := digestHeader(challenge, o.User, o.Password, method, path)
		if e != nil {
			return nil, e
		}
		res, e = request(h)
		if e != nil {
			return nil, fmt.Errorf("%s: network error", path)
		}
	}
	defer res.Body.Close()
	l.add("INFO", "nvr.http", map[string]any{"path": path, "status": res.StatusCode})
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("%s: HTTP %d", path, res.StatusCode)
	}
	b, e := io.ReadAll(io.LimitReader(res.Body, (2<<20)+1))
	if e != nil || len(b) > 2<<20 {
		return nil, errors.New("invalid ISAPI response size")
	}
	return b, nil
}
func nvrChannels(b []byte) ([]Channel, error) {
	var r struct {
		XMLName xml.Name  `xml:"InputProxyChannelList"`
		Ch      []Channel `xml:"InputProxyChannel"`
	}
	if xml.Unmarshal(b, &r) != nil {
		return nil, errors.New("invalid InputProxyChannelList XML")
	}
	seen := map[int]bool{}
	channels := make([]Channel, 0, maxChannels)
	for _, ch := range r.Ch {
		if ch.ID >= 1 && ch.ID <= maxChannels && !seen[ch.ID] {
			seen[ch.ID] = true
			channels = append(channels, ch)
		}
	}
	sort.Slice(channels, func(i, j int) bool { return channels[i].ID < channels[j].ID })
	if len(channels) == 0 {
		return nil, errors.New("NVR returned no channels")
	}
	return channels, nil
}
func nvrProbe(ctx context.Context, c *http.Client, u *url.URL, o Options, l *logger) ([]Channel, error) {
	b, e := nvrGet(ctx, c, u, o, "/ISAPI/System/deviceInfo", l)
	if e != nil {
		return nil, e
	}
	var d struct {
		XMLName  xml.Name `xml:"DeviceInfo"`
		Type     string   `xml:"deviceType"`
		Model    string   `xml:"model"`
		Firmware string   `xml:"firmwareVersion"`
	}
	if xml.Unmarshal(b, &d) != nil || d.Type != "NVR" || d.Model != "DS-7732NXI-I4/S" {
		return nil, errors.New("test build supports DS-7732NXI-I4/S NVR only")
	}
	l.add("INFO", "nvr.device", map[string]string{"model": d.Model, "firmware": d.Firmware})
	b, e = nvrGet(ctx, c, u, o, "/ISAPI/ContentMgmt/InputProxy/channels", l)
	if e != nil {
		return nil, e
	}
	ch, e := nvrChannels(b)
	if e == nil {
		l.add("INFO", "nvr.channels", len(ch))
	}
	return ch, e
}
func nvrRTSPURL(u *url.URL, o Options) string {
	id := o.Channel*100 + 1
	if o.Sub {
		id++
	}
	return (&url.URL{Scheme: "rtsp", Host: net.JoinHostPort(u.Hostname(), "554"), User: url.UserPassword(o.User, o.Password), Path: fmt.Sprintf("/Streaming/Channels/%d", id)}).String()
}

// Keep diagnostics useful without retaining RTSP credentials or auth headers.
var nvrURLPattern = regexp.MustCompile(`(?i)(?:rtsps?|https?)://[^\s]+`)

func nvrSafeDiagnostic(line string, o Options) string {
	line = strings.TrimSpace(line)
	lower := strings.ToLower(line)
	for _, key := range []string{"authorization:", "www-authenticate:", "proxy-authenticate:", "cookie:", "password=", "passwd=", "a=crypto:", "a=key-mgmt:"} {
		if strings.Contains(lower, key) {
			return "[sensitive diagnostic omitted]"
		}
	}
	line = nvrURLPattern.ReplaceAllString(line, "[URL redacted]")
	// FFmpeg normally prints only the URL, but also guard bare userinfo.
	if o.Password != "" {
		for _, secret := range []string{o.Password, url.QueryEscape(o.Password), url.PathEscape(o.Password), strings.TrimPrefix(url.UserPassword("", o.Password).String(), ":")} {
			if secret != "" {
				line = strings.ReplaceAll(line, secret, "[redacted]")
			}
		}
	}
	if len(line) > 1024 {
		line = line[:1024] + "…"
	}
	return line
}

var nvrCodec = regexp.MustCompile(`(?i)Stream #0:\d+.*Video:\s*(hevc|h264)\b`)

func (a *app) runNVR(ctx context.Context, o Options, u *url.URL, l *logger) {
	defer func() {
		l.close()
		a.update(func(s *Stats) {
			s.Running = false
			if s.Error == "" {
				s.State = "Остановлено"
			}
		})
	}()
	fail := func(msg string) {
		if ctx.Err() == nil {
			l.add("ERROR", "nvr.stream", msg)
			a.update(func(s *Stats) { s.Error = msg; s.State = "Ошибка" })
		}
	}
	if a.ffmpeg == "" {
		fail("FFmpeg не найден")
		return
	}
	dctx, cancel := context.WithCancel(ctx)
	defer cancel()
	a.update(func(s *Stats) { s.State = "RTSP: подключение"; s.Codec = "auto" })
	filter := "showinfo=checksum=0,scale='min(1280,iw)':-2"
	if a.settings == nil || a.settings.get().FPSLimit {
		filter = "fps=10," + filter
	}
	args := []string{"-hide_banner", "-loglevel", "verbose", "-nostdin", "-rtsp_transport", "tcp", "-timeout", "8000000", "-threads", "2", "-i", nvrRTSPURL(u, o), "-map", "0:v:0", "-an", "-vf", filter, "-filter_threads", "1", "-threads", "1", "-c:v", "mjpeg", "-q:v", "5", "-f", "image2pipe", "pipe:1"}
	cmd := exec.CommandContext(dctx, a.ffmpeg, args...)
	configureCommand(cmd)
	out, e := cmd.StdoutPipe()
	if e != nil {
		fail("FFmpeg stdout unavailable")
		return
	}
	errout, e := cmd.StderrPipe()
	if e != nil {
		fail("FFmpeg stderr unavailable")
		return
	}
	if cmd.Start() != nil {
		fail("Не удалось запустить FFmpeg")
		return
	}
	l.add("INFO", "nvr.rtsp.start", map[string]any{"channel": o.Channel, "sub": o.Sub, "stream_id": o.Channel*100 + 1 + map[bool]int{true: 1}[o.Sub], "transport": "tcp", "socket_timeout_us": 8000000, "preview_filter": filter})
	framesDone := make(chan struct{})
	go func() { defer close(framesDone); jpegFrames(out, a, l) }()
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		sc := bufio.NewScanner(errout)
		sc.Split(splitFFmpeg)
		sc.Buffer(make([]byte, 4096), 256<<10)
		logged := 0
		var tail []string
		defer func() {
			if len(tail) > 0 {
				l.add("INFO", "nvr.ffmpeg.tail", tail)
			}
			if sc.Err() != nil {
				l.add("WARN", "nvr.ffmpeg.scan", "stderr scanner stopped")
			}
		}()
		for sc.Scan() {
			line := sc.Text()
			if strings.TrimSpace(line) != "" && !strings.Contains(line, "showinfo") && !strings.HasPrefix(strings.TrimSpace(line), "frame=") {
				safe := nvrSafeDiagnostic(line, o)
				if logged < 100 {
					l.add("INFO", "nvr.ffmpeg", safe)
					logged++
				}
				tail = append(tail, safe)
				if len(tail) > 12 {
					tail = tail[len(tail)-12:]
				}
			}
			if m := nvrCodec.FindStringSubmatch(line); m != nil {
				a.update(func(s *Stats) { s.Codec = strings.ToLower(m[1]) })
			}
			if v, ok := parsePictureInfo(line); ok {
				a.update(func(s *Stats) {
					s.SourceWidth = v.Width
					s.SourceHeight = v.Height
					s.SARNum = v.SARNum
					s.SARDen = v.SARDen
				})
			}
		}
		_, _ = io.Copy(io.Discard, errout)
	}()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	started := time.Now()
	last := started
	var prev int64
	var reason string
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case <-framesDone:
			reason = "RTSP завершён: проверьте доступ, пароль и поток"
			break loop
		case <-ticker.C:
			now := time.Now()
			a.update(func(s *Stats) {
				s.Elapsed = now.Sub(started).Seconds()
				if s.Frames > prev {
					s.State = "Приём RTSP"
					s.FPS = float64(s.Frames - prev)
					prev = s.Frames
					last = now
				} else {
					s.FPS = 0
				}
			})
			if now.Sub(last) > 20*time.Second {
				reason = "RTSP: нет кадров 20 секунд"
				break loop
			}
		}
	}
	cancel()
	<-framesDone
	<-stderrDone
	waitErr := cmd.Wait()
	st, _ := a.status()
	l.add("INFO", "nvr.ffmpeg.exit", map[string]any{"exit_code": cmd.ProcessState.ExitCode(), "frames": st.Frames, "canceled": ctx.Err() != nil, "reason": reason, "error": waitErr != nil})
	if reason != "" {
		fail(reason)
	}
}
