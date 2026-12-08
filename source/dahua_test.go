package main

import(
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"syscall"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)
func TestDahuaRPC(t *testing.T){
	loginCount:=0
	srv:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
		var q struct{Method string;Params json.RawMessage;Session string;Object int64}
		if json.NewDecoder(r.Body).Decode(&q)!=nil{t.Error("bad request");w.WriteHeader(400);return}
		switch q.Method{
		case "global.login":
			loginCount++
			if loginCount==1{fmt.Fprint(w,"{\"result\":false,\"session\":\"challenge\",\"params\":{\"realm\":\"R\",\"random\":\"N\",\"encryption\":\"Default\"}}");return}
			var p map[string]string;_ =json.Unmarshal(q.Params,&p)
			if q.Session!="challenge"||p["password"]!=dahuaLoginHash("viewer","R","N","secret")||p["passwordType"]!="Default"{t.Error("bad challenge response")}
			http.SetCookie(w,&http.Cookie{Name:"WebClientHttpSessionID",Value:"newsession"})
			fmt.Fprint(w,"{\"result\":true,\"session\":\"newsession\"}")
		default:
			if q.Session!="newsession"{t.Error("missing session")}
			switch q.Method{
			case "LogicDeviceManager.getVideoInputChannels":fmt.Fprint(w,"{\"result\":true,\"params\":{\"channelCountInfo\":{\"CurTotal\":16}}}")
			case "workDirectory.factory.instance":fmt.Fprint(w,"{\"result\":10}")
			case "workDirectory.getBitmapEx":fmt.Fprint(w,"{\"result\":true,\"params\":{\"bitmap\":510}}")
			case "mediaFileFind.factory.create":fmt.Fprint(w,"{\"result\":11}")
			case "mediaFileFind.findNextFile":fmt.Fprint(w,"{\"result\":true,\"params\":{\"found\":1,\"infos\":[{\"Channel\":0,\"StartTime\":\"2026-12-08 01:00:00\",\"EndTime\":\"2026-12-08 01:01:00\",\"Events\":[\"VideoMotion\"]}]}}")
			default:fmt.Fprint(w,"{\"result\":true}")
			}
		}
	}));defer srv.Close()
	u,_:=url.Parse(srv.URL);d:=newDahuaClient(u);defer d.http.CloseIdleConnections();ctx:=context.Background()
	if e:=d.login(ctx,"viewer","secret");e!=nil{t.Fatal(e)};defer d.close()
	ch,e:=d.channels(ctx);if e!=nil||len(ch)!=16{t.Fatalf("channels: %v %v",ch,e)}
	day:=time.Date(2026,12,8,0,0,0,0,time.UTC)
	days,e:=d.calendar(ctx,1,day);if e!=nil||len(days)!=31||!days[7].Recorded||days[8].Recorded{t.Fatalf("calendar: %v %v",days,e)}
	spans,e:=d.records(ctx,1,day);if e!=nil||len(spans)!=1||!strings.HasPrefix(spans[0].Start,"2026-12-08T01:00:00"){t.Fatalf("records: %v %v",spans,e)}
}
func TestDahuaDigest(t *testing.T){
	h,e:=dahuaDigest("viewer","secret","/live/realmonitor.xav?channel=1&subtype=1","Digest realm=\"R\", nonce=\"N\"")
	if e!=nil||!strings.Contains(h,"uri=\"/live/realmonitor.xav?channel=1&subtype=1\""){t.Fatal(h,e)}
	if _,e=dahuaDigest("viewer","secret","/","Digest realm=\"R\", nonce=\"N\", qop=\"auth\"");e==nil{t.Fatal("unverified variant accepted")}
}
func TestDahuaMediaSplit(t *testing.T){
	f:=make([]byte,40);copy(f,"DHAV");copy(f[len(f)-8:],"dhav");binary.LittleEndian.PutUint32(f[len(f)-4:],uint32(len(f)))
	b:=make([]byte,6);b[0]=0x24;binary.BigEndian.PutUint32(b[2:],uint32(len(f)));b=append(b,f...)
	var out bytes.Buffer;var m dahuaMedia
	for _,x:=range b{if _,_,e:=m.consume([]byte{x},&out);e!=nil{t.Fatal(e)}}
	if !bytes.Equal(out.Bytes(),f){t.Fatal("incorrect DAV extraction")}
	b[0]=0;if _,_,e:=m.consume(b,&out);e==nil{t.Fatal("bad wrapper accepted")}
}

