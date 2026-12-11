package main
import("encoding/json";"net/http";"os";"path/filepath";"sync";"time")
var uiLogMu sync.Mutex
var uiActions=map[string]bool{"jsError":true,"connect":true,"nvrDiag":true,"disconnect":true,"quit":true,"channel":true,"mode":true,"stream":true,"codec":true,"speaker":true,"seek":true,"speed":true,"day":true,"monthPrev":true,"monthNext":true,"refreshCalendar":true,"start":true,"stop":true,"decoderMode":true,"cpuThreads":true,"previewFPS":true,"fpsLimit":true,"logging":true,"trace":true,"raw":true,"research":true,"vendor":true,"ffCheck":true,"ffInstall":true,"ffRollback":true,"hold":true,"dahuaIndex":true,"dahuaPlay":true,"dahuaStop":true}
type uiEvent struct {Action string; Channel int; Value string; Day string; Second *float64; ClientMS int64; Line int `json:",omitempty"`; Column int `json:",omitempty"`}
func(a *app) serveUIEvent(w http.ResponseWriter,r *http.Request){
	if r.Method!="POST"{http.Error(w,"Method",405);return}
	var q uiEvent
	if json.NewDecoder(http.MaxBytesReader(w,r.Body,2048)).Decode(&q)!=nil||!uiActions[q.Action]||q.Channel<0||q.Channel>32{http.Error(w,"Bad request",400);return}
	if q.Day!=""{if _,e:=time.Parse("2006-01-02",q.Day);e!=nil{q.Day=""}}
	if q.Second!=nil&&(*q.Second<0||*q.Second>=86400){q.Second=nil}
	// Only enumerated values and numeric speed; never store arbitrary input.
	if q.Action=="jsError"{switch q.Value{case "ReferenceError","TypeError","RangeError","SyntaxError","URIError","EvalError":default:q.Value=""};if q.Line<0||q.Line>1000000{q.Line=0};if q.Column<0||q.Column>1000000{q.Column=0};q.Channel=0;q.Day="";q.Second=nil}else{q.Line=0;q.Column=0
	switch q.Value{case "","live","archive","main","sub","h264","hevc","cpu","d3d11va","hikvision","hiknative","dahua","true","false","0","1","2","5","10","-1","-0.5","-0.25","0.25","0.5","4","8":default:q.Value=""}}
	if a.settings!=nil&&a.settings.logging.Load(){
		uiLogMu.Lock()
		now:=time.Now();folder:=filepath.Join(a.root,"logs",now.Format("2006-01-02")+"-ui")
		if os.MkdirAll(folder,0700)==nil{
			path:=filepath.Join(folder,"diagnostic.jsonl")
			fi,e:=os.Stat(path)
			if os.IsNotExist(e)||(e==nil&&fi.Size()<8<<20){
				if file,e:=os.OpenFile(path,os.O_CREATE|os.O_APPEND|os.O_WRONLY,0600);e==nil{
					level,name:="INFO","ui.action";if q.Action=="jsError"{level,name="ERROR","ui.js_error"}
					_ =json.NewEncoder(file).Encode(event{now.Format(time.RFC3339Nano),level,name,q});file.Close()
				}
			}
		}
		uiLogMu.Unlock()
	}
	_ =json.NewEncoder(w).Encode(map[string]bool{"ok":true})
}
