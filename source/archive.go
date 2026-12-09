package main

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type ArchiveOptions struct {
	Options
	Year, Month int
	Day         string
}
type RecordDay struct {
	Day      int    `xml:"dayOfMonth" json:"day"`
	Recorded bool   `xml:"record" json:"recorded"`
	Kind     string `xml:"recordType" json:"kind"`
}
type RecordSpan struct {
	Start string `xml:"timeSpan>startTime" json:"start"`
	End   string `xml:"timeSpan>endTime" json:"end"`
	Kind  string `xml:"metadataMatches>metadataDescriptor" json:"kind"`
}

func track(o Options) int {
	n := o.Channel*100 + 1
	if o.Sub {
		n++
	}
	return n
}
func archiveBody(o Options) ([]byte, error) {
	start, e := time.Parse(time.RFC3339, o.From)
	if e != nil {
		return nil, errors.New("invalid archive start")
	}
	end, e := time.Parse(time.RFC3339, o.To)
	if e != nil || !end.After(start) || end.Sub(start) > 48*time.Hour {
		return nil, errors.New("invalid archive end")
	}
	b := make([]byte, 96)
	binary.BigEndian.PutUint32(b, 96)
	b[13] = 3
	b[14] = 1
	b[15] = 2
	binary.BigEndian.PutUint32(b[32:], uint32(o.Channel))
	if o.Sub {
		return nil, errors.New("archive substream not verified")
	}
	for i, t := range []time.Time{start.UTC(), end.UTC()} {
		vals := []int{t.Year(), int(t.Month()), t.Day(), t.Hour(), t.Minute(), t.Second()}
		for j, v := range vals {
			binary.BigEndian.PutUint32(b[36+i*24+j*4:], uint32(v))
		}
	}
	return b, nil
}
func archiveControl(code byte) []byte {
	b := make([]byte, 36)
	b[3] = 36
	b[13] = 3
	b[14] = 1
	b[15] = code
	return b
}
func archiveConnect(ctx context.Context, u *url.URL, session string, o Options, l *logger) (net.Conn, *http.Response, error) {
	b, e := archiveBody(o)
	if e != nil {
		return nil, nil, e
	}
	host := u.Host
	if u.Port() == "" {
		host = net.JoinHostPort(u.Hostname(), "80")
	}
	conn, e := (&net.Dialer{Timeout: 8 * time.Second}).DialContext(ctx, "tcp", host)
	if e != nil {
		return nil, nil, e
	}
	fail := func(e error) (net.Conn, *http.Response, error) { conn.Close(); return nil, nil, e }
	h, _, _ := net.SplitHostPort(conn.RemoteAddr().String())
	cookie,ce:=hikCookieHeader(session);if ce!=nil{return fail(ce)}
	conn.SetDeadline(time.Now().Add(12 * time.Second))
	header := fmt.Sprintf("GET /SDK/playback HTTP/1.1\r\nHOST: %s\r\nUser-Agent: NS-HTTP/1.0\r\nAccept: text/html,application/xhtml+xml,application/xml;q=0.9,*.*;q=0.8\r\nAccept-Language: ZH-cn;zh;q=0.5\r\nAccept-Charset: gb2312,utf8;q=0.7,*;q=0.7\r\nCookie: %s\r\nConnection: keep-alive\r\nContent-Type: application/octet-stream\r\nContent-Length: %d\r\n\r\n", h, cookie, len(b))
	l.add("DEBUG", "archive.request", map[string]any{"body_hex": hex.EncodeToString(b), "from": o.From, "to": o.To})
	if _, e = conn.Write(append([]byte(header), b...)); e != nil {
		return fail(e)
	}
	br := bufio.NewReader(conn)
	res, e := http.ReadResponse(br, &http.Request{Method: "GET"})
	if e != nil {
		return fail(e)
	}
	l.add("INFO", "archive.response", map[string]any{"status": res.StatusCode, "type": res.Header.Get("Content-Type")})
	if (res.StatusCode != 100 && res.StatusCode != 200) || !strings.Contains(strings.ToLower(res.Header.Get("Content-Type")), "opaque/data") {
		return fail(fmt.Errorf("archive HTTP %d / unexpected content type", res.StatusCode))
	} // captured DVR uses 100 as final response; raw binary follows
	res.Body = io.NopCloser(br)
	if _, e = conn.Write(archiveControl(3)); e != nil {
		return fail(e)
	}
	l.add("DEBUG", "archive.control", "start 0x0103")
	conn.SetDeadline(time.Time{})
	return conn, res, nil
}
func consumeArchive(r io.Reader, w io.Writer, l *logger, onStats func(Stats)) error {
	var st Stats
	start := time.Now()
	last := start
	h := make([]byte, 8)
	defer func() { st.Elapsed = time.Since(start).Seconds(); onStats(st) }()
	for {
		if _, e := io.ReadFull(r, h); e != nil {
			return e
		}
		n := int(binary.BigEndian.Uint32(h))
		if n < 8 || n > 4<<20 {
			return fmt.Errorf("archive invalid block size %d", n)
		}
		b := make([]byte, n-8)
		if _, e := io.ReadFull(r, b); e != nil {
			return e
		}
		st.Bytes += int64(n)
		st.Packets++
		typ := binary.BigEndian.Uint32(h[4:])
		if typ == 20 {
			if _, e := w.Write(b); e != nil {
				return e
			}
			st.Video++
		} else {
			st.Other++
			l.add("DEBUG", "archive.control_block", map[string]any{"type": typ, "size": n})
		}
		if time.Since(last) > time.Second {
			st.Elapsed = time.Since(start).Seconds()
			st.Kbps = float64(st.Bytes) * 8 / 1000 / st.Elapsed
			onStats(st)
			l.add("DEBUG", "archive.stats", st)
			last = time.Now()
		}
	}
}
func (a *app) archiveQuery(ctx context.Context, o ArchiveOptions, kind string) (result any, err error) {
	u, e := baseURL(o.Address)
	if e != nil {
		return nil, e
	}
	if o.User == "" || o.Password == "" || o.Channel < 1 || o.Channel > 1024 {
		return nil, errors.New("invalid credentials or channel")
	}
	if o.Sub {
		return nil, errors.New("archive substream not verified")
	}
	l, e := a.newLogger("archive-index")
	if e != nil {
		return nil, e
	}
	defer l.close()
	defer func() {
		if err != nil {
			l.add("ERROR", "archive.index.error", err.Error())
		}
	}()
	a.update(func(s *Stats) { s.Folder = l.folder })
	l.add("INFO", "archive.index", map[string]any{"kind": kind, "channel": o.Channel, "day": o.Day, "year": o.Year, "month": o.Month})
	if o.Vendor=="dahua"{
		if kind!="calendar"&&kind!="records"{return nil,errors.New("Dahua: archive boundary search not implemented")}
		ctx,cancel:=context.WithTimeout(ctx,60*time.Second);defer cancel()
		d:=newDahuaClient(u);defer d.http.CloseIdleConnections()
		if e:=d.login(ctx,o.User,o.Password);e!=nil{return nil,e};defer d.close()
		if kind=="calendar"{
			if o.Year<1970||o.Year>2100||o.Month<1||o.Month>12{return nil,errors.New("invalid month")}
			days,e:=d.calendar(ctx,o.Channel,time.Date(o.Year,time.Month(o.Month),1,0,0,0,0,time.UTC))
			if e==nil{l.add("INFO","dahua.calendar",map[string]any{"days":len(days)})}
			return days,e
		}
		day,e:=time.Parse("2006-01-02",o.Day);if e!=nil{return nil,e}
		spans,e:=d.records(ctx,o.Channel,day)
		if e==nil{l.add("INFO","dahua.records",map[string]any{"count":len(spans)})}
		return spans,e
	}
	c := client()
	defer c.CloseIdleConnections()
	session:=""
	if nativeTransport(o.Options){
		if kind!="calendar"&&kind!="records"{return nil,errors.New("SDK: поиск границ архива пока не проверен")}
	}else{
		session,e=authenticate(ctx,c,u,o.Options,l);if e!=nil{return nil,e}
		defer func(){lc,cancel:=context.WithTimeout(context.Background(),4*time.Second);defer cancel();_,_=api(lc,c,u,"PUT","/ISAPI/Security/sessionLogout",session,nil,l)}()
	}
	query:=func(path string,body []byte)([]byte,error){
		if nativeTransport(o.Options){return nativeISAPI(ctx,c,u,o.Options,"POST",path,body,l)}
		return api(ctx,c,u,"POST",path,session,body,l)
	}
	if kind == "oldest" || kind == "latest" {
		hint, key := "", archiveBoundaryKey(strings.ToLower(u.String()), o.User, o.Channel, kind)
		if a.settings != nil {
			hint = a.settings.boundaryHint(key)
		}
		day, err := boundaryRecording(ctx, c, u, session, o, l, kind == "latest", hint)
		if err == nil && day != "" && ctx.Err() == nil && a.settings != nil {
			if e := a.settings.rememberBoundary(key, day); e != nil {
				l.add("WARN", "archive.boundary.cache", "cannot save boundary hint")
			}
		}
		return day, err
	}
	if kind == "calendar" {
		if o.Year < 1970 || o.Year > 2100 || o.Month < 1 || o.Month > 12 {
			return nil, errors.New("invalid month")
		}
		body := fmt.Sprintf("<trackDailyParam><year>%d</year><monthOfYear>%d</monthOfYear></trackDailyParam>", o.Year, o.Month)
		b, e := query(fmt.Sprintf("/ISAPI/ContentMgmt/record/tracks/%d/dailyDistribution",track(o.Options)),[]byte(body))
		if e != nil {
			return nil, e
		}
		var d struct {
			Days []RecordDay `xml:"dayList>day"`
		}
		if e = xml.Unmarshal(b, &d); e != nil {
			return nil, e
		}
		if len(d.Days) == 0 {
			return nil, errors.New("empty calendar response")
		}
		l.add("INFO", "archive.calendar", d.Days)
		return d.Days, nil
	}
	day, e := time.Parse("2006-01-02", o.Day)
	if e != nil {
		return nil, e
	}
	id := randomToken()[:32]
	id = id[:8] + "-" + id[8:12] + "-" + id[12:16] + "-" + id[16:20] + "-" + id[20:]
	all := []RecordSpan{}
	for pos := 0; pos < 20000; {
		body := fmt.Sprintf("<CMSearchDescription><searchID>%s</searchID><trackList><trackID>%d</trackID></trackList><timeSpanList><timeSpan><startTime>%s</startTime><endTime>%s</endTime></timeSpan></timeSpanList><maxResults>40</maxResults><searchResultPostion>%d</searchResultPostion><metadataList><metadataDescriptor>//recordType.meta.std-cgi.com</metadataDescriptor></metadataList></CMSearchDescription>", id, track(o.Options), day.Format(time.RFC3339), day.Add(24*time.Hour-time.Second).Format(time.RFC3339), pos)
		b,e:=query("/ISAPI/ContentMgmt/search",[]byte(body))
		if e != nil {
			return nil, e
		}
		var d struct {
			Status  string       `xml:"responseStatusStrg"`
			Matches []RecordSpan `xml:"matchList>searchMatchItem"`
		}
		if e = xml.Unmarshal(b, &d); e != nil {
			return nil, e
		}
		all = append(all, d.Matches...)
		l.add("DEBUG", "archive.search.page", map[string]any{"position": pos, "status": d.Status, "count": len(d.Matches)})
		switch strings.ToUpper(d.Status) {
		case "OK", "NO MATCHES", "NOMATCHES", "NO_MATCHES":
			l.add("INFO", "archive.search.done", len(all))
			return all, nil
		case "MORE":
			if len(d.Matches) == 0 {
				return nil, errors.New("empty MORE page")
			}
			pos += len(d.Matches)
		default:
			return nil, fmt.Errorf("archive search: %s", d.Status)
		}
	}
	return nil, errors.New("archive search limit reached; narrow search")
}