func TestDahuaAudioAndStats(t *testing.T){
	f:=make([]byte,24+16+3+8)
	copy(f,"DHAV");f[4]=0xf0;f[22]=16
	copy(f[24:],[]byte{0x83,1,0x0e,2})
	copy(f[40:],[]byte{0xd5,0x55,0x80})
	binary.LittleEndian.PutUint32(f[12:],uint32(len(f)))
	copy(f[len(f)-8:],"dhav");binary.LittleEndian.PutUint32(f[len(f)-4:],uint32(len(f)))
	b:=make([]byte,6);b[0]=0x24;binary.BigEndian.PutUint32(b[2:],uint32(len(f)));b=append(b,f...)
	var out, audio bytes.Buffer
	m:=dahuaMedia{onAudio:func(b []byte){audio.Write(b)}}
	if _,_,e:=m.consume(b,&out);e!=nil{t.Fatal(e)}
	if m.audio!=1||m.video!=0||!bytes.Equal(audio.Bytes(),[]byte{0xd5,0x55,0x80}){t.Fatal("wrong A-law extraction")}
	f[26]=0x0c
	if dahuaALaw(f)!=nil{t.Fatal("unsupported audio accepted")}
}
func TestDahuaDecoderLogDedup(t *testing.T){
	l:=&logger{};var d dahuaDecoderLog
	now:=time.Now()
	d.add(l,"   ",now)
	d.add(l,"Unknown type: B8",now)
	d.add(l,"Unknown type: B8",now.Add(time.Second))
	d.add(l,"Unknown type: B8",now.Add(31*time.Second))
	d.add(l,"Unknown type: B8",now.Add(32*time.Second))
	d.flush(l)
	events:=l.snapshot()
	if len(events)!=3{t.Fatalf("expected 3 diagnostics, got %d",len(events))}
	if events[1].Data.(map[string]any)["repeated"]!=1||events[2].Data.(map[string]any)["count"]!=1{t.Fatal("incorrect suppression count")}
}

func TestDahuaQueueBound(t *testing.T){
	q:=newDahuaQueue(context.Background(),5,2)
	b:=[]byte{1,2,3};if _,e:=q.Write(b);e!=nil{t.Fatal(e)};b[0]=9
	if _,e:=q.Write([]byte{4,5,6});!errors.Is(e,errDahuaQueueFull){t.Fatal("byte limit",e)}
	if _,e:=q.Write([]byte{4});e!=nil{t.Fatal(e)}
	if _,e:=q.Write([]byte{5});!errors.Is(e,errDahuaQueueFull){t.Fatal("frame limit",e)}
	if p:=<-q.ch;p[0]!=1{t.Fatal("queue does not own bytes")}
}
func TestDahuaRetryPolicy(t *testing.T){
	for _,code:=range []syscall.Errno{10053,10054}{
		if !dahuaTransient(&net.OpError{Op:"read",Net:"tcp",Err:code}){t.Fatal("Windows error not retriable",code)}
	}
	if dahuaTransient(errors.New("rejected")){t.Fatal("authentication retried")}
	for i,want:=range []int{1,2,4,8,16,30,30}{if dahuaRetryDelay(i)!=time.Duration(want)*time.Second{t.Fatal("incorrect backoff",i)}}
}

func TestDahuaVendorControl(t *testing.T){
	u,_:=url.Parse("http://192.0.2.10:8081")
	host:=dahuaInnerHost(u)
	if host!="192.0.2.10:8086"{t.Fatal(host)}
	uri:="/live/realmonitor.xav?channel=1&subtype=1"
	res:=&http.Response{Header:make(http.Header)}
	res.Header.Set("Cseq","1")
	c:=newDahuaControl(host,uri,res,1)
	b,n,missed:=c.request(2)
	want:="GET "+uri+"&method=2 HTTP/1.1\r\nConnection: keep-alive\r\nCseq: 2\r\nHost: 192.0.2.10:8086\r\n\r\n"
	if string(b)!=want||n!=2||missed{t.Fatalf("incorrect keepalive: %q",b)}
	res.Header.Set("Cseq","99")
	if _,ok:=c.response(res);ok{t.Fatal("unrelated response accepted")}
	_,n,missed=c.request(2);if n!=2||!missed{t.Fatal("missing response not detected")}
	res.Header.Set("Cseq","2")
	if _,ok:=c.response(res);!ok{t.Fatal("matching response not accepted")}
	b,n,_=c.request(3)
	if n!=3||!strings.Contains(string(b),"method=3")||strings.Contains(string(b),"Range:"){t.Fatal(string(b))}
	if dahuaMediaKeepInterval!=40*time.Second{t.Fatal("wrong vendor interval")}
}

func TestDahuaEmptyDayCodeRequiresBitmap(t *testing.T){
	for _,tc:=range []struct{name string;bitmap int;calendarOK,empty bool}{{"empty",510,true,true},{"recorded",1022,true,false},{"calendar error",0,false,false}}{
		t.Run(tc.name,func(t *testing.T){
			srv:=httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){
				var q struct{Method string}
				_ =json.NewDecoder(r.Body).Decode(&q)
				switch q.Method{
				case "mediaFileFind.factory.create","workDirectory.factory.instance":fmt.Fprint(w,"{\"result\":11}")
				case "mediaFileFind.findFile":fmt.Fprint(w,"{\"result\":false,\"error\":{\"code\":285409284}}")
				case "workDirectory.getBitmapEx":if tc.calendarOK{fmt.Fprintf(w,"{\"result\":true,\"params\":{\"bitmap\":%d}}",tc.bitmap)}else{fmt.Fprint(w,"{\"result\":false}")}
				default:fmt.Fprint(w,"{\"result\":true}")
				}
			}));defer srv.Close()
			u,_:=url.Parse(srv.URL);d:=newDahuaClient(u);defer d.http.CloseIdleConnections()
			v,e:=d.records(context.Background(),1,time.Date(2026,12,9,0,0,0,0,time.UTC))
			if tc.empty{if e!=nil||v==nil||len(v)!=0{t.Fatal(v,e)}}else if e==nil{t.Fatal("unconfirmed empty day")}
		})
	}
}
